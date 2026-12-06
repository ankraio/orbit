"use client";
import { Keyboard, Maximize2, Minimize2 } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import KeyBar, { type Modifiers } from "@/components/key-bar";
import { useFullscreen } from "@/lib/fullscreen";

const WIDTH = 1440;
const HEIGHT = 900;
const FRAME_MICROSECONDS = 40_000;
const WHEEL_NOTCH = 60;
// A touch that moves less than this is a tap; one held this long without moving is a right click.
const TAP_SLOP = 10;
const LONG_PRESS_MILLISECONDS = 550;
// X keysym names for the extra-keys bar; characters not listed are their own keysym.
const KEYSYMS: Record<string, string> = {
  ArrowUp: "Up",
  ArrowDown: "Down",
  ArrowLeft: "Left",
  ArrowRight: "Right",
  PageUp: "Prior",
  PageDown: "Next",
  "|": "bar",
  "/": "slash",
  "-": "minus",
  "~": "asciitilde",
  " ": "space",
};

type InputEvent = Record<string, string | number>;
type StreamState = "connecting" | "live" | "reconnecting";

const KEYS: Record<string, string> = {
  Enter: "Return",
  Backspace: "BackSpace",
  Escape: "Escape",
  Tab: "Tab",
  ArrowLeft: "Left",
  ArrowRight: "Right",
  ArrowUp: "Up",
  ArrowDown: "Down",
  Delete: "Delete",
  Home: "Home",
  End: "End",
  PageUp: "Prior",
  PageDown: "Next",
  " ": "space",
};

function socketURL(agentId: string, path: string) {
  return `${location.protocol === "https:" ? "wss:" : "ws:"}//${location.host}/api/agents/${agentId}/${path}`;
}

function decodeBase64(value: string) {
  return Uint8Array.from(atob(value), (character) => character.charCodeAt(0));
}

/**
 * The agent computer's live screen. It plays the shared H.264 stream with WebCodecs onto a canvas (MJPEG where the
 * browser has no VideoDecoder) and, while the user has control, sends pointer and keyboard input over one WebSocket
 * without waiting for a reply per event.
 */
