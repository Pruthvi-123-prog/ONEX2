package tools

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"pentagi/pkg/docker"

	"github.com/docker/docker/api/types/container"
)

var onexRuntimeTools = []string{
	"bash",
	"curl",
	"wget",
	"jq",
	"python3",
	"dig",
	"nslookup",
	"host",
	"whois",
	"openssl",
	"nc",
	"nmap",
	"sqlmap",
	"nuclei",
	"httpx",
	"katana",
	"subfinder",
}

type RuntimeInventory struct {
	ContainerImage    string            `json:"container_image"`
	ContainerName     string            `json:"container_name"`
	Error             string            `json:"error,omitempty"`
	LastHealthcheckAt time.Time         `json:"last_healthcheck_at"`
	Missing           []string          `json:"missing"`
	NucleiTemplates   string            `json:"nuclei_templates"`
	ToolPaths         map[string]string `json:"tool_paths"`
	Tools             map[string]string `json:"tools"`
}

func (ri RuntimeInventory) PromptSummary() string {
	if ri.Error != "" {
		return fmt.Sprintf("Runtime inventory unavailable: %s", ri.Error)
	}

	available := make([]string, 0, len(ri.Tools))
	missing := make([]string, 0, len(ri.Missing))
	for _, name := range sortedRuntimeToolNames(ri.Tools) {
		if ri.Tools[name] == "available" {
			if path := strings.TrimSpace(ri.ToolPaths[name]); path != "" {
				available = append(available, fmt.Sprintf("%s=%s", name, path))
			} else {
				available = append(available, name)
			}
			continue
		}
		missing = append(missing, name)
	}

	if len(missing) == 0 {
		missing = []string{"none"}
	}

	return fmt.Sprintf(
		"Runtime image: %s\nInstalled tools: %s\nMissing tools: %s\nNuclei templates: %s\nLast healthcheck: %s",
		valueOrFallback(ri.ContainerImage, "unknown"),
		strings.Join(available, ", "),
		strings.Join(missing, ", "),
		valueOrFallback(ri.NucleiTemplates, "missing"),
		ri.LastHealthcheckAt.UTC().Format(time.RFC3339),
	)
}

func CollectRuntimeInventory(
	ctx context.Context,
	dockerClient docker.DockerClient,
	containerName string,
	image string,
) (RuntimeInventory, error) {
	inventory := RuntimeInventory{
		ContainerImage:    image,
		ContainerName:     containerName,
		LastHealthcheckAt: time.Now().UTC(),
		NucleiTemplates:   "missing",
		ToolPaths:         make(map[string]string, len(onexRuntimeTools)),
		Tools:             make(map[string]string, len(onexRuntimeTools)),
	}

	isRunning, err := dockerClient.IsContainerRunning(ctx, containerName)
	if err != nil {
		inventory.Error = fmt.Sprintf("failed to verify runtime container: %v", err)
		return inventory, err
	}
	if !isRunning {
		err = fmt.Errorf("runtime container %q is not running", containerName)
		inventory.Error = err.Error()
		return inventory, err
	}

	command := strings.Join([]string{
		"for tool in " + strings.Join(onexRuntimeTools, " ") + "; do",
		"  if path=$(command -v \"$tool\" 2>/dev/null); then",
		"    printf 'TOOL|%s|available|%s\\n' \"$tool\" \"$path\";",
		"  else",
		"    printf 'TOOL|%s|missing|\\n' \"$tool\";",
		"  fi;",
		"done;",
		"templates='';",
		"for path in \"${NUCLEI_TEMPLATES:-}\" /root/nuclei-templates /home/*/nuclei-templates /usr/share/nuclei-templates; do",
		"  if [ -n \"$path\" ] && [ -d \"$path\" ] && [ -z \"$templates\" ]; then templates=\"$path\"; fi;",
		"done;",
		"printf 'NUCLEI|%s\\n' \"${templates:-missing}\";",
	}, " ")

	createResp, err := dockerClient.ContainerExecCreate(ctx, containerName, container.ExecOptions{
		Cmd:          []string{"sh", "-c", command},
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		inventory.Error = fmt.Sprintf("failed to create runtime inventory exec: %v", err)
		return inventory, err
	}

	resp, err := dockerClient.ContainerExecAttach(ctx, createResp.ID, container.ExecAttachOptions{})
	if err != nil {
		inventory.Error = fmt.Sprintf("failed to attach runtime inventory exec: %v", err)
		return inventory, err
	}
	defer resp.Close()

	var output bytes.Buffer
	if _, err := io.Copy(&output, resp.Reader); err != nil && err != io.EOF {
		inventory.Error = fmt.Sprintf("failed to read runtime inventory output: %v", err)
		return inventory, err
	}

	inspect, err := dockerClient.ContainerExecInspect(ctx, createResp.ID)
	if err != nil {
		inventory.Error = fmt.Sprintf("failed to inspect runtime inventory exec: %v", err)
		return inventory, err
	}
	if inspect.ExitCode != 0 {
		err = fmt.Errorf("runtime inventory command exited with code %d", inspect.ExitCode)
		inventory.Error = err.Error()
		return inventory, err
	}

	parseRuntimeInventoryOutput(strings.TrimSpace(output.String()), &inventory)
	return inventory, nil
}

func parseRuntimeInventoryOutput(output string, inventory *RuntimeInventory) {
	if inventory == nil {
		return
	}

	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		switch {
		case strings.HasPrefix(line, "TOOL|"):
			parts := strings.SplitN(line, "|", 4)
			if len(parts) < 4 {
				continue
			}
			name := strings.TrimSpace(parts[1])
			status := strings.TrimSpace(parts[2])
			path := strings.TrimSpace(parts[3])
			inventory.Tools[name] = status
			if path != "" {
				inventory.ToolPaths[name] = path
			}
		case strings.HasPrefix(line, "NUCLEI|"):
			inventory.NucleiTemplates = strings.TrimSpace(strings.TrimPrefix(line, "NUCLEI|"))
		}
	}

	missing := make([]string, 0)
	for _, name := range sortedRuntimeToolNames(inventory.Tools) {
		if inventory.Tools[name] != "available" {
			missing = append(missing, name)
		}
	}
	inventory.Missing = missing
}

func sortedRuntimeToolNames(tools map[string]string) []string {
	names := make([]string, 0, len(tools))
	for name := range tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func valueOrFallback(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
