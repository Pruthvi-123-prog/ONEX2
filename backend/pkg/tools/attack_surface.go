package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

type attackSurfaceTool struct {
	store *onexStateStore
}

func NewAttackSurfaceTool(flowID int64, dataDir string) Tool {
	return &attackSurfaceTool{store: newONEXStateStore(flowID, dataDir)}
}

func (t *attackSurfaceTool) IsAvailable() bool {
	return t.store != nil
}

func (t *attackSurfaceTool) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if name != AttackSurfaceMapToolName {
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	var action AttackSurfaceMapAction
	if err := decodeLooseJSONObject(args, &action); err != nil {
		return "", fmt.Errorf("failed to unmarshal attack surface action: %w", err)
	}

	surface, err := buildAttackSurface(action)
	if err != nil {
		return "", err
	}

	if err := t.store.save("attack_surface.json", surface); err != nil {
		return "", fmt.Errorf("failed to persist attack surface: %w", err)
	}

	result, err := json.MarshalIndent(surface, "", "  ")
	if err != nil {
		return "", err
	}

	_ = ctx
	return string(result), nil
}

func buildAttackSurface(action AttackSurfaceMapAction) (*AttackSurfaceMap, error) {
	if action.TargetURL == "" {
		return nil, fmt.Errorf("target_url is required")
	}

	parsedURL, err := url.Parse(action.TargetURL)
	if err != nil {
		return nil, fmt.Errorf("invalid target_url: %w", err)
	}
	targetHost := strings.ToLower(parsedURL.Hostname())

	extractResults, crawlLinks, err := parseAttackSurfaceInputs(action)
	if err != nil {
		return nil, err
	}

	surface := &AttackSurfaceMap{
		Target:             action.TargetURL,
		Host:               parsedURL.Host,
		Technologies:       []string{},
		ServerHints:        []string{},
		Forms:              []ExtractedForm{},
		Inputs:             []string{},
		HiddenFields:       []string{},
		Cookies:            []string{},
		AuthFlows:          []string{},
		ResetFlows:         []string{},
		UploadSurfaces:     []string{},
		SearchSurfaces:     []string{},
		APIRoutes:          []string{},
		ObjectIDs:          []string{},
		AdminPaths:         []string{},
		VulnerableParams:   []string{},
		ThirdPartyServices: []string{},
		PriorityHypotheses: []string{},
	}

	seenTech := map[string]struct{}{}
	seenInputs := map[string]struct{}{}
	seenHidden := map[string]struct{}{}
	seenCookies := map[string]struct{}{}
	seenAPIs := map[string]struct{}{}
	seenAdmin := map[string]struct{}{}
	seenObjectIDs := map[string]struct{}{}
	seenVulnParams := map[string]struct{}{}
	seenAuth := map[string]struct{}{}
	seenReset := map[string]struct{}{}
	seenUpload := map[string]struct{}{}
	seenSearch := map[string]struct{}{}
	seenThirdParty := map[string]struct{}{}
	hypotheses := map[string]struct{}{}

	for _, result := range extractResults {
		for _, tech := range result.Technologies {
			if _, ok := seenTech[tech]; !ok {
				seenTech[tech] = struct{}{}
				surface.Technologies = append(surface.Technologies, tech)
			}
		}

		for key, value := range result.Headers {
			lk := strings.ToLower(key)
			if lk == "server" || lk == "x-powered-by" {
				surface.ServerHints = appendUnique(surface.ServerHints, fmt.Sprintf("%s: %s", key, value))
			}
		}

		for _, cookie := range result.Cookies {
			if _, ok := seenCookies[cookie]; !ok {
				seenCookies[cookie] = struct{}{}
				surface.Cookies = append(surface.Cookies, cookie)
			}
		}

		for _, form := range result.Forms {
			normalizedAction, inScope, externalThirdParty := normalizeAttackSurfaceLocation(parsedURL, form.Action)
			if externalThirdParty != "" {
				if _, ok := seenThirdParty[externalThirdParty]; !ok {
					seenThirdParty[externalThirdParty] = struct{}{}
					surface.ThirdPartyServices = append(surface.ThirdPartyServices, externalThirdParty)
				}
			}
			if !inScope {
				continue
			}

			normalizedForm := form
			if normalizedAction != "" {
				normalizedForm.Action = normalizedAction
			}
			surface.Forms = append(surface.Forms, normalizedForm)

			actionPath := strings.ToLower(normalizedForm.Action)
			method := strings.ToUpper(form.Method)

			if strings.Contains(actionPath, "login") || strings.Contains(actionPath, "signin") {
				if _, ok := seenAuth[normalizedForm.Action]; !ok {
					seenAuth[normalizedForm.Action] = struct{}{}
					surface.AuthFlows = append(surface.AuthFlows, normalizedForm.Action)
				}
			}
			if strings.Contains(actionPath, "reset") || strings.Contains(actionPath, "forgot") {
				if _, ok := seenReset[normalizedForm.Action]; !ok {
					seenReset[normalizedForm.Action] = struct{}{}
					surface.ResetFlows = append(surface.ResetFlows, normalizedForm.Action)
				}
			}
			if strings.Contains(actionPath, "upload") {
				if _, ok := seenUpload[normalizedForm.Action]; !ok {
					seenUpload[normalizedForm.Action] = struct{}{}
					surface.UploadSurfaces = append(surface.UploadSurfaces, normalizedForm.Action)
				}
			}
			if strings.Contains(actionPath, "search") {
				if _, ok := seenSearch[normalizedForm.Action]; !ok {
					seenSearch[normalizedForm.Action] = struct{}{}
					surface.SearchSurfaces = append(surface.SearchSurfaces, normalizedForm.Action)
				}
			}

			for _, input := range form.Inputs {
				if input.Name != "" {
					if _, ok := seenInputs[input.Name]; !ok {
						seenInputs[input.Name] = struct{}{}
						surface.Inputs = append(surface.Inputs, input.Name)
					}
				}
				if input.Type == "hidden" && input.Name != "" {
					if _, ok := seenHidden[input.Name]; !ok {
						seenHidden[input.Name] = struct{}{}
						surface.HiddenFields = append(surface.HiddenFields, input.Name)
					}
				}
				nameLower := strings.ToLower(input.Name)
				if looksObjectID(nameLower) {
					if _, ok := seenObjectIDs[input.Name]; !ok {
						seenObjectIDs[input.Name] = struct{}{}
						surface.ObjectIDs = append(surface.ObjectIDs, input.Name)
					}
				}
				if looksVulnParam(nameLower) {
					if _, ok := seenVulnParams[input.Name]; !ok {
						seenVulnParams[input.Name] = struct{}{}
						surface.VulnerableParams = append(surface.VulnerableParams, input.Name)
					}
				}
			}

			if method == "POST" && strings.Contains(actionPath, "api") {
				if _, ok := seenAPIs[normalizedForm.Action]; !ok {
					seenAPIs[normalizedForm.Action] = struct{}{}
					surface.APIRoutes = append(surface.APIRoutes, normalizedForm.Action)
				}
			}
		}

		for _, link := range result.Links {
			normalizedLink, inScope, externalThirdParty := normalizeAttackSurfaceLocation(parsedURL, link)
			if externalThirdParty != "" {
				if _, ok := seenThirdParty[externalThirdParty]; !ok {
					seenThirdParty[externalThirdParty] = struct{}{}
					surface.ThirdPartyServices = append(surface.ThirdPartyServices, externalThirdParty)
				}
			}
			if !inScope {
				continue
			}

			linkLower := strings.ToLower(normalizedLink)
			if strings.Contains(linkLower, "/wp-json") || strings.Contains(linkLower, "/api/") {
				if _, ok := seenAPIs[normalizedLink]; !ok {
					seenAPIs[normalizedLink] = struct{}{}
					surface.APIRoutes = append(surface.APIRoutes, normalizedLink)
				}
			}
			if strings.Contains(linkLower, "/admin") || strings.Contains(linkLower, "/wp-admin") || strings.Contains(linkLower, "/login") {
				if _, ok := seenAdmin[normalizedLink]; !ok {
					seenAdmin[normalizedLink] = struct{}{}
					surface.AdminPaths = append(surface.AdminPaths, normalizedLink)
				}
			}
			if strings.Contains(linkLower, "forgot") || strings.Contains(linkLower, "reset") {
				if _, ok := seenReset[normalizedLink]; !ok {
					seenReset[normalizedLink] = struct{}{}
					surface.ResetFlows = append(surface.ResetFlows, normalizedLink)
				}
			}
			if strings.Contains(linkLower, "search") {
				if _, ok := seenSearch[normalizedLink]; !ok {
					seenSearch[normalizedLink] = struct{}{}
					surface.SearchSurfaces = append(surface.SearchSurfaces, normalizedLink)
				}
			}
			if strings.Contains(linkLower, "upload") {
				if _, ok := seenUpload[normalizedLink]; !ok {
					seenUpload[normalizedLink] = struct{}{}
					surface.UploadSurfaces = append(surface.UploadSurfaces, normalizedLink)
				}
			}
		}
	}

	for _, link := range crawlLinks {
		normalizedLink, inScope, externalThirdParty := normalizeAttackSurfaceLocation(parsedURL, link)
		if externalThirdParty != "" {
			if _, ok := seenThirdParty[externalThirdParty]; !ok {
				seenThirdParty[externalThirdParty] = struct{}{}
				surface.ThirdPartyServices = append(surface.ThirdPartyServices, externalThirdParty)
			}
		}
		if !inScope {
			continue
		}

		linkLower := strings.ToLower(normalizedLink)
		if strings.Contains(linkLower, "/wp-json") || strings.Contains(linkLower, "/api/") {
			if _, ok := seenAPIs[normalizedLink]; !ok {
				seenAPIs[normalizedLink] = struct{}{}
				surface.APIRoutes = append(surface.APIRoutes, normalizedLink)
			}
		}
		if strings.Contains(linkLower, "/admin") || strings.Contains(linkLower, "/wp-admin") || strings.Contains(linkLower, "/login") {
			if _, ok := seenAdmin[normalizedLink]; !ok {
				seenAdmin[normalizedLink] = struct{}{}
				surface.AdminPaths = append(surface.AdminPaths, normalizedLink)
			}
		}
		if strings.Contains(linkLower, "forgot") || strings.Contains(linkLower, "reset") {
			if _, ok := seenReset[normalizedLink]; !ok {
				seenReset[normalizedLink] = struct{}{}
				surface.ResetFlows = append(surface.ResetFlows, normalizedLink)
			}
		}
		if strings.Contains(linkLower, "search") {
			if _, ok := seenSearch[normalizedLink]; !ok {
				seenSearch[normalizedLink] = struct{}{}
				surface.SearchSurfaces = append(surface.SearchSurfaces, normalizedLink)
			}
		}
		if strings.Contains(linkLower, "upload") {
			if _, ok := seenUpload[normalizedLink]; !ok {
				seenUpload[normalizedLink] = struct{}{}
				surface.UploadSurfaces = append(surface.UploadSurfaces, normalizedLink)
			}
		}
	}

	surface.CMS = detectCMS(surface.Technologies)
	surface.Framework = detectFramework(surface.Technologies)

	if surface.CMS == "wordpress" {
		hypotheses["wordpress-rest-users"] = struct{}{}
		hypotheses["wordpress-xmlrpc"] = struct{}{}
	}
	if len(surface.ResetFlows) > 0 {
		hypotheses["weak-reset-flow"] = struct{}{}
	}
	if len(surface.ObjectIDs) > 0 {
		hypotheses["idor"] = struct{}{}
	}
	if len(surface.UploadSurfaces) > 0 {
		hypotheses["upload-validation"] = struct{}{}
	}
	if len(surface.VulnerableParams) > 0 {
		hypotheses["injection-probes"] = struct{}{}
	}

	for hypothesis := range hypotheses {
		surface.PriorityHypotheses = append(surface.PriorityHypotheses, hypothesis)
	}

	sort.Strings(surface.Technologies)
	sort.Strings(surface.Inputs)
	sort.Strings(surface.HiddenFields)
	sort.Strings(surface.Cookies)
	sort.Strings(surface.AuthFlows)
	sort.Strings(surface.ResetFlows)
	sort.Strings(surface.UploadSurfaces)
	sort.Strings(surface.SearchSurfaces)
	sort.Strings(surface.APIRoutes)
	sort.Strings(surface.ObjectIDs)
	sort.Strings(surface.AdminPaths)
	sort.Strings(surface.VulnerableParams)
	sort.Strings(surface.ThirdPartyServices)
	sort.Strings(surface.PriorityHypotheses)
	if targetHost != "" && isDocumentationIP(targetHost) {
		surface.PriorityHypotheses = appendUnique(surface.PriorityHypotheses, "target-host-uses-documentation-ip")
	}

	return surface, nil
}

