package providers

import (
	"strings"
	"testing"
)

func TestNormalizeAuthorizedPentestInput_URLOnlyTarget(t *testing.T) {
	got := normalizeAuthorizedPentestInput("https://archive.nptel.ac.in")

	if !strings.Contains(strings.ToLower(got), "authorized penetration test") {
		t.Fatalf("expected normalized prompt to describe authorized penetration test, got %q", got)
	}
	if !strings.Contains(got, "https://archive.nptel.ac.in") {
		t.Fatalf("expected normalized prompt to preserve target URL, got %q", got)
	}
	if !strings.Contains(strings.ToLower(got), "do not treat this as a content download") {
		t.Fatalf("expected normalized prompt to forbid content-download interpretation, got %q", got)
	}
	if !strings.Contains(got, "origin=https://archive.nptel.ac.in") {
		t.Fatalf("expected normalized prompt to include origin, got %q", got)
	}
	if !strings.Contains(got, "host=archive.nptel.ac.in") {
		t.Fatalf("expected normalized prompt to include host, got %q", got)
	}
	if !strings.Contains(strings.ToLower(got), "do not pass the raw input url directly to tools") {
		t.Fatalf("expected normalized prompt to include tool-safe targeting guidance, got %q", got)
	}
}

func TestNormalizeAuthorizedPentestInput_ExplicitInstructionUnchanged(t *testing.T) {
	input := "download the course materials from https://archive.nptel.ac.in"
	if got := normalizeAuthorizedPentestInput(input); got != input {
		t.Fatalf("expected explicit user instruction to remain unchanged, got %q", got)
	}
}

func TestNormalizeAuthorizedPentestInput_URLWithPathIncludesToolSafeTargets(t *testing.T) {
	got := normalizeAuthorizedPentestInput("https://atriadigitalcampus.com/EDUApp/")

	if !strings.Contains(got, "origin=https://atriadigitalcampus.com") {
		t.Fatalf("expected normalized prompt to reduce origin to site root, got %q", got)
	}
	if !strings.Contains(got, "host=atriadigitalcampus.com") {
		t.Fatalf("expected normalized prompt to extract host for host-only tools, got %q", got)
	}
	if !strings.Contains(got, "path=/EDUApp/") {
		t.Fatalf("expected normalized prompt to preserve path separately, got %q", got)
	}
	if !strings.Contains(strings.ToLower(got), "use the host for host-only tools") {
		t.Fatalf("expected normalized prompt to direct scanners toward host-only targets, got %q", got)
	}
}
