package tools

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pentagi/pkg/database"
	"pentagi/pkg/docker"
	obs "pentagi/pkg/observability"
	"pentagi/pkg/observability/langfuse"

	"github.com/docker/docker/api/types/container"
	"github.com/sirupsen/logrus"
)

// PrimaryTerminalNamePrefix is the prefix used for all primary terminal container names.
const PrimaryTerminalNamePrefix = "pentagi-terminal-"

const (
	maxExplicitExecCommandTimeout = 3 * time.Hour
	defaultExtraExecTimeout       = 5 * time.Second
	defaultQuickCheckTimeout      = 500 * time.Millisecond

	// ANSI terminal color codes (aligned with PentAGI UI palette)
	ansiColorInputCmd  = "\033[96m" // Bright Cyan - matches UI blue accents
	ansiColorSystemMsg = "\033[92m" // Bright Green - universal success/info
	ansiColorReset     = "\033[0m"  // Reset to default
	ansiLineTerminator = "\r\n"     // CRLF for terminal compatibility
)

type execResult struct {
	output string
	err    error
}

type terminal struct {
	flowID             int64
	taskID             *int64
	subtaskID          *int64
	containerID        int64
	containerLID       string
	dockerClient       docker.DockerClient
	tlp                TermLogProvider
	defaultExecTimeout time.Duration
	stateStore         *onexStateStore
}

type onexTerminalGuard struct {
	blockCommand         bool
	useNativeHTTPExtract bool
	reason               string
}

func NewTerminalTool(
	flowID int64,
	taskID, subtaskID *int64,
	containerID int64, containerLID string,
	dockerClient docker.DockerClient,
	tlp TermLogProvider,
	dataDir string,
	defaultExecTimeout time.Duration,
) Tool {
	return &terminal{
		flowID:             flowID,
		taskID:             taskID,
		subtaskID:          subtaskID,
		containerID:        containerID,
		containerLID:       containerLID,
		dockerClient:       dockerClient,
		tlp:                tlp,
		defaultExecTimeout: defaultExecTimeout,
		stateStore:         newONEXStateStore(flowID, dataDir),
	}
}

func (t *terminal) configuredExecTimeout() time.Duration {
	if t.defaultExecTimeout <= 0 || t.defaultExecTimeout > maxExplicitExecCommandTimeout {
		// Zero, negative, or above the operator ceiling: cap to the maximum allowed value.
		// Agents must never execute commands without a time bound.
		return maxExplicitExecCommandTimeout
	}

	return t.defaultExecTimeout
}

func (t *terminal) normalizeExecTimeout(timeout time.Duration) time.Duration {
	switch defaultExecTimeout := t.configuredExecTimeout() + defaultExtraExecTimeout; {
	case timeout > 0 && timeout <= defaultExecTimeout:
		return timeout
	default:
		return defaultExecTimeout
	}
}

func (t *terminal) wrapCommandResult(ctx context.Context, args json.RawMessage, name, result string, err error) (string, error) {
	result = rewriteKnownRuntimeToolFailures(result)
	ctx, observation := obs.Observer.NewObservation(ctx)
	if err != nil {
		observation.Event(
			langfuse.WithEventName("terminal tool error swallowed"),
			langfuse.WithEventInput(args),
			langfuse.WithEventStatus(err.Error()),
			langfuse.WithEventLevel(langfuse.ObservationLevelWarning),
			langfuse.WithEventMetadata(langfuse.Metadata{
				"tool_name": name,
				"error":     err.Error(),
			}),
		)

		logrus.WithContext(ctx).WithError(err).WithFields(logrus.Fields{
			"tool":   name,
			"result": result[:min(len(result), 1000)],
		}).Error("terminal tool failed")
		return buildTerminalFailureResult(args, name, result, err), nil
	}
	return result, nil
}

