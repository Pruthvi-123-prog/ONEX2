package tools

import "testing"

func TestDetectWordPress(t *testing.T) {
	result := DetectWordPress(`<meta name="generator" content="WordPress 6.5"><link href="/wp-content/themes/twentytwenty/style.css"><script src="/wp-content/plugins/contact-form-7/script.js"></script>`)
	if !result.IsWordPress {
		t.Fatal("expected wordpress detection")
	}
	if len(result.Themes) == 0 || len(result.Plugins) == 0 {
		t.Fatalf("expected theme and plugin detection, got %+v", result)
	}
}
