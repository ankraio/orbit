package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

const (
	displayName      = ":99"
	displayWidth     = 1440
	displayHeight    = 900
	streamFrameRate  = 25
	keyframeInterval = 2 * streamFrameRate
	viewerBacklog    = 3 * keyframeInterval
	maximumScroll    = 10
)

// encoderIdleStop keeps the encoder running briefly after the last viewer leaves, so a reconnect or a switch between
// tabs resumes from the cached keyframe instead of starting ffmpeg again.
var encoderIdleStop = 5 * time.Second

type inputEvent struct {
	Type   string `json:"type"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Button int    `json:"button"`
	Count  int    `json:"count"`
	Key    string `json:"key"`
	Text   string `json:"text"`
	App    string `json:"app"`
}

type invalidInputError string

func (message invalidInputError) Error() string { return string(message) }

// pointer injects pointer events through one persistent XTEST connection: a mouse move costs a request on an open
// socket instead of starting an xdotool process.
type pointer struct {
	connection *xgb.Conn
	root       xproto.Window
}

var desktopPointer pointer

func (p *pointer) fake(kind byte, detail byte, x, y int) error {
	if p.connection == nil {
		connection, connectError := xgb.NewConnDisplay(displayName)
		if connectError != nil {
			return connectError
		}
		if initError := xtest.Init(connection); initError != nil {
			connection.Close()
			return initError
		}
		p.connection, p.root = connection, xproto.Setup(connection).DefaultScreen(connection).Root
	}
	if fakeError := xtest.FakeInputChecked(p.connection, kind, detail, 0, p.root, int16(x), int16(y), 0).Check(); fakeError != nil {
		p.connection.Close()
		p.connection = nil
		return fakeError
	}
	return nil
}
func (p *pointer) move(x, y int) error { return p.fake(xproto.MotionNotify, 0, x, y) }
func (p *pointer) button(button int, pressed bool) error {
	kind := byte(xproto.ButtonRelease)
	if pressed {
		kind = xproto.ButtonPress
	}
	return p.fake(kind, byte(button), 0, 0)
}

// applyInput performs one validated input event on the display. The caller holds inputMu.
func applyInput(ctx context.Context, event inputEvent) error {
	switch event.Type {
	case "move", "click", "press", "release":
		if event.X < 0 || event.X >= displayWidth || event.Y < 0 || event.Y >= displayHeight {
			return invalidInputError("outside display")
		}
		if event.Button < 1 || event.Button > 3 {
			event.Button = 1
		}
		if moveError := desktopPointer.move(event.X, event.Y); moveError != nil {
			return moveError
		}
		switch event.Type {
		case "press":
			return desktopPointer.button(event.Button, true)
		case "release":
			return desktopPointer.button(event.Button, false)
		case "click":
			if pressError := desktopPointer.button(event.Button, true); pressError != nil {
				return pressError
			}
			return desktopPointer.button(event.Button, false)
		}
		return nil
	case "scroll":
		// 4 and 5 scroll up and down, 6 and 7 left and right.
		if event.Button < 4 || event.Button > 7 {
			return invalidInputError("invalid scroll")
		}
		count := min(max(event.Count, 1), maximumScroll)
		for range count {
			if pressError := desktopPointer.button(event.Button, true); pressError != nil {
				return pressError
			}
			if releaseError := desktopPointer.button(event.Button, false); releaseError != nil {
				return releaseError
			}
		}
		return nil
	case "key":
		if len(event.Key) > 80 || event.Key == "" || strings.ContainsAny(event.Key, " \n\t\x00") || strings.HasPrefix(event.Key, "-") {
			return invalidInputError("invalid key")
		}
		return xdotool(ctx, "key", "--clearmodifiers", event.Key)
	case "text":
		if len(event.Text) > 4096 {
			return invalidInputError("text too long")
		}
		return xdotool(ctx, "type", "--clearmodifiers", "--delay", "0", "--", event.Text)
	}
	return invalidInputError("unknown input")
}
func xdotool(ctx context.Context, arguments ...string) error {
	if runError := exec.CommandContext(ctx, "xdotool", arguments...).Run(); runError != nil {
		return errors.New("input failed")
	}
	return nil
}

// inputQueue holds a control connection's pending events in order. Consecutive moves collapse into the latest, so a
// fast pointer never builds a backlog behind the display.
type inputQueue struct {
	mu     sync.Mutex
	ready  *sync.Cond
	events []inputEvent
	closed bool
}

func newInputQueue() *inputQueue {
	queue := &inputQueue{}
	queue.ready = sync.NewCond(&queue.mu)
	return queue
}
func (queue *inputQueue) push(event inputEvent) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if last := len(queue.events) - 1; event.Type == "move" && last >= 0 && queue.events[last].Type == "move" {
		queue.events[last] = event
	} else {
		queue.events = append(queue.events, event)
	}
	queue.ready.Signal()
}
func (queue *inputQueue) close() {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.closed = true
	queue.ready.Broadcast()
}
func (queue *inputQueue) pop() (inputEvent, bool) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	for len(queue.events) == 0 && !queue.closed {
		queue.ready.Wait()
	}
	if len(queue.events) == 0 {
		return inputEvent{}, false
	}
	event := queue.events[0]
	queue.events = queue.events[1:]
	return event, true
}

// control applies a WebSocket of JSON input events in order without a reply per event; only failures are reported.
func control(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	connection, upgradeError := upgrader.Upgrade(w, r, nil)
	if upgradeError != nil {
		return
	}
	defer connection.Close()
	connection.SetReadLimit(16384)
	queue := newInputQueue()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			event, ok := queue.pop()
			if !ok {
				return
			}
			inputMu.Lock()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			applyError := applyInput(ctx, event)
			cancel()
			inputMu.Unlock()
			if applyError != nil {
				message, _ := json.Marshal(map[string]string{"error": applyError.Error(), "type": event.Type})
				_ = connection.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if connection.WriteMessage(websocket.TextMessage, message) != nil {
					return
				}
			}
		}
	}()
	defer func() { queue.close(); <-done }()
	for {
		_, message, readError := connection.ReadMessage()
		if readError != nil {
			return
		}
		var event inputEvent
		if json.Unmarshal(message, &event) != nil {
			return
		}
		// Browsers cannot send WebSocket pings; the client's keepalive stops proxies closing an idle control socket.
		if event.Type != "ping" {
			queue.push(event)
		}
	}
}

// streamMessage is either the decoder configuration (JSON text) or one encoded frame.
type streamMessage struct {
	configuration []byte
	frame         []byte
	key           bool
}

type streamViewer struct {
	messages      chan streamMessage
	waitingForKey bool
}

// videoHub runs one H.264 encoder for the display while anyone watches and fans its frames out to every viewer. It
// keeps the frames since the last keyframe so a new viewer starts decoding at once instead of waiting for the next.
type videoHub struct {
	mu            sync.Mutex
	viewers       map[*streamViewer]struct{}
	configuration []byte
	group         []streamMessage
	running       bool
	cancel        context.CancelFunc
	idleTimer     *time.Timer
	encode        func(ctx context.Context, hub *videoHub) error
}

var desktopVideo = &videoHub{encode: runEncoder}

func (hub *videoHub) join() *streamViewer {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.viewers == nil {
		hub.viewers = map[*streamViewer]struct{}{}
	}
	viewer := &streamViewer{messages: make(chan streamMessage, viewerBacklog+keyframeInterval+1)}
	if hub.configuration != nil {
		viewer.messages <- streamMessage{configuration: hub.configuration}
	}
	if len(hub.group) == 0 {
		viewer.waitingForKey = true
	}
	for _, message := range hub.group {
		viewer.messages <- message
	}
	hub.viewers[viewer] = struct{}{}
	if hub.idleTimer != nil {
		hub.idleTimer.Stop()
		hub.idleTimer = nil
	}
	if !hub.running {
		ctx, cancel := context.WithCancel(context.Background())
		hub.running, hub.cancel = true, cancel
		go func() {
			if encodeError := hub.encode(ctx, hub); encodeError != nil && ctx.Err() == nil {
				log.Printf("screen encoder stopped: %v", encodeError)
			}
			hub.stopped(cancel)
		}()
	}
	return viewer
}
func (hub *videoHub) leave(viewer *streamViewer) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if _, ok := hub.viewers[viewer]; !ok {
		return
	}
	delete(hub.viewers, viewer)
	if len(hub.viewers) == 0 && hub.running && hub.idleTimer == nil {
		hub.idleTimer = time.AfterFunc(encoderIdleStop, func() {
			hub.mu.Lock()
			defer hub.mu.Unlock()
			if len(hub.viewers) == 0 && hub.cancel != nil {
				hub.cancel()
			}
			hub.idleTimer = nil
		})
	}
}

// stopped resets the hub after its encoder exits and ends every viewer's stream so their clients reconnect.
func (hub *videoHub) stopped(cancel context.CancelFunc) {
	cancel()
	hub.mu.Lock()
	defer hub.mu.Unlock()
	hub.running, hub.cancel, hub.configuration, hub.group = false, nil, nil, nil
	for viewer := range hub.viewers {
		close(viewer.messages)
		delete(hub.viewers, viewer)
	}
}
func (hub *videoHub) configure(configuration []byte) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	hub.configuration, hub.group = configuration, nil
	for viewer := range hub.viewers {
		hub.deliver(viewer, streamMessage{configuration: configuration})
		viewer.waitingForKey = true
	}
}
func (hub *videoHub) publish(frame []byte, key bool) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	message := streamMessage{frame: frame, key: key}
	if key {
		hub.group = []streamMessage{message}
	} else if len(hub.group) > 0 && len(hub.group) < viewerBacklog {
		hub.group = append(hub.group, message)
	} else {
		hub.group = nil
	}
	for viewer := range hub.viewers {
		if viewer.waitingForKey && !key {
			continue
		}
		viewer.waitingForKey = !hub.deliver(viewer, message)
	}
}

// deliver queues a message without blocking the encoder; a viewer that has fallen a backlog behind skips to the next
// keyframe rather than slowing everyone else.
func (hub *videoHub) deliver(viewer *streamViewer, message streamMessage) bool {
	select {
	case viewer.messages <- message:
		return true
	default:
		return false
	}
}

func stream(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	connection, upgradeError := upgrader.Upgrade(w, r, nil)
	if upgradeError != nil {
		return
	}
	defer connection.Close()
	viewer := desktopVideo.join()
	defer desktopVideo.leave(viewer)
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, _, readError := connection.ReadMessage(); readError != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-closed:
			return
		case message, ok := <-viewer.messages:
			if !ok {
				return
			}
			_ = connection.SetWriteDeadline(time.Now().Add(10 * time.Second))
			var writeError error
			if message.configuration != nil {
				writeError = connection.WriteMessage(websocket.TextMessage, message.configuration)
			} else {
				flag := byte(0)
				if message.key {
					flag = 1
				}
				writeError = connection.WriteMessage(websocket.BinaryMessage, append([]byte{flag}, message.frame...))
			}
			if writeError != nil {
				return
			}
		}
	}
}

// runEncoder captures the display with ffmpeg as H.264 in fragmented MP4 with one fragment per frame, so every frame
// arrives as soon as it is encoded with its exact length, and the decoder configuration comes from the avcC box.
func runEncoder(ctx context.Context, hub *videoHub) error {
	command := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error",
		"-f", "x11grab", "-draw_mouse", "1", "-framerate", fmt.Sprint(streamFrameRate), "-video_size", fmt.Sprintf("%dx%d", displayWidth, displayHeight), "-i", displayName,
		"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-profile:v", "baseline", "-pix_fmt", "yuv420p",
		"-g", fmt.Sprint(keyframeInterval), "-bf", "0", "-threads", "2",
		"-f", "mp4", "-movflags", "frag_every_frame+empty_moov+default_base_moof", "-flush_packets", "1", "pipe:1")
	output, pipeError := command.StdoutPipe()
	if pipeError != nil {
		return pipeError
	}
	if startError := command.Start(); startError != nil {
		return startError
	}
	readError := readFragments(output, hub)
	_ = command.Process.Kill()
	_ = command.Wait()
	return readError
}

// readFragments reads MP4 boxes: the avcC box in moov becomes the decoder configuration and each mdat one frame of
// length-prefixed NAL units.
func readFragments(input io.Reader, hub *videoHub) error {
	header := make([]byte, 8)
	for {
		if _, readError := io.ReadFull(input, header); readError != nil {
			return readError
		}
		size, kind := binary.BigEndian.Uint32(header), string(header[4:])
		if size < 8 || size > 32<<20 {
			return fmt.Errorf("unsupported %q box of %d bytes", kind, size)
		}
		body := make([]byte, size-8)
		if _, readError := io.ReadFull(input, body); readError != nil {
			return readError
		}
		switch kind {
		case "moov":
			configuration, configurationError := decoderConfiguration(body)
			if configurationError != nil {
				return configurationError
			}
			hub.configure(configuration)
		case "mdat":
			hub.publish(body, containsKeyframe(body))
		}
	}
}

// decoderConfiguration describes the stream for the browser's VideoDecoder: the codec string from the avcC record's
// profile and level bytes, and the record itself as the decoder description.
func decoderConfiguration(moov []byte) ([]byte, error) {
	index := bytes.Index(moov, []byte("avcC"))
	if index < 4 {
		return nil, errors.New("encoder output has no avcC record")
	}
	size := int(binary.BigEndian.Uint32(moov[index-4:]))
	if size < 12 || index-4+size > len(moov) {
		return nil, errors.New("encoder output has a malformed avcC record")
	}
	record := moov[index+4 : index-4+size]
	return json.Marshal(map[string]any{
		"codec":       fmt.Sprintf("avc1.%02x%02x%02x", record[1], record[2], record[3]),
		"description": base64.StdEncoding.EncodeToString(record),
		"width":       displayWidth,
		"height":      displayHeight,
	})
}

// containsKeyframe reports whether a frame of 4-byte length-prefixed NAL units holds an IDR slice.
func containsKeyframe(frame []byte) bool {
	for len(frame) > 4 {
		length := int(binary.BigEndian.Uint32(frame))
		if length <= 0 || length > len(frame)-4 {
			return false
		}
		if frame[4]&0x1f == 5 {
			return true
		}
		frame = frame[4+length:]
	}
	return false
}