func parseAttackSurfaceInputs(action AttackSurfaceMapAction) ([]HTTPExtractResult, []string, error) {
	extractRaw := strings.TrimSpace(action.ExtractResults)
	crawlRaw := strings.TrimSpace(action.CrawlResults)

	extractResults := make([]HTTPExtractResult, 0, 1)
	crawlLinks := make([]string, 0)

	switch {
	case extractRaw == "" || strings.EqualFold(extractRaw, "none"):
	case strings.HasPrefix(extractRaw, "["):
		if err := json.Unmarshal([]byte(extractRaw), &extractResults); err != nil {
			return nil, nil, fmt.Errorf("failed to parse extract_results: %w", err)
		}
	case strings.HasPrefix(extractRaw, "{"):
		var single HTTPExtractResult
		if err := json.Unmarshal([]byte(extractRaw), &single); err != nil {
			return nil, nil, fmt.Errorf("failed to parse extract_results: %w", err)
		}
		extractResults = append(extractResults, single)
	default:
		// Treat non-JSON strings as raw crawl/link output rather than a hard error.
		for _, line := range strings.Split(extractRaw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			crawlLinks = append(crawlLinks, line)
		}
	}

	switch {
	case crawlRaw == "" || strings.EqualFold(crawlRaw, "none"):
	case strings.HasPrefix(crawlRaw, "["):
		var links []string
		if err := json.Unmarshal([]byte(crawlRaw), &links); err == nil {
			crawlLinks = append(crawlLinks, links...)
		}
	default:
		for _, line := range strings.Split(crawlRaw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			crawlLinks = append(crawlLinks, line)
		}
	}

	return extractResults, crawlLinks, nil
}

