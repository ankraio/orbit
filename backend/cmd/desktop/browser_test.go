package main

import "testing"

func TestBrowserRejectsNonWebNavigation(t *testing.T) {
	for _, raw := range []string{"file:///etc/passwd", "javascript:alert(1)", "https://user:pass@example.com", "example.com", "https:///missing"} {
		if _, err := webURL(raw); err == nil {
			t.Errorf("allowed %q", raw)
		}
	}
	if got, err := webURL("https://example.com/?q=a%20b"); err != nil || got != "https://example.com/?q=a%20b" {
		t.Fatal(got, err)
	}
}
