package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const activityPath = "/home/agent/.local/share/orbit/browser-activity.json"

// handoffPath is where the orbit_handoff tool records the agent asking the user to take over.
const handoffPath = "/home/agent/.local/share/orbit/handoff.json"

type browserActivity struct {
	App     string          `json:"app"`
	Action  string          `json:"action"`
	URL     string          `json:"url"`
	At      time.Time       `json:"at"`
	Handoff *handoffRequest `json:"handoff,omitempty"`
}

type handoffRequest struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

func recordBrowserActivity(action, location string) {
	b, _ := json.Marshal(browserActivity{App: "browser", Action: action, URL: location, At: time.Now().UTC()})
	_ = os.MkdirAll(filepath.Dir(activityPath), 0700)
	f, err := os.CreateTemp(filepath.Dir(activityPath), ".activity-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return
	}
	if f.Close() == nil {
		_ = os.Rename(f.Name(), activityPath)
	}
}

// browserCommand starts the agent's persistent Chromium filling the 1440x900 display.
//
// Chromium's sandbox needs user namespaces or setuid, which the computer cannot have: it runs as uid 1000 with every
// capability dropped, no privilege escalation and the RuntimeDefault seccomp profile, which refuses unprivileged
// CLONE_NEWUSER. So it runs with --no-sandbox, and --test-type hides the "unsupported command-line flag" infobar
// that would otherwise sit on every page the user and agent share. The container is the isolation boundary.
func browserCommand() []string {
	return []string{"chromium", "--no-sandbox", "--test-type", "--disable-dev-shm-usage", "--start-maximized", "--window-position=0,0", "--window-size=1440,900", "--no-first-run", "--no-default-browser-check", "--password-store=basic", "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=9222", "--user-data-dir=/home/agent/.config/orbit-browser", "file:///opt/orbit/browser-home.html"}
}

// fitBrowserWindows makes every visible Chromium window cover the display. Openbox maximizes new windows, but a
// window restored from the profile's saved bounds, or one opened before the window manager was up, can stay small.
func fitBrowserWindows() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ids, _ := exec.CommandContext(ctx, "xdotool", "search", "--onlyvisible", "--class", "chromium").Output()
	for _, id := range strings.Fields(string(ids)) {
		_ = exec.CommandContext(ctx, "xdotool", "windowmove", id, "0", "0", "windowsize", id, "1440", "900").Run()
	}
}

type browserCDP struct {
	conn *websocket.Conn
	id   int
}

func (b *browserCDP) call(method string, params any, result any) error {
	b.id++
	_ = b.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := b.conn.WriteJSON(map[string]any{"id": b.id, "method": method, "params": params}); err != nil {
		return err
	}
	_ = b.conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	for {
		var msg struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := b.conn.ReadJSON(&msg); err != nil {
			return err
		}
		if msg.ID != b.id {
			continue
		}
		if msg.Error != nil {
			return errors.New(msg.Error.Message)
		}
		if result != nil {
			return json.Unmarshal(msg.Result, result)
		}
		return nil
	}
}
func (b *browserCDP) evaluate(expression string, value any) error {
	var res struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	if err := b.call("Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true}, &res); err != nil {
		return err
	}
	if len(res.Exception) > 0 {
		return errors.New("page script failed")
	}
	if value != nil {
		return json.Unmarshal(res.Result.Value, value)
	}
	return nil
}
func connectBrowser() (*browserCDP, error) {
	client := &http.Client{Timeout: time.Second}
	started := false
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://127.0.0.1:9222/json/list")
		if err == nil {
			var pages []struct {
				Type string `json:"type"`
				WS   string `json:"webSocketDebuggerUrl"`
			}
			err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&pages)
			resp.Body.Close()
			if err == nil {
				for _, p := range pages {
					if p.Type == "page" && p.WS != "" {
						conn, _, err := websocket.DefaultDialer.Dial(p.WS, nil)
						if err != nil {
							return nil, err
						}
						conn.SetReadLimit(2 << 20)
						b := &browserCDP{conn: conn}
						if err = b.call("Page.bringToFront", map[string]any{}, nil); err != nil {
							conn.Close()
							return nil, err
						}
						ctx, cancel := context.WithTimeout(context.Background(), time.Second)
						ids, _ := exec.CommandContext(ctx, "xdotool", "search", "--onlyvisible", "--class", "chromium").Output()
						if fields := strings.Fields(string(ids)); len(fields) > 0 {
							_ = exec.CommandContext(ctx, "xdotool", "windowactivate", fields[len(fields)-1]).Run()
						}
						cancel()
						fitBrowserWindows()
						return b, nil
					}
				}
			}
		}
		if !started {
			args := browserCommand()
			cmd := exec.Command(args[0], args[1:]...)
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			go func() { _ = cmd.Wait() }()
			started = true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil, errors.New("browser did not become ready")
}
func webURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", errors.New("provide an http or https URL")
	}
	return u.String(), nil
}

