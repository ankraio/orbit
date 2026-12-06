// Desktop worker: real X11 pixels and input, plus a PTY. No VNC protocol: the live screen is H.264 over a WebSocket
// (live.go) with MJPEG as the fallback, and input arrives over a WebSocket or one HTTP request per event.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"io"
	"log"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var secret string
var inputMu sync.Mutex

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func main() {
	if len(os.Args) > 1 && os.Args[1] == "browser" {
		if err := runBrowser(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	secret = os.Getenv("ORBIT_RUNTIME_TOKEN")
	if len(secret) < 32 {
		log.Fatal("runtime token required")
	}
	probe := agentProbe{hermesURL: "http://127.0.0.1:8642", runtimeToken: secret, modelBaseURL: os.Getenv("OPENAI_BASE_URL"), modelKey: os.Getenv("OPENAI_API_KEY"), client: &http.Client{}}
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, c := context.WithTimeout(r.Context(), time.Second)
		defer c()
		if exec.CommandContext(ctx, "xdotool", "getdisplaygeometry").Run() != nil {
			reply(w, 503, map[string]string{"status": "starting"})
			return
		}
		agent, detail := probe.check(r.Context())
		reply(w, 200, map[string]any{"status": "ok", "width": 1440, "height": 900, "modelConfigured": os.Getenv("OPENAI_API_KEY") != "", "agent": agent, "agentDetail": detail})
	})
	m.HandleFunc("GET /activity", func(w http.ResponseWriter, r *http.Request) {
		var activity browserActivity
		if b, err := os.ReadFile(activityPath); err == nil && len(b) < 16384 {
			_ = json.Unmarshal(b, &activity)
		}
		activity.Handoff = nil
		if b, err := os.ReadFile(handoffPath); err == nil && len(b) < 4096 {
			var request handoffRequest
			if json.Unmarshal(b, &request) == nil && request.Reason != "" {
				activity.Handoff = &request
			}
		}
		reply(w, 200, activity)
	})
	m.HandleFunc("GET /screen", screen)
	m.HandleFunc("POST /input", input)
	m.HandleFunc("GET /stream", stream)
	m.HandleFunc("GET /steps", steps)
	m.HandleFunc("GET /step-shot", stepShot)
	m.HandleFunc("GET /control", control)
	m.HandleFunc("GET /terminal", terminal)
	m.HandleFunc("GET /files", files)
	m.HandleFunc("GET /file", downloadFile)
	ideURL, _ := url.Parse("http://127.0.0.1:8082")
	ide := httputil.NewSingleHostReverseProxy(ideURL)
	ideDirector := ide.Director
	ide.Director = func(r *http.Request) {
		ideDirector(r)
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/ide")
		r.URL.RawPath = ""
		r.Header.Del("Authorization")
		r.Header.Del("Cookie")
	}
	m.Handle("/ide/", ide)
	u, _ := url.Parse("http://127.0.0.1:8642")
	proxy := httputil.NewSingleHostReverseProxy(u)
	old := proxy.Director
	proxy.Director = func(r *http.Request) {
		old(r)
		r.URL.Path = "/v1/chat/completions"
		r.Header.Set("Authorization", "Bearer "+secret)
	}
	m.Handle("POST /chat", proxy)
	srv := &http.Server{Addr: ":8081", ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
			reply(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		m.ServeHTTP(w, r)
	})}
	log.Fatal(srv.ListenAndServe())
}
func screen(w http.ResponseWriter, r *http.Request) {
	cmd := exec.CommandContext(r.Context(), "ffmpeg", "-nostdin", "-loglevel", "error", "-f", "x11grab", "-draw_mouse", "1", "-framerate", "10", "-video_size", "1440x900", "-i", ":99", "-c:v", "mjpeg", "-q:v", "5", "-threads", "1", "-f", "mpjpeg", "-boundary_tag", "frame", "pipe:1")
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		http.Error(w, "capture unavailable", 503)
		return
	}
	if cmd.Start() != nil {
		http.Error(w, "capture unavailable", 503)
		return
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
	w.Header().Set("Cache-Control", "no-store")
	buf := make([]byte, 32768)
	for {
		n, e := pipe.Read(buf)
		if n > 0 {
			if _, e := w.Write(buf[:n]); e != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
		if e != nil {
			return
		}
	}
}
func input(w http.ResponseWriter, r *http.Request) {
	var event inputEvent
	if json.NewDecoder(r.Body).Decode(&event) != nil {
		http.Error(w, "invalid input", 400)
		return
	}
	inputMu.Lock()
	defer inputMu.Unlock()
	ctx, c := context.WithTimeout(r.Context(), 5*time.Second)
	defer c()
	if event.Type == "launch" {
		launchApp(ctx, w, event.App)
		return
	}
	if applyError := applyInput(ctx, event); applyError != nil {
		status := 500
		if _, invalid := applyError.(invalidInputError); invalid {
			status = 400
		}
		http.Error(w, applyError.Error(), status)
		return
	}
	reply(w, 200, map[string]bool{"ok": true})
}
func launchApp(ctx context.Context, w http.ResponseWriter, app string) {
	apps := map[string][]string{"browser": browserCommand(), "files": {"thunar", "/home/agent/workspace"}, "notes": {"mousepad", "/home/agent/workspace/notes.txt"}, "terminal": {"xterm", "-fa", "DejaVu Sans Mono", "-fs", "12", "-bg", "#151519", "-fg", "#eeeef3"}}
	command, ok := apps[app]
	if !ok {
		http.Error(w, "unknown app", 400)
		return
	}
	// Resume an open app instead of opening another browser tab or window.
	classes := map[string]string{"browser": "chromium", "files": "Thunar", "notes": "Mousepad", "terminal": "XTerm"}
	windows, _ := exec.CommandContext(ctx, "xdotool", "search", "--onlyvisible", "--class", classes[app]).Output()
	if ids := strings.Fields(string(windows)); len(ids) > 0 {
		if exec.CommandContext(ctx, "xdotool", "windowactivate", "--sync", ids[len(ids)-1]).Run() == nil {
			if app == "browser" {
				fitBrowserWindows()
			}
			reply(w, 200, map[string]bool{"ok": true})
			return
		}
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Env = os.Environ()
	if e := cmd.Start(); e != nil {
		http.Error(w, "app failed to launch", 500)
		return
	}
	go func() { _ = cmd.Wait() }()
	if app == "browser" {
		go func() {
			// The first window maps a moment after the process starts.
			for attempt := 0; attempt < 20; attempt++ {
				time.Sleep(250 * time.Millisecond)
				fitBrowserWindows()
			}
		}()
	}
	reply(w, 200, map[string]bool{"ok": true})
}
func terminal(w http.ResponseWriter, r *http.Request) {
	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	conn, e := up.Upgrade(w, r, nil)
	if e != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(65536)
	cmd := exec.Command("bash", "--login")
	cmd.Dir = "/home/agent/workspace"
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	f, e := pty.StartWithSize(cmd, &pty.Winsize{Rows: 28, Cols: 100})
	if e != nil {
		return
	}
	defer func() {
		f.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()
	go func() {
		defer conn.Close()
		buf := make([]byte, 4096)
		for {
			n, e := f.Read(buf)
			if e != nil {
				return
			}
			if conn.WriteMessage(websocket.BinaryMessage, buf[:n]) != nil {
				return
			}
		}
	}()
	for {
		_, b, e := conn.ReadMessage()
		if e != nil {
			return
		}
		var v struct {
			Type string `json:"type"`
			Data string `json:"data"`
			Cols uint16 `json:"cols"`
			Rows uint16 `json:"rows"`
		}
		if json.Unmarshal(b, &v) != nil {
			return
		}
		switch v.Type {
		case "input":
			_, _ = io.WriteString(f, v.Data)
		case "resize":
			if v.Cols > 0 && v.Cols < 500 && v.Rows > 0 && v.Rows < 200 {
				_ = pty.Setsize(f, &pty.Winsize{Cols: v.Cols, Rows: v.Rows})
			}
		}
	}
}
func files(w http.ResponseWriter, r *http.Request) {
	// os.Root confines access across symlinks and concurrent renames.
	root, e := os.OpenRoot("/home/agent/workspace")
	if e != nil {
		reply(w, 500, map[string]string{"error": "Workspace unavailable"})
		return
	}
	defer root.Close()
	path := r.URL.Query().Get("path")
	if path == "" {
		path = "."
	}
	if !filepath.IsLocal(path) {
		reply(w, 400, map[string]string{"error": "Invalid folder path"})
		return
	}
	dir, e := root.Open(path)
	if e != nil {
		reply(w, 404, map[string]string{"error": "Folder not found"})
		return
	}
	defer dir.Close()
	entries, e := dir.ReadDir(500)
	if e != nil && e != io.EOF {
		reply(w, 500, map[string]string{"error": "Workspace unavailable"})
		return
	}
	out := []map[string]any{}
	for _, en := range entries {
		if len(out) >= 500 {
			break
		}
		i, e := en.Info()
		if e != nil {
			continue
		}
		out = append(out, map[string]any{"name": en.Name(), "directory": en.IsDir(), "size": i.Size(), "modified": i.ModTime()})
	}
	reply(w, 200, out)
}

func downloadFile(w http.ResponseWriter, r *http.Request) {
	serveWorkspaceFile(w, r, "/home/agent/workspace")
}
func serveWorkspaceFile(w http.ResponseWriter, r *http.Request, workspace string) {
	path := r.URL.Query().Get("path")
	if !filepath.IsLocal(path) {
		http.Error(w, "Invalid file path", 400)
		return
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		http.Error(w, "Workspace unavailable", 503)
		return
	}
	defer root.Close()
	file, err := root.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(path)}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, stat.Name(), stat.ModTime(), file)
}