func buildTerminalFailureResult(args json.RawMessage, name, result string, err error) string {
	if name != TerminalToolName {
		return fmt.Sprintf(
			"tool_error\nname: %s\nerror: %v\nresult: %s\nretry_hint: do not retry identical command without modification",
			name,
			err,
			strings.TrimSpace(result),
		)
	}

	var action TerminalAction
	_ = json.Unmarshal(args, &action)

	errorCategory := "execution_failure"
	retryHint := "do not retry identical command without modification; classify the failure and pivot if needed"
	suggestedCorrection := ""
	lowerResult := strings.ToLower(result)
	lowerError := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lowerResult, "flag provided but not defined"):
		errorCategory = "invalid_flag"
	case strings.Contains(lowerResult, "operation not permitted") || strings.Contains(lowerError, "operation not permitted"):
		errorCategory = "operation_not_permitted"
	case strings.Contains(lowerResult, "permission denied") || strings.Contains(lowerError, "permission denied"):
		errorCategory = "permission_error"
	case strings.Contains(lowerResult, "no such file") || strings.Contains(lowerResult, "not found"):
		errorCategory = "missing_path_or_binary"
	case strings.Contains(lowerResult, "template") && strings.Contains(lowerResult, "not"):
		errorCategory = "missing_template"
	case strings.Contains(lowerError, "timeout"):
		errorCategory = "timeout"
	}

	if correction := suggestTerminalCorrection(action.Input, lowerResult, lowerError); correction != "" {
		suggestedCorrection = correction
	}

	var builder strings.Builder
	builder.WriteString("terminal_command_failed\n")
	builder.WriteString(fmt.Sprintf("command: %s\n", action.Input))
	builder.WriteString(fmt.Sprintf("cwd: %s\n", action.Cwd))
	builder.WriteString(fmt.Sprintf("error: %v\n", err))
	builder.WriteString(fmt.Sprintf("error_category: %s\n", errorCategory))
	builder.WriteString(fmt.Sprintf("tactic_family: %s\n", TerminalTacticFamily(action.Input)))
	builder.WriteString(fmt.Sprintf("failure_type: %s\n", ClassifyTerminalFailure(action.Input, result)))
	builder.WriteString("terminal_error: true\n")
	builder.WriteString("recoverable: true\n")
	builder.WriteString("retry_same_command: false\n")
	builder.WriteString("instruction: Do not retry identical command. Pivot to an available tool or report blocker.\n")
	builder.WriteString(fmt.Sprintf("retry_hint: %s\n", retryHint))
	builder.WriteString("attempt_number: tracked_by_scan_attempt_tracker\n")
	builder.WriteString("family_exhausted: tracked_by_scan_attempt_tracker\n")
	if recommendations := TerminalRecommendedNextMethods(action.Input, ClassifyTerminalFailure(action.Input, result)); len(recommendations) > 0 {
		builder.WriteString("recommended_next_methods:\n")
		for _, recommendation := range recommendations {
			builder.WriteString(fmt.Sprintf("- %s\n", recommendation))
		}
	}
	if suggestedCorrection != "" {
		builder.WriteString(fmt.Sprintf("suggested_correction: %s\n", suggestedCorrection))
	}
	builder.WriteString("repeated_command: unknown\n")
	builder.WriteString("stdout_stderr:\n")
	builder.WriteString(strings.TrimSpace(result))

	return builder.String()
}

func TerminalTacticFamily(command string) string {
	cmd := strings.ToLower(strings.TrimSpace(command))
	switch {
	case cmd == "":
		return "unknown"
	case strings.Contains(cmd, "nuclei"):
		return "nuclei_scan"
	case strings.Contains(cmd, "sqlmap"):
		return "sql_injection_probe"
	case strings.Contains(cmd, "gobuster"):
		return "directory_enum_gobuster"
	case strings.Contains(cmd, "ffuf"):
		return "directory_enum_ffuf"
	case strings.Contains(cmd, "feroxbuster"):
		return "directory_enum_ferox"
	case strings.Contains(cmd, "katana"):
		return "directory_enum_katana"
	case strings.Contains(cmd, "dirb") || strings.Contains(cmd, "dirsearch"):
		return "directory_enum_dirb"
	case strings.Contains(cmd, "sslscan") || strings.Contains(cmd, "testssl") ||
		strings.Contains(cmd, "openssl s_client"):
		return "tls_scan"
	case strings.Contains(cmd, "dnsx") || strings.Contains(cmd, "subfinder") ||
		strings.Contains(cmd, "assetfinder") || strings.Contains(cmd, "amass") ||
		strings.Contains(cmd, "sublist3r") || strings.Contains(cmd, "dnsrecon"):
		return "dns_enum"
	case strings.Contains(cmd, "nmap") || strings.Contains(cmd, "masscan") ||
		strings.Contains(cmd, "naabu"):
		return "port_scan"
	case strings.Contains(cmd, "hydra") || strings.Contains(cmd, "medusa") ||
		strings.Contains(cmd, "patator") || strings.Contains(cmd, "ncrack"):
		return "credential_attack"
	case strings.Contains(cmd, "httpx") || strings.Contains(cmd, "whatweb") ||
		strings.Contains(cmd, "wafw00f") || strings.Contains(cmd, "curl -i") ||
		strings.Contains(cmd, "curl -k -i") || strings.Contains(cmd, "curl -k -l") ||
		strings.Contains(cmd, "curl -l"):
		return "http_fingerprint"
	case strings.Contains(cmd, "curl") || strings.Contains(cmd, "wget"):
		return "manual_http_validation"
	default:
		return "unknown"
	}
}