const browserSnapshot = `JSON.stringify({url:location.href,title:document.title,text:(document.body?.innerText||'').slice(0,14000),links:Array.from(document.querySelectorAll('a[href],button,[role=button],input[type=submit]')).filter(a=>(a.innerText||a.value||a.getAttribute('aria-label')||'').trim()&&a.getClientRects().length).slice(0,60).map((a,index)=>({index,text:(a.innerText||a.value||a.getAttribute('aria-label')||'').trim().slice(0,180),url:a.href||'',kind:a.tagName.toLowerCase()}))})`

func runBrowser(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: orbit-browser search QUERY | open URL | read | click LINK_INDEX | scroll down/up | back")
	}
	action := args[0]
	target := strings.Join(args[1:], " ")
	location := ""
	label := "Reading page"
	switch action {
	case "search":
		if target == "" {
			return errors.New("search query required")
		}
		location = "https://www.google.com/search?q=" + url.QueryEscape(target)
		label = "Searching the web"
	case "open":
		var err error
		location, err = webURL(target)
		if err != nil {
			return err
		}
		label = "Opening website"
	case "read":
	case "click":
		n, err := strconv.Atoi(target)
		if err != nil || n < 0 || n >= 60 {
			return errors.New("use a link index from the most recent page snapshot")
		}
		label = "Following link"
	case "scroll":
		if target != "up" && target != "down" {
			return errors.New("scroll direction must be up or down")
		}
		label = "Scrolling page"
	case "back":
		label = "Going back"
	default:
		return errors.New("unknown browser command")
	}
	b, err := connectBrowser()
	if err != nil {
		return err
	}
	defer b.conn.Close()
	recordBrowserActivity(label, location)
	if location != "" {
		var nav struct {
			Error string `json:"errorText"`
		}
		if err = b.call("Page.navigate", map[string]any{"url": location}, &nav); err != nil {
			return err
		}
		if nav.Error != "" {
			return errors.New(nav.Error)
		}
	} else if action == "click" {
		script := fmt.Sprintf(`(()=>{const a=Array.from(document.querySelectorAll('a[href],button,[role=button],input[type=submit]')).filter(a=>(a.innerText||a.value||a.getAttribute('aria-label')||'').trim()&&a.getClientRects().length)[%s];if(!a)throw Error('Link not found');a.removeAttribute('target');a.click();return true})()`, target)
		if err = b.evaluate(script, nil); err != nil {
			return err
		}
	} else if action == "scroll" {
		amount := 650
		if target == "up" {
			amount = -650
		}
		if err = b.evaluate(fmt.Sprintf("window.scrollBy(0,%d)", amount), nil); err != nil {
			return err
		}
	} else if action == "back" {
		if err = b.evaluate("history.back()", nil); err != nil {
			return err
		}
	}
	// Let the visible document settle, then inspect its actual DOM. Errors and
	// interstitials are returned as page content, never reported as a successful search.
	if action != "read" {
		time.Sleep(700 * time.Millisecond)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			var ready string
			err = b.evaluate("document.readyState", &ready)
			if err == nil && ready == "complete" {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	var snapshot string
	if err = b.evaluate(browserSnapshot, &snapshot); err != nil {
		return err
	}
	var page struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(snapshot), &page)
	recordBrowserActivity("Reading page", page.URL)
	fmt.Println(snapshot)
	return nil
}
