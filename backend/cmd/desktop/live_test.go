package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"testing"
	"time"
)

func box(kind string, body []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(body)+8))
	return append(append(out, kind...), body...)
}

func frame(nalTypes ...byte) []byte {
	var out []byte
	for _, nalType := range nalTypes {
		out = binary.BigEndian.AppendUint32(out, 3)
		out = append(out, nalType, 0xaa, 0xbb)
	}
	return out
}

// idleHub is a hub whose encoder is already marked running, so tests drive configure and publish themselves.
func idleHub() *videoHub {
	return &videoHub{running: true, encode: func(context.Context, *videoHub) error { return nil }}
}

func receive(t *testing.T, viewer *streamViewer) streamMessage {
	t.Helper()
	select {
	case message := <-viewer.messages:
		return message
	case <-time.After(time.Second):
		t.Fatal("no message")
		return streamMessage{}
	}
}

func TestReadFragmentsConfiguresTheDecoderAndPublishesFrames(t *testing.T) {
	hub := idleHub()
	viewer := hub.join()
	record := []byte{1, 0x42, 0xc0, 0x28, 0xff, 0xe1}
	moov := box("moov", box("trak", box("avcC", record)))
	input := bytes.Join([][]byte{box("ftyp", []byte("isom")), moov, box("moof", nil), box("mdat", frame(6, 5)), box("moof", nil), box("mdat", frame(1))}, nil)
	if readError := readFragments(bytes.NewReader(input), hub); readError != io.EOF {
		t.Fatal(readError)
	}
	var configuration struct {
		Codec       string `json:"codec"`
		Description string `json:"description"`
		Width       int    `json:"width"`
	}
	if json.Unmarshal(receive(t, viewer).configuration, &configuration) != nil || configuration.Codec != "avc1.42c028" || configuration.Description != "AULAKP/h" || configuration.Width != displayWidth {
		t.Fatalf("configuration %+v", configuration)
	}
	if first := receive(t, viewer); !first.key || !bytes.Equal(first.frame, frame(6, 5)) {
		t.Fatalf("first frame %+v", first)
	}
	if second := receive(t, viewer); second.key || !bytes.Equal(second.frame, frame(1)) {
		t.Fatalf("second frame %+v", second)
	}
}

func TestReadFragmentsRejectsAnImpossibleBox(t *testing.T) {
	if readError := readFragments(bytes.NewReader([]byte{0, 0, 0, 4, 'm', 'd', 'a', 't'}), idleHub()); readError == nil || readError == io.EOF {
		t.Fatal(readError)
	}
}

func TestLateViewerStartsFromTheLastKeyframe(t *testing.T) {
	hub := idleHub()
	hub.configure([]byte(`{"codec":"avc1.42c028"}`))
	hub.publish(frame(5), true)
	hub.publish(frame(1), false)
	hub.publish(frame(5), true)
	hub.publish(frame(1), false)
	viewer := hub.join()
	if message := receive(t, viewer); message.configuration == nil {
		t.Fatal("configuration was not first")
	}
	if message := receive(t, viewer); !message.key {
		t.Fatal("did not start at the keyframe")
	}
	if message := receive(t, viewer); message.key {
		t.Fatal("missing the frame after the keyframe")
	}
	if len(viewer.messages) != 0 {
		t.Fatalf("%d frames from before the last keyframe", len(viewer.messages))
	}
}

func TestViewerJoiningMidGroupWithoutCacheWaitsForAKeyframe(t *testing.T) {
	hub := idleHub()
	hub.configure([]byte(`{}`))
	viewer := hub.join()
	receive(t, viewer)
	hub.publish(frame(1), false)
	hub.publish(frame(5), true)
	if message := receive(t, viewer); !message.key {
		t.Fatal("a delta frame reached a viewer with no keyframe")
	}
}