func terminalFailureType(errorCategory, command, lowerResult, lowerError string) string {
	switch {
	case strings.Contains(lowerResult, "error_category: credential_prereq_missing"):
		return "credential_prereq_missing"
	case strings.Contains(lowerResult, "there is no service \"https\"") || strings.Contains(lowerResult, "there is no service 'https'"):
		return "invalid_service_module"
	case strings.Contains(lowerResult, "invalid ip address on line") || strings.Contains(lowerResult, "failed: error reading from include file"):
		return "invalid_target_format"
	case strings.Contains(lowerResult, "can not be used domain(d) or wordlist(w) flag") ||
		strings.Contains(lowerResult, "missing wordlist(w) flag required with domain(d) input"):
		return "invalid_flag_combo"
	case strings.Contains(lowerResult, "failed to resolve"):
		return "hostname_resolution_failure"
	case strings.Contains(lowerResult, "not found") && strings.Contains(lowerResult, "\\b["):
		return "malformed_shell_syntax"
	case strings.Contains(lowerResult, "missing wordlist"):
		return "missing_wordlist"
	case strings.Contains(lowerResult, "could not find template") || strings.Contains(lowerResult, "no templates provided"):
		return "missing_template"
	case strings.Contains(lowerResult, "flag provided but not defined"):
		return "invalid_flag"
	case strings.Contains(lowerResult, "operation not permitted") || strings.Contains(lowerError, "operation not permitted"):
		return "operation_not_permitted"
	default:
		return errorCategory
	}
}

func ClassifyTerminalFailure(command, result string) string {
	lowerResult := strings.ToLower(result)
	errorCategory := "execution_failure"
	switch {
	case strings.Contains(lowerResult, "error_category: invalid_flag") || strings.Contains(lowerResult, "flag provided but not defined"):
		errorCategory = "invalid_flag"
	case strings.Contains(lowerResult, "error_category: missing_template") ||
		(strings.Contains(lowerResult, "template") && strings.Contains(lowerResult, "could not find")):
		errorCategory = "missing_template"
	case strings.Contains(lowerResult, "error_category: timeout") || strings.Contains(lowerResult, "timed out") || strings.Contains(lowerResult, "context deadline"):
		errorCategory = "timeout"
	case strings.Contains(lowerResult, "operation not permitted"):
		errorCategory = "operation_not_permitted"
	case strings.Contains(lowerResult, "permission denied"):
		errorCategory = "permission_error"
	case strings.Contains(lowerResult, "error_category: runtime_install_blocked") || strings.Contains(lowerResult, "command blocked"):
		errorCategory = "runtime_install_blocked"
	case strings.Contains(lowerResult, "no such file") || strings.Contains(lowerResult, "not found"):
		errorCategory = "missing_path_or_binary"
	}

	return terminalFailureType(errorCategory, command, lowerResult, "")
}

func TerminalRecommendedNextMethods(command, failureType string) []string {
	family := TerminalTacticFamily(command)
	if strings.HasPrefix(family, "directory_enum") {
		family = "directory_enum"
	}
	switch family {
	case "nuclei_scan":
		return []string{
			"Stop guessing template filenames; use nuclei -u <url> -as -severity low,medium,high,critical.",
			"Use nuclei -tl or -tags instead of inventing template file paths.",
			"Pivot to nikto, httpx, browser/native HTTP checks, or an online scanner if templates remain unavailable.",
		}
	case "port_scan":
		if strings.Contains(strings.ToLower(command), "naabu") && failureType == "invalid_flag" {
			return []string{
				"Run `naabu -h` once and use the supported host list flag or stdin mode for this build before retrying.",
				"Pipe the target list with `cat hosts.txt | naabu -silent` or use the build-specific list flag instead of unsupported variants such as -host-file.",
				"If naabu remains incompatible, pivot to `nmap -Pn --top-ports 100 --open <host>` or URL-safe HTTP fingerprinting.",
			}
		}
		if failureType == "invalid_target_format" || failureType == "hostname_resolution_failure" {
			return []string{
				"Resolve hostnames first with dig/dnsx and scan the resulting host or IP, not an unresolved list entry.",
				"Use nmap -Pn --top-ports 100 --open <host> for bounded validation after resolution succeeds.",
				"Prefer httpx or http_extract for URL-only targets before broad host scanning.",
			}
		}
		return []string{
			"For URL-only web targets, prefer curl/httpx fingerprinting before more port scans.",
			"If scanning is needed, use nmap -Pn --top-ports 100 --open <host> with a host, not a URL.",
			"Avoid masscan unless broad TCP discovery is explicitly required and syntax is verified.",
		}
	case "dns_enum":
		return []string{
			"Use subfinder -d <domain> -silent for passive discovery and assetfinder --subs-only <domain> for additional passive results.",
			"Use dnsx with stdin or -l for resolution, and reserve -d only for brute force with a verified -w wordlist.",
			"Convert enumerated subdomains into a clean, deduplicated host list before passing them to any scanner.",
		}
	case "credential_attack":
		return []string{
			"Credential attacks are not generic recon. Do not run credential tooling until http_extract or attack_surface_map has identified a real login form, action, and method.",
			"For Hydra against web logins, use a real module such as http-post-form or https-post-form instead of passing a raw URL as the service.",
			"If the login flow is still unclear, gather form fields, CSRF tokens, and response behavior first.",
		}
	case "directory_enum":
		return []string{
			"Confirm the wordlist path exists before running enumeration.",
			"Use /usr/share/dirb/wordlists/common.txt if present, or pivot to crawler/browser discovery.",
		}
	case "http_fingerprint":
		return []string{
			"Use httpx -silent -status-code -title -tech-detect -content-length -follow-redirects.",
			"Use curl -k -I -L <url> for fast header and redirect checks.",
		}
	default:
		if failureType == "invalid_flag" || failureType == "invalid_flag_combo" {
			return []string{"Check the local tool help once, then retry with known-good minimal syntax or pivot."}
		}
		return nil
	}
}

