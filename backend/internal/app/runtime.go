package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/gorilla/websocket"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	a, _, ok := s.access(w, r, true)
	if !ok {
		return
	}
	var v struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if !body(w, r, &v) {
		return
	}
	u, e := url.Parse(v.URL)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || strings.HasSuffix(u.Hostname(), ".svc.cluster.local")))) || len(v.Token) < 32 {
		fail(w, 400, "Use an HTTPS runtime URL (or local development address) and its runtime token")
		return
	}
	a.RuntimeURL = strings.TrimRight(v.URL, "/")
	a.RuntimeToken = v.Token
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res, e := s.runtimeRequest(ctx, a, "GET", "/healthz", nil)
	if e != nil {
		fail(w, 502, "Cannot reach this runtime")
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		fail(w, 502, "Runtime authentication or health check failed")
		return
	}
	a.Status = "ready"
	a.Error = ""
	if e = s.store.Put("agents", a.ID, a); e != nil {
		fail(w, 500, "Could not save connection")
		return
	}
	write(w, 200, a.Public())
}
func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.manager(w, r); !ok {
		return
	}
	a, _, ok := s.access(w, r, true)
	if !ok {
		return
	}
	if s.cfg.RuntimeMode != "docker" && s.cfg.RuntimeMode != "kubernetes" {
		fail(w, 409, "Connect an Ankra runtime to open this computer")
		return
	}
	s.mu.Lock()
	l := s.leases[a.ID]
	if l.Busy {
		s.mu.Unlock()
		fail(w, 409, "Agent is busy")
		return
	}
	if !s.claimMemberComputer(a, time.Now()) {
		s.mu.Unlock()
		fail(w, 409, computersBusyMessage)
		return
	}
	l.Busy = true
	s.leases[a.ID] = l
	s.mu.Unlock()
	// Docker computers that already answer are left alone. Cluster computers are always re-applied: server-side apply
	// is a no-op when nothing changed, and a new model setting or image rolls the computer forward.
	if a.RuntimeURL != "" && s.cfg.RuntimeMode != "kubernetes" {
		healthContext, cancelHealth := context.WithTimeout(r.Context(), 10*time.Second)
		isReady := s.computerHealth(healthContext, a).ready()
		cancelHealth()
		if isReady {
			s.releaseStart(a.ID)
			a.Status = "ready"
			a.Error = ""
			if e := s.store.Put("agents", a.ID, a); e != nil {
				fail(w, 500, "Could not save runtime")
				return
			}
			write(w, 200, a.Public())
			return
		}
	}
	a.Status = "starting"
	a.Error = ""
	if a.RuntimeToken == "" {
		a.RuntimeToken = token()
	}
	if e := s.store.Put("agents", a.ID, a); e != nil {
		s.releaseStart(a.ID)
		fail(w, 500, "Could not save agent")
		return
	}
	go s.bringUpComputer(a)
	write(w, 202, a.Public())
}