func TestSlowViewerSkipsToTheNextKeyframe(t *testing.T) {
	hub := idleHub()
	hub.configure([]byte(`{}`))
	slow := hub.join()
	hub.publish(frame(5), true)
	for range cap(slow.messages) + 5 {
		hub.publish(frame(1), false)
	}
	for len(slow.messages) > 0 {
		<-slow.messages
	}
	hub.publish(frame(1), false)
	if len(slow.messages) != 0 {
		t.Fatal("a delta frame followed dropped frames")
	}
	hub.publish(frame(5), true)
	if message := receive(t, slow); !message.key {
		t.Fatal("slow viewer did not resume at the keyframe")
	}
}

func TestEncoderRunsOnlyWhileSomeoneWatches(t *testing.T) {
	previous := encoderIdleStop
	encoderIdleStop = 20 * time.Millisecond
	defer func() { encoderIdleStop = previous }()
	started, stopped := make(chan struct{}, 2), make(chan struct{}, 2)
	hub := &videoHub{encode: func(ctx context.Context, hub *videoHub) error {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return ctx.Err()
	}}
	first := hub.join()
	second := hub.join()
	<-started
	hub.leave(first)
	select {
	case <-stopped:
		t.Fatal("encoder stopped while a viewer remained")
	case <-time.After(60 * time.Millisecond):
	}
	hub.leave(second)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("encoder kept running without viewers")
	}
	// The encoder signals before the hub records that it stopped; a viewer joining in between is served by the
	// stopping encoder and reconnects, so wait for the hub to be idle before joining the next one.
	for deadline := time.Now().Add(time.Second); ; time.Sleep(5 * time.Millisecond) {
		hub.mu.Lock()
		running := hub.running
		hub.mu.Unlock()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the hub still counts a stopped encoder as running")
		}
	}
	third := hub.join()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("a new viewer did not restart the encoder")
	}
	hub.leave(third)
}

func TestEncoderExitEndsEveryStream(t *testing.T) {
	hub := &videoHub{encode: func(context.Context, *videoHub) error { return io.ErrUnexpectedEOF }}
	viewer := hub.join()
	select {
	case _, open := <-viewer.messages:
		if open {
			t.Fatal("expected the stream to end")
		}
	case <-time.After(time.Second):
		t.Fatal("stream stayed open after the encoder exited")
	}
}

func TestContainsKeyframe(t *testing.T) {
	for _, scenario := range []struct {
		frame []byte
		key   bool
	}{
		{frame(9, 7, 8, 5), true},
		{frame(9, 1), false},
		{nil, false},
		{[]byte{0, 0, 0, 99, 5}, false},
	} {
		if containsKeyframe(scenario.frame) != scenario.key {
			t.Errorf("containsKeyframe(%x) != %v", scenario.frame, scenario.key)
		}
	}
}

func TestInputQueueCollapsesConsecutiveMoves(t *testing.T) {
	queue := newInputQueue()
	for _, event := range []inputEvent{{Type: "move", X: 1}, {Type: "move", X: 2}, {Type: "press", X: 2}, {Type: "move", X: 3}, {Type: "move", X: 4}, {Type: "release", X: 4}} {
		queue.push(event)
	}
	queue.close()
	var got []inputEvent
	for {
		event, ok := queue.pop()
		if !ok {
			break
		}
		got = append(got, event)
	}
	want := []inputEvent{{Type: "move", X: 2}, {Type: "press", X: 2}, {Type: "move", X: 4}, {Type: "release", X: 4}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("got %+v", got)
		}
	}
}

func TestApplyInputRejectsInvalidEventsBeforeTouchingTheDisplay(t *testing.T) {
	for _, event := range []inputEvent{
		{Type: "move", X: displayWidth, Y: 10},
		{Type: "click", X: -1, Y: 10},
		{Type: "scroll", Button: 3},
		{Type: "key", Key: "-help"},
		{Type: "key", Key: "ctrl+a b"},
		{Type: "unknown"},
	} {
		if _, invalid := applyInput(context.Background(), event).(invalidInputError); !invalid {
			t.Errorf("%+v was not rejected as invalid", event)
		}
	}
}