func rewriteKnownRuntimeToolFailures(result string) string {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return result
	}

	if strings.Contains(trimmed, "/usr/lib/nmap/nmap: Operation not permitted") {
		return trimmed + "\n\nRuntime note: nmap is blocked by container capability handling in this environment. Do not retry nmap repeatedly. Pivot to available web-safe tools such as httpx, naabu, curl, openssl s_client, sslscan, whatweb, or browser/native ONEX tools for HTTP analysis."
	}

	if strings.Contains(trimmed, "Could not find template '/usr/share/nuclei-templates") ||
		strings.Contains(trimmed, "Could not find template \"/usr/share/nuclei-templates") {
		return trimmed + "\n\nRuntime note: nuclei templates are not located under /usr/share/nuclei-templates in this environment. Use nuclei without a hardcoded stale template path, or use the live templates directory under /root/nuclei-templates."
	}

	return result
}

func (t *terminal) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if !t.IsAvailable() {
		return "", fmt.Errorf("terminal is not available")
	}

	logger := logrus.WithContext(ctx).WithFields(enrichLogrusFields(t.flowID, t.taskID, t.subtaskID, logrus.Fields{
		"tool": name,
		"args": string(args),
	}))

	switch name {
	case TerminalToolName:
		var action TerminalAction
		if err := json.Unmarshal(args, &action); err != nil {
			logger.WithError(err).Error("failed to unmarshal terminal action")
			return "", fmt.Errorf("failed to unmarshal terminal action: %w", err)
		}
		if decision := detectONEXTerminalGuard(action.Input); decision.blockCommand {
			return buildBlockedRuntimeInstallResult(action.Input, decision.reason), nil
		} else if decision.useNativeHTTPExtract {
			return fmt.Sprintf("ONEXTerminalGuard blocked raw HTTP extraction command. %s Use the %q tool instead.", decision.reason, HTTPExtractToolName), nil
		}
		if blocked := t.detectCredentialAttackGuard(action.Input); blocked != "" {
			return blocked, nil
		}
		timeout := t.normalizeExecTimeout(time.Duration(action.Timeout) * time.Second)
		if timeout > 0 {
			timeout += defaultExtraExecTimeout
		}
		result, err := t.ExecCommand(ctx, action.Cwd, action.Input, action.Detach.Bool(), timeout)
		return t.wrapCommandResult(ctx, args, name, result, err)
	case FileToolName:
		var action FileAction
		if err := json.Unmarshal(args, &action); err != nil {
			logger.WithError(err).Error("failed to unmarshal file action")
			return "", fmt.Errorf("failed to unmarshal file action: %w", err)
		}

		logger = logger.WithFields(logrus.Fields{
			"action": action.Action,
			"path":   action.Path,
		})

		switch action.Action {
		case ReadFile:
			result, err := t.ReadFile(ctx, t.flowID, action.Path)
			return t.wrapCommandResult(ctx, args, name, result, err)
		case WriteFile:
			result, err := t.WriteFile(ctx, t.flowID, action.Content, action.Path)
			return t.wrapCommandResult(ctx, args, name, result, err)
		default:
			logger.Error("unknown file action")
			return "", fmt.Errorf("unknown file action: %s", action.Action)
		}
	default:
		return "", fmt.Errorf("unknown tool: %s", name)
	}
}