// bringUpComputer creates or reconnects the agent's computer outside the request that asked for it: pulling a new
// image and waiting for Hermes takes longer than the proxies in front of Orbit keep a request open, and a cancelled
// request must not leave the agent stuck in "starting". The browser follows the agent's status.
func (s *Server) bringUpComputer(a Agent) {
	defer s.releaseStart(a.ID)
	startTimeout := 2 * time.Minute
	if s.cfg.RuntimeMode == "kubernetes" {
		startTimeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	var startError error
	if s.cfg.RuntimeMode == "kubernetes" {
		startError = s.startKubernetesComputer(ctx, &a)
	} else {
		startError = s.startDockerComputer(ctx, &a)
	}
	if startError != nil {
		s.markComputerFailed(a, startError.Error())
		s.releaseFailedMemberComputer(a)
		return
	}
	if e := s.store.Put("agents", a.ID, a); e != nil {
		logError(e)
	}
	// Ready means the agent can answer, not only that the worker is up: a chat sent while Hermes is still starting,
	// or before the model accepts the computer's key, comes back as an error instead of a reply.
	health, waitError := s.waitForAgent(ctx, a)
	if waitError != nil {
		if health.Detail != "" && health.Agent != agentStateStarting {
			s.markComputerFailed(a, health.Detail)
		} else {
			s.markComputerFailed(a, "The computer did not become ready in time. Open it again to retry.")
		}
		s.releaseFailedMemberComputer(a)
		return
	}
	a.Status = "ready"
	a.Error = ""
	logError(s.store.Put("agents", a.ID, a))
}

func (s *Server) markComputerFailed(a Agent, message string) {
	a.Status, a.Error = "error", message
	logError(s.store.Put("agents", a.ID, a))
}

func (s *Server) releaseStart(agentID string) {
	s.mu.Lock()
	l := s.leases[agentID]
	l.Busy = false
	s.leases[agentID] = l
	s.mu.Unlock()
}
func (s *Server) lease(w http.ResponseWriter, r *http.Request) {
	a, id, ok := s.access(w, r, r.Method != "GET")
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.leases[a.ID]
	now := time.Now()
	if r.Method == "POST" {
		if l.Busy || (l.Owner != "" && l.Owner != id.Key && now.Before(l.Until)) {
			fail(w, 409, "Another person or the agent is using this computer")
			return
		}
		l.Owner = id.Key
		l.Until = now.Add(45 * time.Second)
		if _, running := s.memberComputers[a.ID]; running {
			s.memberComputers[a.ID] = now
		}
	}
	if r.Method == "DELETE" && l.Owner == id.Key {
		l.Owner = ""
		l.Until = time.Time{}
	}
	s.leases[a.ID] = l
	l.Mine = l.Owner == id.Key && now.Before(l.Until)
	l.Run = l.Busy
	write(w, 200, l)
}
func (s *Server) controls(agent string, id identity) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.leases[agent]
	return id.operates() && l.Owner == id.Key && time.Now().Before(l.Until) && !l.Busy
}
func (s *Server) screen(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.identify(r).Role == "" {
					cancel()
					return
				}
				s.touchComputer(a.ID)
			}
		}
	}()
	res, e := s.runtimeRequest(ctx, a, "GET", "/screen", nil)
	if e != nil {
		fail(w, 502, e.Error())
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		fail(w, 502, "Desktop stream is unavailable")
		return
	}
	w.Header().Set("Content-Type", screenContentType)
	w.WriteHeader(200)
	buf := make([]byte, 32768)
	for {
		n, e := res.Body.Read(buf)
		if n > 0 {
			if _, we := w.Write(buf[:n]); we != nil {
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		if e != nil {
			return
		}
	}
}
func (s *Server) input(w http.ResponseWriter, r *http.Request) {
	a, id, ok := s.access(w, r, true)
	if !ok {
		return
	}
	if !s.controls(a.ID, id) {
		fail(w, 409, "Take control before interacting")
		return
	}
	s.touchComputer(a.ID)
	ctx, c := context.WithTimeout(r.Context(), 5*time.Second)
	defer c()
	res, e := s.runtimeRequest(ctx, a, "POST", "/input", r.Body)
	if e != nil {
		fail(w, 502, e.Error())
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 65536))
}
func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	ctx, c := context.WithTimeout(r.Context(), 10*time.Second)
	defer c()
	res, e := s.runtimeRequest(ctx, a, "GET", "/files?path="+url.QueryEscape(r.URL.Query().Get("path")), nil)
	if e != nil {
		fail(w, 502, e.Error())
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 1<<20))
}
func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, true)
	if !ok {
		return
	}
	var v struct {
		Message string `json:"message"`
	}
	if !body(w, r, &v) {
		return
	}
	if len(strings.TrimSpace(v.Message)) == 0 || len(v.Message) > 16000 {
		fail(w, 400, "Write a message under 16,000 characters")
		return
	}
	s.mu.Lock()
	l := s.leases[a.ID]
	if l.Busy || (l.Owner != "" && time.Now().Before(l.Until)) {
		s.mu.Unlock()
		fail(w, 409, "Hand back control before sending a task")
		return
	}
	l.Busy = true
	l.ChatError = ""
	l.Handoff = nil
	l.Started = time.Now().UTC()
	s.leases[a.ID] = l
	s.mu.Unlock()
	s.touchComputer(a.ID)
	history := []Message{}
	_ = s.store.Get("messages", a.ID, &history)
	question := Message{Role: "user", Content: v.Message, At: time.Now()}
	if e := s.store.Append(a.ID, question); e != nil {
		s.finishChat(a.ID, "Could not save message")
		fail(w, 500, "Could not save message")
		return
	}
	go s.runChat(a, history, question)
	write(w, 202, map[string]any{"status": "working", "message": question})
}

