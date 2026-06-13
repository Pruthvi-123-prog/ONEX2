package tools

import "context"

// VisionCaller lets a tool ask a vision-capable LLM about a screenshot without
// importing the providers package (which would create an import cycle, since
// providers imports tools). The concrete implementation lives on flowProvider
// in pkg/providers/provider.go.
//
// optionType selects the configured model slot (a pconfig.ProviderOptionsType
// value such as "pentester"); it is passed as a plain string to keep this
// package free of a pconfig dependency. imageBase64 is the raw base64 PNG
// payload (no data: prefix) — the implementation wraps it as a data URI.
//
// Vision capability is model-dependent and there is no capability flag, so a
// non-multimodal model simply returns an error here; callers must degrade
// gracefully rather than treat that as fatal.
type VisionCaller interface {
	CallVision(ctx context.Context, optionType, systemPrompt, userPrompt, imageBase64 string) (string, error)
}