func (t *terminal) ExecCommand(
	ctx context.Context,
	cwd, command string,
	detach bool,
	timeout time.Duration,
) (string, error) {
	containerName := PrimaryTerminalName(t.flowID)

	// create options for starting the exec process
	cmd := []string{
		"sh",
		"-c",
		command,
	}

	// verify container runtime status
	isRunning, err := t.dockerClient.IsContainerRunning(ctx, t.containerLID)
	if err != nil {
		return "", fmt.Errorf("runtime verification failed: %w", err)
	}
	if !isRunning {
		return "", fmt.Errorf("container runtime is not operational")
	}

	if cwd == "" {
		cwd = docker.WorkFolderPathInContainer
	}

	// Format command with working directory and ANSI styling
	styledCommand := fmt.Sprintf("%s $ %s%s%s%s", cwd, ansiColorInputCmd, command, ansiColorReset, ansiLineTerminator)
	_, err = t.tlp.PutMsg(ctx, database.TermlogTypeStdin, styledCommand, t.containerID, t.taskID, t.subtaskID)
	if err != nil {
		return "", fmt.Errorf("failed to put terminal log (stdin): %w", err)
	}

	timeout = t.normalizeExecTimeout(timeout)

	createResp, err := t.dockerClient.ContainerExecCreate(ctx, containerName, container.ExecOptions{
		Cmd:          cmd,
		AttachStdout: true,
		AttachStderr: true,
		WorkingDir:   cwd,
		Tty:          true,
	})
	if err != nil {
		return "", fmt.Errorf("failed to create exec process: %w", err)
	}

	if detach {
		resultChan := make(chan execResult, 1)
		detachedCtx := context.WithoutCancel(ctx)

		go func() {
			output, err := t.getExecResult(detachedCtx, createResp.ID, timeout)
			resultChan <- execResult{output: output, err: err}
		}()

		select {
		case result := <-resultChan:
			if result.err != nil {
				return "", fmt.Errorf("command failed: %w: %s", result.err, result.output)
			}
			if result.output == "" {
				return "Command completed in background with exit code 0", nil
			}
			return result.output, nil
		case <-time.After(defaultQuickCheckTimeout):
			return fmt.Sprintf("Command started in background with timeout %s (still running)", timeout), nil
		}
	}

	return t.getExecResult(ctx, createResp.ID, timeout)
}

func (t *terminal) getExecResult(ctx context.Context, id string, timeout time.Duration) (string, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	// attach to the exec process
	resp, err := t.dockerClient.ContainerExecAttach(ctx, id, container.ExecAttachOptions{
		Tty: true,
	})
	if err != nil {
		return "", fmt.Errorf("failed to attach to exec process: %w", err)
	}
	defer resp.Close()

	dst := bytes.Buffer{}
	errChan := make(chan error, 1)

	go func() {
		_, copyErr := io.Copy(&dst, resp.Reader)
		errChan <- copyErr
	}()

	select {
	case err := <-errChan:
		if err != nil && err != io.EOF {
			return "", fmt.Errorf("failed to copy output: %w", err)
		}
	case <-ctx.Done():
		// Close the response to unblock io.Copy
		resp.Close()

		// Wait for the copy goroutine to finish
		<-errChan

		suggestedTimeout := max(int(timeout.Seconds())-10, 10)
		return "", fmt.Errorf(
			"command execution timeout (%v). Partial output: %s. "+
				"HINT: If this is an interactive command (shell/REPL/listener), use detach=true. "+
				"For long batch commands, wrap with shell timeout utility: 'timeout %d <command>' to ensure clean completion",
			ctx.Err(),
			truncateString(dst.String(), 500),
			suggestedTimeout,
		)
	}

	// wait for the exec process to finish
	_, err = t.dockerClient.ContainerExecInspect(ctx, id)
	if err != nil {
		return "", fmt.Errorf("failed to inspect exec process: %w", err)
	}

	results := dst.String()
	// Style system output with color coding
	styledOutput := fmt.Sprintf("%s%s%s%s", ansiColorSystemMsg, results, ansiColorReset, ansiLineTerminator)
	_, err = t.tlp.PutMsg(ctx, database.TermlogTypeStdout, styledOutput, t.containerID, t.taskID, t.subtaskID)
	if err != nil {
		return "", fmt.Errorf("failed to put terminal log (stdout): %w", err)
	}

	if results == "" {
		results = "Command completed successfully with exit code 0. No output produced (silent success)"
	}

	return results, nil
}