// runChat asks the agent's computer outside the request that started the task: a slow model can take longer than
// any proxy in front of Orbit keeps a request open, and the reply must still land. The browser follows progress
// through the lease (run while working, chatError when it failed) and the stored messages.
func (s *Server) runChat(a Agent, history []Message, question Message) {
	payload := []map[string]string{{"role": "system", "content": s.systemPrompt(a)}}
	for _, m := range history {
		payload = append(payload, map[string]string{"role": m.Role, "content": m.Content})
	}
	payload = append(payload, map[string]string{"role": "user", "content": question.Content})
	// Streaming lets Stop interrupt the agent: Hermes stops a streamed run when its client goes away.
	b, _ := json.Marshal(map[string]any{"model": "hermes", "messages": payload, "stream": true})
	run, stopRun := context.WithCancelCause(context.Background())
	ctx, cancel := context.WithTimeout(run, 10*time.Minute)
	defer cancel()
	s.mu.Lock()
	s.runs[a.ID] = stopRun
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.runs, a.ID)
		s.mu.Unlock()
		stopRun(nil)
	}()
	var content string
	for attempt := 0; ; attempt++ {
		// A computer that just (re)started may still be bringing Hermes up; wait instead of failing the task.
		readyCtx, readyCancel := context.WithTimeout(ctx, s.agentReadyTimeout)
		health, waitError := s.waitForAgent(readyCtx, a)
		readyCancel()
		if waitError != nil {
			if health.Detail == "" {
				health.Detail = "The computer's agent is not ready yet. Try again in a moment."
			}
			s.finishChat(a.ID, health.Detail)
			return
		}
		reply, failure, retryable := s.askHermes(ctx, a, b)
		if errors.Is(context.Cause(ctx), errStoppedByUser) {
			s.finishStopped(a)
			return
		}
		if failure == "" {
			content = reply
			break
		}
		if !retryable || attempt >= 1 {
			s.finishChat(a.ID, failure)
			return
		}
	}
	if e := s.store.Append(a.ID, Message{Role: "assistant", Content: content, At: time.Now(), Steps: s.taskSteps(a)}); e != nil {
		s.finishChat(a.ID, "Could not save reply")
		return
	}
	s.recordHandoff(a)
	s.finishChat(a.ID, "")
}

var errStoppedByUser = errors.New("stopped by the user")

// stop ends the agent's running task; the reply records that the user stopped it and what it had done.
func (s *Server) stop(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, true)
	if !ok {
		return
	}
	s.mu.Lock()
	stopRun, running := s.runs[a.ID]
	s.mu.Unlock()
	if !running {
		fail(w, 409, "Nothing is running")
		return
	}
	stopRun(errStoppedByUser)
	write(w, 202, map[string]string{"status": "stopping"})
}

