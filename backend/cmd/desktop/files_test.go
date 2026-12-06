package main

import (
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadConfinesFilesAndForcesAttachment(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0600)
	os.WriteFile(filepath.Join(root, "deck.html"), []byte("<script>alert(1)</script>"), 0600)
	os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "escape"))
	for _, path := range []string{"../secret", "/etc/passwd", "escape", "."} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/file?path="+url.QueryEscape(path), nil)
		serveWorkspaceFile(w, r, root)
		if w.Code == 200 {
			t.Fatalf("allowed %s", path)
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/file?path=deck.html", nil)
	serveWorkspaceFile(w, r, root)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("Content-Disposition") != "attachment; filename=deck.html" {
		t.Fatal(w.Code, w.Header())
	}
	if w.Body.String() != "<script>alert(1)</script>" {
		t.Fatal("download corrupted")
	}
}