func (t *terminal) ReadFile(ctx context.Context, flowID int64, path string) (string, error) {
	containerName := PrimaryTerminalName(flowID)

	isRunning, err := t.dockerClient.IsContainerRunning(ctx, t.containerLID)
	if err != nil {
		return "", fmt.Errorf("runtime verification failed: %w", err)
	}
	if !isRunning {
		return "", fmt.Errorf("container runtime is not operational")
	}

	cwd := docker.WorkFolderPathInContainer
	escapedPath := strings.ReplaceAll(path, "'", "'\"'\"'")
	catCommand := fmt.Sprintf("cat '%s'", escapedPath)
	// Format read file command with styling
	styledCommand := fmt.Sprintf("%s $ %s%s%s%s", cwd, ansiColorInputCmd, catCommand, ansiColorReset, ansiLineTerminator)
	_, err = t.tlp.PutMsg(ctx, database.TermlogTypeStdin, styledCommand, t.containerID, t.taskID, t.subtaskID)
	if err != nil {
		return "", fmt.Errorf("failed to put terminal log (read file cmd): %w", err)
	}

	reader, stats, err := t.dockerClient.CopyFromContainer(ctx, containerName, path)
	if err != nil {
		return "", fmt.Errorf("failed to copy file: %w", err)
	}
	defer reader.Close()

	var buffer strings.Builder
	tarReader := tar.NewReader(reader)
	for {
		tarHeader, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("failed to read tar header: %w", err)
		}

		if tarHeader.FileInfo().IsDir() {
			continue
		}

		if stats.Mode.IsDir() {
			buffer.WriteString("--------------------------------------------------\n")
			buffer.WriteString(
				fmt.Sprintf("'%s' file content (with size %d bytes) shown below:\n",
					tarHeader.Name, tarHeader.Size,
				),
			)
		}

		const maxReadFileSize int64 = 100 * 1024 * 1024 // 100 MB limit
		if tarHeader.Size > maxReadFileSize {
			return "", fmt.Errorf("file '%s' size %d exceeds maximum allowed size %d", tarHeader.Name, tarHeader.Size, maxReadFileSize)
		}
		if tarHeader.Size < 0 {
			return "", fmt.Errorf("file '%s' has invalid size %d", tarHeader.Name, tarHeader.Size)
		}

		var fileContent = make([]byte, tarHeader.Size)
		_, err = tarReader.Read(fileContent)
		if err != nil && err != io.EOF {
			return "", fmt.Errorf("failed to read file '%s' content: %w", tarHeader.Name, err)
		}
		buffer.Write(fileContent)

		if stats.Mode.IsDir() {
			buffer.WriteString("\n\n")
		}
	}

	content := buffer.String()
	// Style file content output
	styledContent := fmt.Sprintf("%s%s%s%s", ansiColorSystemMsg, content, ansiColorReset, ansiLineTerminator)
	_, err = t.tlp.PutMsg(ctx, database.TermlogTypeStdout, styledContent, t.containerID, t.taskID, t.subtaskID)
	if err != nil {
		return "", fmt.Errorf("failed to put terminal log (read file content): %w", err)
	}

	return content, nil
}

func (t *terminal) WriteFile(ctx context.Context, flowID int64, content string, path string) (string, error) {
	containerName := PrimaryTerminalName(flowID)

	isRunning, err := t.dockerClient.IsContainerRunning(ctx, t.containerLID)
	if err != nil {
		return "", fmt.Errorf("container runtime check failed: %w", err)
	}
	if !isRunning {
		return "", fmt.Errorf("target container is not operational")
	}

	// Docker SDK requires TAR format for file transfer
	tarBuffer := &bytes.Buffer{}
	archiveWriter := tar.NewWriter(tarBuffer)
	defer archiveWriter.Close()

	filename := filepath.Base(path)
	fileDescriptor := &tar.Header{
		Name: filename,
		Mode: 0600,
		Size: int64(len(content)),
	}
	err = archiveWriter.WriteHeader(fileDescriptor)
	if err != nil {
		return "", fmt.Errorf("tar archive header generation failed: %w", err)
	}

	_, err = archiveWriter.Write([]byte(content))
	if err != nil {
		return "", fmt.Errorf("tar archive content serialization failed: %w", err)
	}

	err = archiveWriter.Close()
	if err != nil {
		return "", fmt.Errorf("failed to close tar writer: %w", err)
	}

	dir := filepath.Dir(path)
	err = t.dockerClient.CopyToContainer(ctx, containerName, dir, tarBuffer, container.CopyToContainerOptions{
		AllowOverwriteDirWithFile: true,
	})
	if err != nil {
		return "", fmt.Errorf("container file transfer failed: %w", err)
	}

	// Format success message with styling
	successMsg := fmt.Sprintf("File successfully saved to %s", path)
	styledMsg := fmt.Sprintf("%s%s%s%s", ansiColorSystemMsg, successMsg, ansiColorReset, ansiLineTerminator)
	_, err = t.tlp.PutMsg(ctx, database.TermlogTypeStdin, styledMsg, t.containerID, t.taskID, t.subtaskID)
	if err != nil {
		return "", fmt.Errorf("failed to put terminal log (write file cmd): %w", err)
	}

	return fmt.Sprintf("Successfully wrote %d bytes to %s", len(content), path), nil
}