func (s *Server) finishStopped(a Agent) {
	if e := s.store.Append(a.ID, Message{Role: "assistant", Content: "Stopped at your request.", At: time.Now(), Steps: s.taskSteps(a)}); e != nil {
		s.finishChat(a.ID, "Could not save reply")
		return
	}
	s.finishChat(a.ID, "")
}

// taskSteps returns the steps the agent's computer recorded since the current task started.
func (s *Server) taskSteps(a Agent) []Step {
	s.mu.Lock()
	started := s.leases[a.ID].Started
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, e := s.runtimeRequest(ctx, a, "GET", "/steps?since="+url.QueryEscape(started.Format(time.RFC3339Nano)), nil)
	if e != nil {
		return nil
	}
	defer res.Body.Close()
	var steps []Step
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&steps) != nil {
		return nil
	}
	return steps
}

// steps relays the computer's step log since a time, for following a task while it runs.
func (s *Server) steps(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	since, e := time.Parse(time.RFC3339Nano, r.URL.Query().Get("since"))
	if e != nil {
		fail(w, 400, "Give the time to list steps from")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, e := s.runtimeRequest(ctx, a, "GET", "/steps?since="+url.QueryEscape(since.Format(time.RFC3339Nano)), nil)
	if e != nil {
		write(w, 200, []Step{})
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 1<<20))
}