func detectCMS(technologies []string) string {
	for _, tech := range technologies {
		if strings.EqualFold(tech, "wordpress") {
			return "wordpress"
		}
	}
	return ""
}

func detectFramework(technologies []string) string {
	for _, tech := range technologies {
		low := strings.ToLower(tech)
		switch {
		case strings.Contains(low, "laravel"), strings.Contains(low, "asp.net"), strings.Contains(low, "django"), strings.Contains(low, "next.js"), strings.Contains(low, "nuxt"):
			return tech
		}
	}
	return ""
}

func normalizeAttackSurfaceLocation(base *url.URL, raw string) (normalized string, inScope bool, thirdParty string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false, ""
	}

	if strings.HasPrefix(raw, "/") {
		return raw, true, ""
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return "", false, ""
	}
	if !parsed.IsAbs() {
		resolved := base.ResolveReference(parsed)
		if resolved == nil {
			return "", false, ""
		}
		if resolved.Hostname() == "" || isDocumentationIP(resolved.Hostname()) {
			return "", false, ""
		}
		return resolved.RequestURI(), attackSurfaceHostInScope(base.Hostname(), resolved.Hostname()), ""
	}

	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false, ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || isDocumentationIP(host) {
		return "", false, ""
	}
	if attackSurfaceHostInScope(base.Hostname(), host) {
		return raw, true, ""
	}
	if looksThirdPartyHost(host) {
		return "", false, raw
	}
	return "", false, ""
}

func attackSurfaceHostInScope(baseHost, candidateHost string) bool {
	baseHost = strings.ToLower(strings.TrimSpace(baseHost))
	candidateHost = strings.ToLower(strings.TrimSpace(candidateHost))
	if baseHost == "" || candidateHost == "" {
		return false
	}
	return candidateHost == baseHost || strings.HasSuffix(candidateHost, "."+baseHost)
}

func looksThirdPartyHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return strings.Contains(host, "cdn.") || strings.Contains(host, "googleapis.com") || strings.Contains(host, "cloudflare")
}

func appendUnique(values []string, value string) []string {
	for _, current := range values {
		if current == value {
			return values
		}
	}
	return append(values, value)
}

func looksObjectID(name string) bool {
	keywords := []string{"id", "user_id", "account_id", "student_id", "application_id", "order_id", "invoice_id"}
	for _, keyword := range keywords {
		if name == keyword || strings.Contains(name, keyword) {
			return true
		}
	}
	return false
}

func looksVulnParam(name string) bool {
	keywords := []string{"redirect", "url", "next", "return", "file", "path", "cmd", "search", "query", "id"}
	for _, keyword := range keywords {
		if name == keyword || strings.Contains(name, keyword) {
			return true
		}
	}
	return false
}