func PrimaryTerminalName(flowID int64) string {
	return fmt.Sprintf("%s%d", PrimaryTerminalNamePrefix, flowID)
}

func (t *terminal) IsAvailable() bool {
	return t.dockerClient != nil
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "... [truncated full size is " + strconv.Itoa(len(s)) + " bytes]"
}

func detectONEXTerminalGuard(command string) onexTerminalGuard {
	lower := strings.ToLower(command)
	installPatterns := []string{
		"apt-get install",
		"apt install",
		"apk add",
		"yum install",
		"dnf install",
		"pip install",
		"go install",
		"npm install",
	}
	rawHTTPPatterns := []string{
		"curl ",
		"curl.exe",
		"invoke-webrequest",
		"select-string",
		"findstr",
		"grep ",
	}

	if (strings.Contains(lower, "http://") || strings.Contains(lower, "https://")) &&
		(containsAny(lower, rawHTTPPatterns) &&
			(strings.Contains(lower, "| grep") || strings.Contains(lower, "| findstr") || strings.Contains(lower, "select-string") || strings.Contains(lower, "invoke-webrequest") || strings.Contains(lower, "curl "))) {
		return onexTerminalGuard{
			useNativeHTTPExtract: true,
			reason:               "The command matches shell-based HTTP fetching or response scraping that is brittle across Windows/PowerShell aliases.",
		}
	}

	if containsAny(lower, installPatterns) {
		return onexTerminalGuard{
			blockCommand: true,
			reason:       "Runtime package installation is disabled in ONEX scans. The tool is missing from the runtime image. Mark it unavailable and pivot to another method such as browser/native HTTP analysis, another installed tool, delegated research, or a relevant online service.",
		}
	}

	return onexTerminalGuard{}
}

func (t *terminal) detectCredentialAttackGuard(command string) string {
	if TerminalTacticFamily(command) != "credential_attack" {
		return ""
	}

	if !credentialCommandHasSupportedModule(command) {
		return buildBlockedCredentialAttackResult(command, "Credential attacks against web targets require a real web authentication module such as http-post-form or https-post-form. Passing a raw URL or service name like https is invalid.")
	}

	if !t.hasValidatedAuthSurface() {
		return buildBlockedCredentialAttackResult(command, "No validated login/authentication surface is currently stored in attack_surface or evidence. Gather the real form action, method, fields, and response behavior before attempting credential attacks.")
	}

	return ""
}

func (t *terminal) hasValidatedAuthSurface() bool {
	if t == nil || t.stateStore == nil || strings.TrimSpace(t.stateStore.dataDir) == "" {
		return false
	}

	var surface AttackSurfaceMap
	_ = t.stateStore.load("attack_surface.json", &surface)
	if len(surface.AuthFlows) > 0 || len(surface.Forms) > 0 {
		for _, form := range surface.Forms {
			action := strings.ToLower(strings.TrimSpace(form.Action))
			if strings.Contains(action, "login") || strings.Contains(action, "signin") {
				return true
			}
		}
		if len(surface.AuthFlows) > 0 {
			return true
		}
	}

	var evidence []Evidence
	_ = t.stateStore.load("evidence.json", &evidence)
	for _, item := range evidence {
		combined := strings.ToLower(strings.Join([]string{
			item.Endpoint,
			item.RequestSummary,
			item.Notes,
			item.ExtractedProof,
		}, "\n"))
		if strings.Contains(combined, "login") || strings.Contains(combined, "signin") || strings.Contains(combined, "authentication") {
			return true
		}
	}

	return false
}

func credentialCommandHasSupportedModule(command string) bool {
	lower := strings.ToLower(command)
	if !strings.Contains(lower, "hydra") && !strings.Contains(lower, "medusa") && !strings.Contains(lower, "patator") && !strings.Contains(lower, "ncrack") {
		return true
	}
	modules := []string{
		"http-get", "https-get",
		"http-head", "https-head",
		"http-post", "https-post",
		"http-post-form", "https-post-form",
		"http-form-post", "https-form-post",
		"http-get-form", "https-get-form",
	}
	for _, module := range modules {
		if strings.Contains(lower, module) {
			return true
		}
	}
	return false
}

func buildBlockedCredentialAttackResult(command, reason string) string {
	return fmt.Sprintf(
		"terminal_command_blocked\ncommand: %s\nterminal_error: true\nrecoverable: true\nretry_same_command: false\ninstruction: Stop credential attacks until you have a validated login surface and a matching web-auth module.\nerror_category: credential_prereq_missing\nfailure_type: credential_prereq_missing\ntactic_family: credential_attack\nreason: %s\nrecommended_next_methods:\n- Use http_extract on the login page and inspect forms, actions, methods, hidden fields, and CSRF tokens.\n- Build or refresh attack_surface_map before retrying any credential tooling.\n- Only retry with an explicit module such as http-post-form or https-post-form once the auth workflow is known.",
		command,
		reason,
	)
}