var stepID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// stepShot relays the screenshot a browser step left on the computer.
func (s *Server) stepShot(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	id := r.PathValue("step")
	if !stepID.MatchString(id) {
		fail(w, 404, "Screenshot not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res, e := s.runtimeRequest(ctx, a, "GET", "/step-shot?id="+id, nil)
	if e != nil {
		fail(w, 404, "Screenshot not found")
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		fail(w, 404, "Screenshot not found")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = io.Copy(w, io.LimitReader(res.Body, 4<<20))
}

// newConversation archives the agent's conversation so the next task starts without its history.
func (s *Server) newConversation(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, true)
	if !ok {
		return
	}
	s.mu.Lock()
	busy := s.leases[a.ID].Busy
	s.mu.Unlock()
	if busy {
		fail(w, 409, "Wait for the current task to finish")
		return
	}
	if e := s.store.ArchiveMessages(a.ID, time.Now()); e != nil {
		fail(w, 500, "Could not start a new conversation")
		return
	}
	s.mu.Lock()
	l := s.leases[a.ID]
	l.Handoff = nil
	s.leases[a.ID] = l
	s.mu.Unlock()
	write(w, 200, []Message{})
}

// recordHandoff keeps the hand-off the agent asked for during the task that just finished, so the browser can show
// it until the user takes over and sends the next task.
func (s *Server) recordHandoff(a Agent) {
	s.mu.Lock()
	started := s.leases[a.ID].Started
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, e := s.runtimeRequest(ctx, a, "GET", "/activity", nil)
	if e != nil {
		return
	}
	defer res.Body.Close()
	var activity struct {
		Handoff *Handoff `json:"handoff"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&activity) != nil || activity.Handoff == nil {
		return
	}
	reason := strings.TrimSpace(activity.Handoff.Reason)
	if reason == "" || activity.Handoff.At.Before(started) {
		return
	}
	if len([]rune(reason)) > 240 {
		reason = string([]rune(reason)[:240])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.leases[a.ID]
	l.Handoff = &Handoff{Reason: reason, At: activity.Handoff.At}
	s.leases[a.ID] = l
}

// startupFailureReply matches the reply Hermes gives when the model call itself failed with an authentication or
// availability error: Hermes answers 200 and puts the provider error in the assistant message.
var startupFailureReply = regexp.MustCompile(`^HTTP (401|403|404|502|503|504)\b`)

// askHermes sends one chat to the computer. A failure that a restart of the computer or its model can cause is
// retryable once; any other failure is final.
func (s *Server) askHermes(ctx context.Context, a Agent, request []byte) (reply, failure string, retryable bool) {
	res, e := s.runtimeRequest(ctx, a, "POST", "/chat", bytes.NewReader(request))
	if e != nil {
		return "", e.Error(), ctx.Err() == nil
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", "Hermes could not complete the task. Check its model connection and runtime logs.", res.StatusCode == 502 || res.StatusCode == 503
	}
	var content string
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		streamed, agentError, readError := streamedReply(res.Body)
		if readError != nil {
			return "", "The agent's reply was cut off before it finished", ctx.Err() == nil
		}
		if agentError != "" && strings.TrimSpace(streamed) == "" {
			if startupFailureReply.MatchString(agentError) {
				return "", "The model could not answer: " + agentError, true
			}
			return "", "The agent could not finish: " + agentError, false
		}
		// Streamed text keeps the blank lines the model put after its last tool call.
		content = strings.TrimSpace(streamed)
	} else {
		var answer struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&answer) != nil || len(answer.Choices) == 0 {
			return "", "Hermes returned an unreadable reply", false
		}
		content = answer.Choices[0].Message.Content
	}
	if trimmed := strings.TrimSpace(content); startupFailureReply.MatchString(trimmed) {
		return "", "The model could not answer: " + trimmed, true
	}
	return content, "", false
}

// streamedReply reads Hermes' chat completion stream. The reply is the text after the last tool event: that is the
// agent's final answer, and text before a tool call is narration the non-streamed reply leaves out as well.
func streamedReply(body io.Reader) (reply, agentError string, readError error) {
	scanner := bufio.NewScanner(io.LimitReader(body, 16<<20))
	scanner.Buffer(make([]byte, 64*1024), 4<<20)
	event := ""
	var text strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			event = ""
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if event == "hermes.tool.progress" {
				text.Reset()
				continue
			}
			if data == "[DONE]" {
				return text.String(), agentError, nil
			}
			var chunk struct {
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
				} `json:"choices"`
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal([]byte(data), &chunk) != nil {
				continue
			}
			if chunk.Error != nil {
				agentError = chunk.Error.Message
			}
			for _, choice := range chunk.Choices {
				text.WriteString(choice.Delta.Content)
			}
		}
	}
	if scanError := scanner.Err(); scanError != nil {
		return "", "", scanError
	}
	return "", "", io.ErrUnexpectedEOF
}

// finishChat frees the agent and records why the task failed, if it did.
func (s *Server) finishChat(agentID, failure string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.leases[agentID]
	l.Busy = false
	l.ChatError = failure
	s.leases[agentID] = l
	if _, running := s.memberComputers[agentID]; running {
		s.memberComputers[agentID] = time.Now()
	}
}

var upgrader = websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096}

func (s *Server) terminal(w http.ResponseWriter, r *http.Request) {
	a, id, ok := s.access(w, r, true)
	if !ok {
		return
	}
	if r.Header.Get("Origin") != s.cfg.Origin || !s.controls(a.ID, id) {
		fail(w, 403, "Take control to use the terminal")
		return
	}
	s.relaySocket(w, r, a, socketRelay{path: "/terminal", unavailable: "Terminal is unavailable", browserLimit: 65536, computerLimit: 65536, forwardBrowser: true,
		allowed: func() bool { return s.controls(a.ID, s.identify(r)) }})
}

// liveStream relays the computer's H.264 screen to anyone allowed to view the agent; viewers send nothing upstream.
func (s *Server) liveStream(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	if r.Header.Get("Origin") != s.cfg.Origin {
		fail(w, 403, "Open the live screen from Orbit")
		return
	}
	s.relaySocket(w, r, a, socketRelay{path: "/stream", unavailable: "Desktop stream is unavailable", browserLimit: 1024, computerLimit: 16 << 20,
		allowed: func() bool { return s.identify(r).reaches(a) }})
}

// liveControl relays the controller's pointer and keyboard events to the computer over one socket, so input is not
// one request per event.
func (s *Server) liveControl(w http.ResponseWriter, r *http.Request) {
	a, id, ok := s.access(w, r, true)
	if !ok {
		return
	}
	if r.Header.Get("Origin") != s.cfg.Origin || !s.controls(a.ID, id) {
		fail(w, 409, "Take control before interacting")
		return
	}
	s.relaySocket(w, r, a, socketRelay{path: "/control", unavailable: "Desktop input is unavailable", browserLimit: 16384, computerLimit: 16384, forwardBrowser: true,
		allowed: func() bool { return s.controls(a.ID, s.identify(r)) }})
}

type socketRelay struct {
	path          string
	unavailable   string
	browserLimit  int64
	computerLimit int64
	// forwardBrowser sends the browser's messages to the computer; without it they are read and dropped.
	forwardBrowser bool
	// allowed is checked every second and before each forwarded browser message; the relay closes once it fails.
	allowed func() bool
}

// relaySocket joins the browser's WebSocket to the same kind of socket on the agent's computer.
func (s *Server) relaySocket(w http.ResponseWriter, r *http.Request, a Agent, relay socketRelay) {
	if a.RuntimeURL == "" {
		fail(w, 409, "Computer not connected")
		return
	}
	u, _ := url.Parse(a.RuntimeURL + relay.path)
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	head := http.Header{"Authorization": []string{"Bearer " + a.RuntimeToken}}
	remote, _, e := websocket.DefaultDialer.DialContext(r.Context(), u.String(), head)
	if e != nil {
		fail(w, 502, relay.unavailable)
		return
	}
	defer remote.Close()
	client, e := upgrader.Upgrade(w, r, nil)
	if e != nil {
		return
	}
	defer client.Close()
	client.SetReadLimit(relay.browserLimit)
	remote.SetReadLimit(relay.computerLimit)
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if !relay.allowed() {
					client.Close()
					remote.Close()
					return
				}
				s.touchComputer(a.ID)
			}
		}
	}()
	go func() {
		defer client.Close()
		for {
			typ, b, e := remote.ReadMessage()
			if e != nil {
				return
			}
			if e = client.WriteMessage(typ, b); e != nil {
				return
			}
		}
	}()
	for {
		typ, b, e := client.ReadMessage()
		if e != nil {
			return
		}
		if !relay.forwardBrowser {
			continue
		}
		if !relay.allowed() {
			return
		}
		if e = remote.WriteMessage(typ, b); e != nil {
			return
		}
	}
}
func (s *Server) shares(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.manager(w, r); !ok {
		return
	}
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	if r.Method == "GET" {
		out := []Share{}
		for _, v := range list[Share](s.store, "shares") {
			if v.AgentID == a.ID {
				v.Hash = ""
				out = append(out, v)
			}
		}
		write(w, 200, out)
		return
	}
	var v struct {
		Role  string `json:"role"`
		Hours int    `json:"hours"`
	}
	if !body(w, r, &v) {
		return
	}
	if (v.Role != "view" && v.Role != "control") || v.Hours < 1 || v.Hours > 168 {
		fail(w, 400, "Choose view or control, and an expiry of 1–168 hours")
		return
	}
	raw := token()
	share := Share{ID: token()[:16], AgentID: a.ID, Role: v.Role, Hash: hash(raw), Expires: time.Now().Add(time.Duration(v.Hours) * time.Hour)}
	if e := s.store.Put("shares", share.ID, share); e != nil {
		fail(w, 500, "Could not save share")
		return
	}
	write(w, 201, map[string]string{"url": s.cfg.Origin + "/#share=" + raw, "id": share.ID})
}
func (s *Server) shareSession(w http.ResponseWriter, r *http.Request) {
	var v struct {
		Token string `json:"token"`
	}
	if !body(w, r, &v) {
		return
	}
	h := hash(v.Token)
	for _, sh := range list[Share](s.store, "shares") {
		if sh.Hash == h && !sh.Revoked && time.Now().Before(sh.Expires) {
			s.cookie(w, "orbit_share", v.Token, int(time.Until(sh.Expires).Seconds()))
			write(w, 200, map[string]string{"agentId": sh.AgentID})
			return
		}
	}
	fail(w, 401, "This invitation has expired or was revoked")
}
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.manager(w, r); !ok {
		return
	}
	agent, _, ok := s.access(w, r, true)
	if !ok {
		return
	}
	var sh Share
	if s.store.Get("shares", r.PathValue("share"), &sh) != nil || sh.AgentID != agent.ID {
		fail(w, 404, "Invitation not found")
		return
	}
	sh.Revoked = true
	if e := s.store.Put("shares", sh.ID, sh); e != nil {
		fail(w, 500, "Could not revoke invitation")
		return
	}
	s.mu.Lock()
	if l := s.leases[sh.AgentID]; l.Owner == sh.Hash {
		l.Owner = ""
		l.Until = time.Time{}
		s.leases[sh.AgentID] = l
	}
	s.mu.Unlock()
	write(w, 200, map[string]bool{"ok": true})
}

// startDockerComputer runs the agent's computer as a local container (development) and records its loopback URL.
func (s *Server) startDockerComputer(ctx context.Context, a *Agent) error {
	name := "orbit-agent-" + a.ID
	args := []string{"run", "-d", "--name", name, "--label", "app=orbit", "--label", "orbit.agent=" + a.ID, "--memory", "2g", "--cpus", "2", "--pids-limit", "512", "--restart", "unless-stopped", "--tmpfs", "/tmp:rw,nosuid,nodev,size=256m,mode=1777", "--shm-size", "512m", "--security-opt", "no-new-privileges:true", "-p", "127.0.0.1::8081", "-v", name + ":/home/agent", "-e", "ORBIT_RUNTIME_TOKEN", "-e", "OPENAI_API_KEY", "-e", "OPENAI_BASE_URL", "-e", "LLM_MODEL", "-e", "LLM_CONTEXT_LENGTH", "-e", "ORBIT_LOCAL_MODEL", "-e", "ANKRA_BASE_URL", s.cfg.RuntimeImage}
	existing, inspectErr := exec.CommandContext(ctx, "docker", "inspect", "--format", `{{index .Config.Labels "orbit.agent"}}`, name).Output()
	if inspectErr == nil {
		if strings.TrimSpace(string(existing)) != a.ID {
			return errors.New("Container name is already in use")
		}
		args = []string{"start", name}
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), "ORBIT_RUNTIME_TOKEN="+a.RuntimeToken, "OPENAI_API_KEY="+s.cfg.ModelKey, "OPENAI_BASE_URL="+s.cfg.ModelBaseURL, "LLM_MODEL="+s.cfg.Model, "LLM_CONTEXT_LENGTH="+s.cfg.ModelContextLength,
		"ORBIT_LOCAL_MODEL="+strconv.FormatBool(s.cfg.LocalModel), "ANKRA_BASE_URL="+s.cfg.AnkraURL)
	if e := cmd.Run(); e != nil {
		logError(e)
		return errors.New("Could not start the runtime. Check the runtime image and Docker daemon.")
	}
	out, e := exec.CommandContext(ctx, "docker", "port", name, "8081/tcp").Output()
	if e != nil {
		return errors.New("Runtime started but its port is unavailable")
	}
	a.RuntimeURL = "http://" + strings.TrimSpace(string(out))
	return nil
}

// startKubernetesComputer applies the agent's computer in the runtime namespace and records its in-cluster URL.
func (s *Server) startKubernetesComputer(ctx context.Context, a *Agent) error {
	if s.kubernetes == nil {
		return errors.New("Orbit cannot reach the cluster API to create computers.")
	}
	var pullSecretConfig []byte
	if s.cfg.RuntimePullSecretFile != "" {
		config, readError := os.ReadFile(s.cfg.RuntimePullSecretFile)
		if readError != nil {
			logError(readError)
			return errors.New("The runtime image pull credential is unavailable")
		}
		pullSecretConfig = config
	}
	spec := computerSpec{
		namespace: s.cfg.RuntimeNamespace, image: s.cfg.RuntimeImage, storageClass: s.cfg.RuntimeStorageClass, storageSize: s.cfg.RuntimeStorageSize,
		modelKey: s.cfg.ModelKey, modelBaseURL: s.cfg.ModelBaseURL, model: s.cfg.Model, contextLength: s.cfg.ModelContextLength, pullSecretConfig: pullSecretConfig,
		ankraURL: s.cfg.AnkraURL,
	}
	if applyError := s.kubernetes.ensureComputer(ctx, *a, spec); applyError != nil {
		logError(applyError)
		return errors.New("Could not create the computer in the cluster.")
	}
	if rolloutError := s.kubernetes.waitForRollout(ctx, a.ID, s.cfg.RuntimeNamespace); rolloutError != nil {
		logError(rolloutError)
		var reason computerStartError
		if errors.As(rolloutError, &reason) {
			return reason
		}
		return errors.New("The computer did not finish starting in time. Open it again to retry.")
	}
	a.RuntimeURL = computerURL(a.ID, s.cfg.RuntimeNamespace)
	return nil
}

// activity exposes only browser activity from this agent's latest chat run.
// Run timestamps prevent a previous visit from opening a new task's browser.
func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	s.mu.Lock()
	l := s.leases[a.ID]
	s.mu.Unlock()
	var event struct {
		App    string    `json:"app"`
		Action string    `json:"action"`
		URL    string    `json:"url"`
		At     time.Time `json:"at"`
	}
	if !l.Started.IsZero() && a.RuntimeURL != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		res, err := s.runtimeRequest(ctx, a, "GET", "/activity", nil)
		if err == nil {
			defer res.Body.Close()
			if res.StatusCode == 200 {
				_ = json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&event)
			}
		}
	}
	if event.App != "browser" || event.At.Before(l.Started) || l.Started.IsZero() {
		event.App = ""
		event.Action = ""
		event.URL = ""
		event.At = time.Time{}
	}
	write(w, 200, map[string]any{"activity": event, "running": l.Busy, "started": l.Started})
}

// screenContentType is the MJPEG stream the desktop worker serves (backend/cmd/desktop); it is fixed here rather than
// taken from the computer, so a computer cannot have Orbit serve another kind of document.
const screenContentType = "multipart/x-mixed-replace; boundary=frame"

var inlineImageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

// downloadHeaders decides how Orbit serves a file from a computer by its name alone, never by what the computer says:
// raster images display inline with their fixed type, and everything else downloads.
func downloadHeaders(filePath string) (contentType, disposition string) {
	name := path.Base(strings.ReplaceAll(filePath, "\\", "/"))
	if name == "." || name == "/" {
		name = "download"
	}
	if imageType, isImage := inlineImageTypes[strings.ToLower(path.Ext(name))]; isImage {
		return imageType, mime.FormatMediaType("inline", map[string]string{"filename": name})
	}
	return "application/octet-stream", mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	res, err := s.runtimeRequest(ctx, a, "GET", "/file?path="+url.QueryEscape(r.URL.Query().Get("path")), nil)
	if err != nil {
		fail(w, 502, "File download unavailable")
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		fail(w, res.StatusCode, "File unavailable")
		return
	}
	contentType, disposition := downloadHeaders(r.URL.Query().Get("path"))
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Cache-Control", "private, no-store")
	if length := res.Header.Get("Content-Length"); length != "" {
		w.Header().Set("Content-Length", length)
	}
	w.WriteHeader(200)
	_, _ = io.Copy(w, res.Body)
}
