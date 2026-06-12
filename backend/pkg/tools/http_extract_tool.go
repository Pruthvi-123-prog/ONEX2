package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/html"
)

type httpExtractTool struct {
	client *http.Client
}

func NewHTTPExtractTool(timeout time.Duration) Tool {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &httpExtractTool{
		client: &http.Client{Timeout: timeout},
	}
}

func (t *httpExtractTool) IsAvailable() bool {
	return t.client != nil
}

func (t *httpExtractTool) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if name != HTTPExtractToolName {
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	var action HTTPExtractAction
	if err := json.Unmarshal(args, &action); err != nil {
		return "", fmt.Errorf("failed to unmarshal http_extract action: %w", err)
	}
	if action.URL == "" {
		return "", fmt.Errorf("url is required")
	}

	result, err := t.extract(ctx, action)
	if err != nil {
		result.Error = err.Error()
	}

	output, marshalErr := json.MarshalIndent(result, "", "  ")
	if marshalErr != nil {
		return "", marshalErr
	}

	return string(output), nil
}

func (t *httpExtractTool) extract(ctx context.Context, action HTTPExtractAction) (*HTTPExtractResult, error) {
	method := strings.ToUpper(strings.TrimSpace(action.Method))
	if method == "" {
		method = http.MethodGet
	}
	maxBodyBytes := action.MaxBodyBytes
	if maxBodyBytes <= 0 {
		maxBodyBytes = 512 * 1024
	}
	timeout := time.Duration(action.TimeoutSeconds) * time.Second
	client := *t.client
	if timeout > 0 {
		client.Timeout = timeout
	}
	if !action.FollowRedirects {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, action.URL, strings.NewReader(action.Body))
	if err != nil {
		return nil, err
	}
	for key, value := range action.Headers {
		req.Header.Set(key, value)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "ONEX-Mythos/1.0")
	}

	resp, err := client.Do(req)
	if err != nil {
		return &HTTPExtractResult{URL: action.URL, FinalURL: action.URL}, err
	}
	defer resp.Body.Close()

	limitedBody, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBodyBytes)))
	if err != nil {
		return nil, err
	}
	body := string(limitedBody)

	headers := map[string]string{}
	for key, values := range resp.Header {
		headers[key] = strings.Join(values, ", ")
	}

	result := &HTTPExtractResult{
		URL:          action.URL,
		FinalURL:     resp.Request.URL.String(),
		Status:       resp.StatusCode,
		Headers:      headers,
		BodyLength:   len(limitedBody),
		Technologies: fingerprintTechnologies(body, resp.Header),
		Forms:        []ExtractedForm{},
		Links:        []string{},
		Scripts:      []string{},
		Cookies:      []string{},
		Matches:      []PatternMatch{},
	}

	for _, cookie := range resp.Cookies() {
		result.Cookies = append(result.Cookies, cookie.Name)
	}

	parseHTMLExtracts(body, result)
	applyPatternMatches(body, action.Patterns, result)

	sort.Strings(result.Technologies)
	sort.Strings(result.Links)
	sort.Strings(result.Scripts)
	sort.Strings(result.Cookies)

	return result, nil
}

func parseHTMLExtracts(body string, result *HTTPExtractResult) {
	root, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return
	}

	baseURL, _ := url.Parse(result.FinalURL)
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			switch node.Data {
			case "title":
				if node.FirstChild != nil {
					result.Title = strings.TrimSpace(node.FirstChild.Data)
				}
			case "meta":
				name := attr(node, "name")
				content := attr(node, "content")
				if strings.EqualFold(name, "generator") {
					if content != "" {
						result.Technologies = appendUnique(result.Technologies, content)
					}
				}
				if strings.HasPrefix(strings.ToLower(attr(node, "property")), "og:") && content != "" {
					result.Technologies = appendUnique(result.Technologies, "OpenGraph")
				}
			case "link", "a":
				if href := normalizeURL(baseURL, attr(node, "href")); href != "" {
					result.Links = appendUnique(result.Links, href)
				}
			case "script":
				if src := normalizeURL(baseURL, attr(node, "src")); src != "" {
					result.Scripts = appendUnique(result.Scripts, src)
				}
			case "form":
				form := ExtractedForm{
					Name:   attr(node, "name"),
					Action: normalizeURL(baseURL, attr(node, "action")),
					Method: strings.ToUpper(defaultValue(attr(node, "method"), http.MethodGet)),
					Inputs: []FormInput{},
				}
				for child := node.FirstChild; child != nil; child = child.NextSibling {
					if child.Type == html.ElementNode && (child.Data == "input" || child.Data == "textarea" || child.Data == "select") {
						form.Inputs = append(form.Inputs, FormInput{
							Name:        attr(child, "name"),
							Type:        defaultValue(attr(child, "type"), child.Data),
							Value:       attr(child, "value"),
							Placeholder: attr(child, "placeholder"),
							Required:    hasAttr(child, "required"),
						})
					}
				}
				result.Forms = append(result.Forms, form)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
}

func applyPatternMatches(body string, patterns []string, result *HTTPExtractResult) {
	for _, pattern := range patterns {
		re, err := regexp.Compile(pattern)
		if err != nil {
			continue
		}
		matches := re.FindAllString(body, -1)
		if len(matches) == 0 {
			continue
		}
		if len(matches) > 10 {
			matches = matches[:10]
		}
		result.Matches = append(result.Matches, PatternMatch{
			Pattern: pattern,
			Matches: matches,
		})
	}
}

func fingerprintTechnologies(body string, headers http.Header) []string {
	bodyLower := strings.ToLower(body)
	tech := []string{}

	if strings.Contains(bodyLower, "wp-content") || strings.Contains(bodyLower, "wp-json") {
		tech = appendUnique(tech, "WordPress")
	}
	if strings.Contains(bodyLower, "laravel") || strings.Contains(bodyLower, "csrf-token") {
		tech = appendUnique(tech, "Laravel")
	}
	if strings.Contains(bodyLower, "__viewstate") || strings.Contains(bodyLower, "asp.net") {
		tech = appendUnique(tech, "ASP.NET")
	}
	if strings.Contains(bodyLower, ".asp") {
		tech = appendUnique(tech, "Classic ASP")
	}
	if strings.Contains(bodyLower, "django") || strings.Contains(bodyLower, "csrfmiddlewaretoken") {
		tech = appendUnique(tech, "Django")
	}
	if strings.Contains(bodyLower, "_next/") {
		tech = appendUnique(tech, "Next.js")
	}
	if strings.Contains(bodyLower, "_nuxt/") {
		tech = appendUnique(tech, "Nuxt")
	}
	if strings.Contains(bodyLower, "php") {
		tech = appendUnique(tech, "PHP")
	}
	if server := headers.Get("Server"); server != "" {
		tech = appendUnique(tech, server)
	}
	if poweredBy := headers.Get("X-Powered-By"); poweredBy != "" {
		tech = appendUnique(tech, poweredBy)
	}

	return tech
}

func attr(node *html.Node, key string) string {
	for _, attribute := range node.Attr {
		if strings.EqualFold(attribute.Key, key) {
			return attribute.Val
		}
	}
	return ""
}

func hasAttr(node *html.Node, key string) bool {
	for _, attribute := range node.Attr {
		if strings.EqualFold(attribute.Key, key) {
			return true
		}
	}
	return false
}

func normalizeURL(base *url.URL, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "javascript:") || strings.HasPrefix(raw, "#") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if base != nil {
		return base.ResolveReference(parsed).String()
	}
	return parsed.String()
}

func defaultValue(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