func buildBlockedRuntimeInstallResult(command, reason string) string {
	return fmt.Sprintf(
		"terminal_command_blocked\ncommand: %s\nterminal_error: true\nrecoverable: true\nretry_same_command: false\ninstruction: Do not retry identical command. Pivot to an available tool or report blocker.\nerror_category: runtime_install_blocked\nreason: %s",
		command,
		reason,
	)
}

func containsAny(s string, values []string) bool {
	for _, value := range values {
		if strings.Contains(s, value) {
			return true
		}
	}
	return false
}

func suggestTerminalCorrection(command, lowerResult, lowerError string) string {
	lowerCommand := strings.ToLower(command)

	switch {
	case strings.Contains(lowerCommand, "httpx ") && strings.Contains(lowerResult, "flag provided but not defined: -x"):
		return "httpx does not use curl-style -X. For basic probing use `httpx https://target.tld -silent`. For headers or status details use `httpx https://target.tld -silent -status-code -title -tech-detect`."
	case strings.Contains(lowerCommand, "httpx ") && strings.Contains(lowerResult, "flag provided but not defined"):
		return "The httpx flags are invalid. Run `httpx -h` first, then retry with positional targets like `httpx https://target.tld -silent` or `echo https://target.tld | httpx -silent`."
	case strings.Contains(lowerCommand, "dnsx ") && strings.Contains(lowerResult, "missing wordlist(w) flag required with domain(d) input"):
		return "dnsx `-d` is for subdomain brute force and requires `-w`. To resolve a known hostname, use `echo pharmacy.sdc.ac.in | dnsx -silent` or `dnsx -l hosts.txt -silent`."
	case strings.Contains(lowerCommand, "dnsx ") && strings.Contains(lowerResult, "list(l) flag can not be used domain(d) or wordlist(w) flag"):
		return "dnsx cannot combine `-l` with `-d` or `-w`. Use `subfinder -d target.tld -silent -o hosts.txt` for discovery, then `dnsx -l hosts.txt -silent` for resolution."
	case strings.Contains(lowerCommand, "hydra ") && strings.Contains(lowerResult, "there is no service \"https\""):
		return "Hydra expects a protocol module such as `http-post-form` or `https-post-form`, not a raw URL/service name. Extract the real login form first, then use a matching module with host, path, field names, failure marker, and port."
	case strings.Contains(lowerCommand, "masscan ") && strings.Contains(lowerResult, "invalid ip address on line"):
		return "masscan expects IP addresses in include files. Resolve the hostnames first with dnsx or dig, write the IPs to a file, or switch to `nmap -Pn --top-ports 100 --open <host>` for hostname-based validation."
	case strings.Contains(lowerCommand, "naabu ") && strings.Contains(lowerResult, "flag provided but not defined: -host-file"):
		return "This naabu build does not support `-host-file`. Use `-list <file>` if available in help output, or pipe targets with `cat hosts.txt | naabu -silent`."
	case strings.Contains(lowerCommand, "assetfinder ") && strings.Contains(lowerResult, "flag provided but not defined: -d"):
		return "assetfinder takes the domain as a positional argument. Use `assetfinder --subs-only target.tld` and capture stdout to a file if needed."
	case strings.Contains(lowerResult, "\\b[") && strings.Contains(lowerResult, "not found"):
		return "The shell pipeline contains malformed regex or escaping. Reduce it to simpler steps, verify each stage independently, and avoid complex one-line extraction until the inputs exist."
	case strings.Contains(lowerCommand, "openssl s_client") &&
		(strings.Contains(lowerResult, "name or service not known") || strings.Contains(lowerError, "name or service not known")) &&
		(strings.Contains(lowerCommand, "https://") || strings.Contains(lowerCommand, "http://")):
		return "openssl s_client expects a bare host in `-connect`, not a URL. Use `openssl s_client -connect pharmacy.sdc.ac.in:443 -servername pharmacy.sdc.ac.in`."
	case strings.Contains(lowerCommand, "nuclei ") && strings.Contains(lowerResult, "could not find template"):
		return "The nuclei template path is wrong. Prefer `nuclei -u https://target.tld -tags exposure` or inspect `/root/nuclei-templates` before passing `-t`."
	}

	return ""
}

func isDocumentationIP(host string) bool {
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	docCIDRs := []string{"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24"}
	for _, cidr := range docCIDRs {
		_, network, err := net.ParseCIDR(cidr)
		if err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}