export default function LiveScreen({
  agentId,
  name,
  controlling,
  onUnavailable,
  onError,
  children,
}: {
  agentId: string;
  name: string;
  controlling: boolean;
  onUnavailable: () => void;
  onError: (message: string) => void;
  children?: ReactNode;
}) {
  const frameRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const keyboardRef = useRef<HTMLTextAreaElement>(null);
  const sendRef = useRef<(event: InputEvent) => void>(() => {});
  const [mode, setMode] = useState<"video" | "mjpeg">(() =>
    typeof window !== "undefined" && "VideoDecoder" in window
      ? "video"
      : "mjpeg",
  );
  const [state, setState] = useState<StreamState>("connecting");
  const [framesPerSecond, setFramesPerSecond] = useState(0);
  const fullscreen = useFullscreen(frameRef);
  const [modifiers, setModifiers] = useState<Modifiers>({ ctrl: false, alt: false });
  const [touchHint, setTouchHint] = useState(false);
  const touch = useRef<{
    id: number;
    clientX: number;
    clientY: number;
    at: { x: number; y: number };
    scrolling: boolean;
    done: boolean;
    timer?: ReturnType<typeof setTimeout>;
  } | null>(null);
  const callbacks = useRef({ onUnavailable, onError });
  callbacks.current = { onUnavailable, onError };

  useEffect(() => {
    if (mode !== "video") return;
    const canvas = canvasRef.current;
    const context = canvas?.getContext("2d", { alpha: false });
    if (!canvas || !context) return;
    let disposed = false;
    let socket: WebSocket | null = null;
    let decoder: VideoDecoder | null = null;
    let configuration: VideoDecoderConfig | null = null;
    let waitingForKey = true;
    let timestamp = 0;
    let frames = 0;
    let failures = 0;
    let retry: ReturnType<typeof setTimeout> | undefined;

    const createDecoder = () => {
      decoder?.close();
      decoder = new VideoDecoder({
        output: (frame) => {
          context.drawImage(frame, 0, 0, WIDTH, HEIGHT);
          frame.close();
          frames++;
          if (failures) failures = 0;
        },
        // A corrupt or missing frame closes the decoder; start again from the next keyframe.
        error: () => {
          waitingForKey = true;
          if (!disposed && configuration) createDecoder();
        },
      });
      if (configuration) decoder.configure(configuration);
      waitingForKey = true;
    };
    const connect = () => {
      if (disposed || document.hidden) return;
      socket = new WebSocket(socketURL(agentId, "stream"));
      socket.binaryType = "arraybuffer";
      socket.onmessage = async (message) => {
        if (typeof message.data === "string") {
          const settings = JSON.parse(message.data);
          const candidate: VideoDecoderConfig = {
            codec: settings.codec,
            description: decodeBase64(settings.description),
            codedWidth: settings.width,
            codedHeight: settings.height,
            optimizeForLatency: true,
          };
          const support = await VideoDecoder.isConfigSupported(candidate);
          if (disposed) return;
          if (!support.supported) {
            setMode("mjpeg");
            return;
          }
          configuration = candidate;
          createDecoder();
          return;
        }
        const data = new Uint8Array(message.data);
        const key = data[0] === 1;
        if (!decoder || decoder.state !== "configured") return;
        // Behind by more than a few frames: drop to the next keyframe instead of playing catch-up.
        if (!key && (waitingForKey || decoder.decodeQueueSize > 8)) {
          waitingForKey = true;
          return;
        }
        waitingForKey = false;
        decoder.decode(
          new EncodedVideoChunk({
            type: key ? "key" : "delta",
            timestamp,
            data: data.subarray(1),
          }),
        );
        timestamp += FRAME_MICROSECONDS;
      };
      socket.onclose = () => {
        socket = null;
        if (disposed || document.hidden) return;
        failures++;
        if (failures >= 5) {
          callbacks.current.onUnavailable();
          return;
        }
        setState("reconnecting");
        retry = setTimeout(connect, Math.min(400 * 2 ** failures, 5000));
      };
    };
    const visibility = () => {
      if (document.hidden) {
        socket?.close();
      } else if (!socket) {
        setState("connecting");
        connect();
      }
    };
    const meter = setInterval(() => {
      setFramesPerSecond(frames);
      if (frames) setState("live");
      frames = 0;
    }, 1000);
    document.addEventListener("visibilitychange", visibility);
    connect();
    return () => {
      disposed = true;
      clearTimeout(retry);
      clearInterval(meter);
      document.removeEventListener("visibilitychange", visibility);
      socket?.close();
      if (decoder && decoder.state !== "closed") decoder.close();
    };
  }, [agentId, mode]);

  useEffect(() => {
    if (!controlling) {
      sendRef.current = () => {};
      return;
    }
    let disposed = false;
    let socket: WebSocket | null = null;
    let pending: string[] = [];
    let retry: ReturnType<typeof setTimeout> | undefined;
    const connect = () => {
      if (disposed) return;
      const current = new WebSocket(socketURL(agentId, "control"));
      socket = current;
      current.onopen = () => {
        for (const message of pending) current.send(message);
        pending = [];
      };
      current.onmessage = (message) => {
        try {
          const report = JSON.parse(message.data);
          if (report.error && report.type !== "move")
            callbacks.current.onError(`The computer refused that input: ${report.error}`);
        } catch {}
      };
      current.onclose = () => {
        if (socket === current) socket = null;
        if (!disposed) retry = setTimeout(connect, 1000);
      };
    };
    sendRef.current = (event) => {
      const message = JSON.stringify(event);
      if (socket?.readyState === WebSocket.OPEN) socket.send(message);
      else if (pending.length < 200) pending.push(message);
    };
    // Proxies close a WebSocket that stays silent; browsers cannot send protocol pings.
    const keepalive = setInterval(() => sendRef.current({ type: "ping" }), 25_000);
    connect();
    frameRef.current?.focus();
    setTouchHint(true);
    const hint = setTimeout(() => setTouchHint(false), 6000);
    return () => {
      clearTimeout(hint);
      setTouchHint(false);
      disposed = true;
      clearTimeout(retry);
      clearInterval(keepalive);
      sendRef.current = () => {};
      socket?.close();
    };
  }, [agentId, controlling]);

  // Pointer moves, typed characters and wheel notches are gathered and sent once per animation frame.
  const batch = useRef({
    move: null as { x: number; y: number } | null,
    text: "",
    wheelX: 0,
    wheelY: 0,
    scheduled: 0,
  });
  const flush = () => {
    const pending = batch.current;
    pending.scheduled = 0;
    if (pending.text) {
      sendRef.current({ type: "text", text: pending.text });
      pending.text = "";
    }
    if (pending.move) {
      sendRef.current({ type: "move", ...pending.move });
      pending.move = null;
    }
    for (const [axis, negative, positive] of [
      ["wheelY", 4, 5],
      ["wheelX", 6, 7],
    ] as const) {
      const notches = Math.trunc(pending[axis] / WHEEL_NOTCH);
      if (notches) {
        sendRef.current({
          type: "scroll",
          button: notches < 0 ? negative : positive,
          count: Math.min(Math.abs(notches), 10),
        });
        pending[axis] -= notches * WHEEL_NOTCH;
      }
    }
  };
  const schedule = () => {
    if (!batch.current.scheduled)
      batch.current.scheduled = requestAnimationFrame(flush);
  };
  const flushNow = () => {
    cancelAnimationFrame(batch.current.scheduled);
    flush();
  };

  // The display keeps its 1440x900 aspect inside the panel (object-fit: contain); map through the letterbox.
  const position = (event: { clientX: number; clientY: number; currentTarget: Element }) => {
    const rect = event.currentTarget.getBoundingClientRect();
    const scale = Math.min(rect.width / WIDTH, rect.height / HEIGHT) || 1;
    const left = rect.left + (rect.width - WIDTH * scale) / 2;
    const top = rect.top + (rect.height - HEIGHT * scale) / 2;
    return {
      x: Math.max(0, Math.min(WIDTH - 1, Math.floor((event.clientX - left) / scale))),
      y: Math.max(0, Math.min(HEIGHT - 1, Math.floor((event.clientY - top) / scale))),
    };
  };
  const button = (pointerButton: number) =>
    pointerButton === 2 ? 3 : pointerButton === 1 ? 2 : 1;

  useEffect(() => {
    const frame = frameRef.current;
    if (!frame || !controlling) return;
    const wheel = (event: WheelEvent) => {
      event.preventDefault();
      const unit = event.deltaMode === 1 ? 40 : event.deltaMode === 2 ? 800 : 1;
      batch.current.wheelX += event.deltaX * unit;
      batch.current.wheelY += event.deltaY * unit;
      schedule();
    };
    frame.addEventListener("wheel", wheel, { passive: false });
    return () => frame.removeEventListener("wheel", wheel);
  }, [controlling]);

  // A key from the extra-keys bar or, with Ctrl or Alt latched, from the phone keyboard.
  const sendKey = (key: string, pressed: Modifiers) => {
    flushNow();
    const name = KEYSYMS[key] || key;
    if (key.length === 1 && !pressed.ctrl && !pressed.alt) {
      sendRef.current({ type: "text", text: key });
      return;
    }
    sendRef.current({
      type: "key",
      key: [pressed.ctrl ? "ctrl" : "", pressed.alt ? "alt" : "", name].filter(Boolean).join("+"),
    });
  };

  function key(event: React.KeyboardEvent) {
    if (!controlling || event.target === keyboardRef.current) return;
    if (["Shift", "Control", "Alt", "Meta", "CapsLock"].includes(event.key)) return;
    const command = event.ctrlKey || event.metaKey;
    // Let the browser turn Ctrl/Cmd+V into a paste event, which carries the local clipboard.
    if (command && event.key.toLowerCase() === "v") return;
    event.preventDefault();
    if (event.key.length === 1 && !command && !event.altKey) {
      batch.current.text += event.key;
      schedule();
      return;
    }
    flushNow();
    const modifiers = [
      command ? "ctrl" : "",
      event.altKey ? "alt" : "",
      event.shiftKey ? "shift" : "",
    ].filter(Boolean);
    sendRef.current({
      type: "key",
      key: [...modifiers, KEYS[event.key] || event.key].join("+"),
    });
  }

  // On a touch screen a tap clicks, a drag scrolls the page under the finger and a long press right-clicks; the
  // remote pointer moves to where the finger went down so hover menus and the target follow it.
  const click = (at: { x: number; y: number }, pointerButton: number) => {
    flushNow();
    sendRef.current({ type: "click", ...at, button: pointerButton });
  };
  const touchHandlers = {
    down: (event: React.PointerEvent<HTMLElement>) => {
      if (touch.current) return;
      const at = position(event);
      touch.current = {
        id: event.pointerId,
        clientX: event.clientX,
        clientY: event.clientY,
        at,
        scrolling: false,
        done: false,
      };
      flushNow();
      sendRef.current({ type: "move", ...at });
      const current = touch.current;
      current.timer = setTimeout(() => {
        if (touch.current !== current || current.scrolling) return;
        current.done = true;
        click(current.at, 3);
      }, LONG_PRESS_MILLISECONDS);
    },
    move: (event: React.PointerEvent<HTMLElement>) => {
      const current = touch.current;
      if (!current || current.id !== event.pointerId || current.done) return;
      const deltaX = current.clientX - event.clientX;
      const deltaY = current.clientY - event.clientY;
      if (!current.scrolling && Math.hypot(deltaX, deltaY) < TAP_SLOP) return;
      current.scrolling = true;
      clearTimeout(current.timer);
      // Content follows the finger: dragging up scrolls down. Phone pixels are small, so each counts double.
      batch.current.wheelX += deltaX * 2;
      batch.current.wheelY += deltaY * 2;
      current.clientX = event.clientX;
      current.clientY = event.clientY;
      schedule();
    },
    up: (event: React.PointerEvent<HTMLElement>, cancelled: boolean) => {
      const current = touch.current;
      if (!current || current.id !== event.pointerId) return;
      clearTimeout(current.timer);
      touch.current = null;
      if (!cancelled && !current.scrolling && !current.done) click(current.at, 1);
    },
  };

  const surface = {
    onPointerDown: (event: React.PointerEvent<HTMLElement>) => {
      if (!controlling) return;
      event.preventDefault();
      event.currentTarget.setPointerCapture(event.pointerId);
      frameRef.current?.focus();
      if (event.pointerType === "touch") {
        touchHandlers.down(event);
        return;
      }
      flushNow();
      sendRef.current({ type: "press", ...position(event), button: button(event.button) });
    },
    onPointerMove: (event: React.PointerEvent<HTMLElement>) => {
      if (!controlling) return;
      if (event.pointerType === "touch") {
        touchHandlers.move(event);
        return;
      }
      batch.current.move = position(event);
      schedule();
    },
    onPointerUp: (event: React.PointerEvent<HTMLElement>) => {
      if (!controlling) return;
      if (event.pointerType === "touch") {
        touchHandlers.up(event, false);
        return;
      }
      flushNow();
      sendRef.current({ type: "release", ...position(event), button: button(event.button) });
    },
    onPointerCancel: (event: React.PointerEvent<HTMLElement>) => {
      if (!controlling) return;
      if (event.pointerType === "touch") {
        touchHandlers.up(event, true);
        return;
      }
      flushNow();
      sendRef.current({ type: "release", ...position(event), button: 1 });
    },
    onContextMenu: (event: React.MouseEvent) => event.preventDefault(),
  };

  const status =
    mode === "mjpeg"
      ? "Live"
      : state === "live"
        ? `Live · ${framesPerSecond} fps`
        : state === "reconnecting"
          ? "Reconnecting…"
          : "Connecting…";

  return (
    <div
      ref={frameRef}
      className={`live-screen ${controlling ? "controlled" : ""} ${fullscreen.cover ? "cover-window" : ""}`}
      tabIndex={controlling ? 0 : -1}
      role="application"
      aria-label={
        controlling
          ? `${name}’s computer. Your keyboard and mouse control it.`
          : `${name}’s live computer screen. Use computer to take control.`
      }
      onKeyDown={key}
      onPaste={(event) => {
        if (!controlling) return;
        event.preventDefault();
        flushNow();
        const text = event.clipboardData.getData("text");
        if (text) sendRef.current({ type: "text", text: text.slice(0, 4096) });
      }}
    >
      {mode === "video" ? (
        <canvas
          ref={canvasRef}
          width={WIDTH}
          height={HEIGHT}
          aria-hidden="true"
          {...surface}
        />
      ) : (
        <img
          src={`/api/agents/${agentId}/screen`}
          alt={`${name}’s live computer screen`}
          draggable={false}
          onError={onUnavailable}
          {...surface}
        />
      )}
      {state !== "live" && mode === "video" && (
        <div className="live-connecting" aria-live="polite">
          <span className="spinner" />
          {state === "reconnecting" ? "Reconnecting to the screen…" : "Connecting to the screen…"}
        </div>
      )}
      <div className="live-tools">
        <span className={`live-quality ${state}`}>
          <span className="dot" />
          {status}
        </span>
        {controlling && (
          <button
            className="live-tool keyboard-tool"
            aria-label="Show keyboard"
            title="Show keyboard"
            onClick={() => keyboardRef.current?.focus()}
          >
            <Keyboard size={15} />
          </button>
        )}
        <button
          className="live-tool"
          aria-label={fullscreen.active ? "Exit full screen" : "Full screen"}
          title={fullscreen.active ? "Exit full screen" : "Full screen"}
          onClick={fullscreen.toggle}
        >
          {fullscreen.active ? <Minimize2 size={15} /> : <Maximize2 size={15} />}
        </button>
      </div>
      {controlling && touchHint && (
        <div className="live-touch-hint" aria-hidden="true">
          Tap to click · drag to scroll · hold to right-click
        </div>
      )}
      {controlling && (
        // A phone shows its keyboard only for a text field: this one forwards what is typed into it.
        <textarea
          ref={keyboardRef}
          className="live-keyboard"
          aria-label="Type on the computer"
          autoCapitalize="off"
          autoComplete="off"
          autoCorrect="off"
          spellCheck={false}
          value=""
          onChange={(event) => {
            const text = event.target.value;
            if (!text) return;
            if ((modifiers.ctrl || modifiers.alt) && text.length === 1) {
              sendKey(text, modifiers);
              setModifiers({ ctrl: false, alt: false });
              return;
            }
            batch.current.text += text;
            schedule();
          }}
          onKeyDown={(event) => {
            const special = { Enter: "Return", Backspace: "BackSpace", Tab: "Tab" }[
              event.key as "Enter" | "Backspace" | "Tab"
            ];
            if (!special) return;
            event.preventDefault();
            flushNow();
            sendRef.current({ type: "key", key: special });
          }}
        />
      )}
      {controlling && (
        <KeyBar modifiers={modifiers} onModifiers={setModifiers} onKey={sendKey} />
      )}
      {children}
    </div>
  );
}
