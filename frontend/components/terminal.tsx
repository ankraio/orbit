"use client";
import type { Terminal as XTerm } from "@xterm/xterm";
import { Maximize2, Minimize2 } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import KeyBar, { type Modifiers } from "@/components/key-bar";
import { useFullscreen } from "@/lib/fullscreen";

const CURSOR: Record<string, string> = {
  ArrowUp: "A",
  ArrowDown: "B",
  ArrowRight: "C",
  ArrowLeft: "D",
  Home: "H",
  End: "F",
};

// controlCharacter turns a character into what a terminal sends for it with Ctrl held (Ctrl+C is 0x03).
function controlCharacter(character: string) {
  if (character === " ") return "\x00";
  const code = character.toUpperCase().charCodeAt(0);
  return code >= 0x40 && code <= 0x5f ? String.fromCharCode(code & 0x1f) : character;
}

// sequence is what an xterm-compatible terminal sends for a key from the extra-keys bar.
function sequence(terminal: XTerm, key: string, modifiers: Modifiers) {
  const modifierCode = 1 + (modifiers.alt ? 2 : 0) + (modifiers.ctrl ? 4 : 0);
  const cursor = CURSOR[key];
  if (cursor) {
    if (modifierCode > 1) return `\x1b[1;${modifierCode}${cursor}`;
    return terminal.modes.applicationCursorKeysMode ? `\x1bO${cursor}` : `\x1b[${cursor}`;
  }
  if (key === "PageUp" || key === "PageDown") {
    const number = key === "PageUp" ? 5 : 6;
    return modifierCode > 1 ? `\x1b[${number};${modifierCode}~` : `\x1b[${number}~`;
  }
  if (key === "Escape") return "\x1b";
  if (key === "Tab") return modifiers.alt ? "\x1b\t" : "\t";
  const character = modifiers.ctrl ? controlCharacter(key) : key;
  return modifiers.alt ? `\x1b${character}` : character;
}

export default function Terminal({ agentId }: { agentId: string }) {
  const pane = useRef<HTMLDivElement>(null);
  const el = useRef<HTMLDivElement>(null);
  const terminalRef = useRef<XTerm | null>(null);
  const sendRef = useRef<(data: string) => void>(() => {});
  const [status, setStatus] = useState("Connecting…");
  const [modifiers, setModifiers] = useState<Modifiers>({ ctrl: false, alt: false });
  const modifiersRef = useRef(modifiers);
  modifiersRef.current = modifiers;
  const fullscreen = useFullscreen(pane);
  useEffect(() => {
    let disposed = false;
    let cleanup = () => {};
    Promise.all([import("@xterm/xterm"), import("@xterm/addon-fit")]).then(
      ([{ Terminal }, { FitAddon }]) => {
        if (disposed || !el.current) return;
        const t = new Terminal({
          cursorBlink: true,
          fontFamily: "ui-monospace, monospace",
          fontSize: 13,
          theme: {
            background: "#151519",
            foreground: "#eeeef3",
            cursor: "#cab4f8",
          },
          convertEol: true,
        });
        terminalRef.current = t;
        const fit = new FitAddon();
        t.loadAddon(fit);
        t.open(el.current);
        fit.fit();
        const ws = new WebSocket(
          `${location.protocol === "https:" ? "wss:" : "ws:"}//${location.host}/api/agents/${agentId}/terminal`,
        );
        ws.binaryType = "arraybuffer";
        sendRef.current = (data) => {
          if (ws.readyState === 1) ws.send(JSON.stringify({ type: "input", data }));
        };
        const resize = () => {
          fit.fit();
          if (ws.readyState === 1)
            ws.send(
              JSON.stringify({ type: "resize", cols: t.cols, rows: t.rows }),
            );
        };
        ws.onopen = () => {
          setStatus("Connected");
          resize();
        };
        ws.onmessage = (e) =>
          t.write(typeof e.data === "string" ? e.data : new Uint8Array(e.data));
        ws.onclose = () =>
          setStatus("Disconnected — take control and reopen the terminal");
        ws.onerror = () => setStatus("Terminal connection failed");
        const input = t.onData((data) => {
          // A latched Ctrl or Alt from the extra-keys bar applies to the next character typed on the phone keyboard.
          const latched = modifiersRef.current;
          if ((latched.ctrl || latched.alt) && data.length === 1) {
            setModifiers({ ctrl: false, alt: false });
            sendRef.current(sequence(t, data, latched));
            return;
          }
          sendRef.current(data);
        });
        const observer = new ResizeObserver(resize);
        observer.observe(el.current);
        cleanup = () => {
          observer.disconnect();
          input.dispose();
          sendRef.current = () => {};
          terminalRef.current = null;
          ws.close();
          t.dispose();
        };
      },
    );
    return () => {
      disposed = true;
      cleanup();
    };
  }, [agentId]);
  return (
    <div className={`terminal-pane ${fullscreen.cover ? "cover-window" : ""}`} ref={pane}>
      <div className="terminal-status">
        <span className="dot" />
        {status}
        <code>~/workspace</code>
        <button
          type="button"
          className="pane-tool"
          aria-label={fullscreen.active ? "Exit full screen" : "Full screen"}
          title={fullscreen.active ? "Exit full screen" : "Full screen"}
          onClick={fullscreen.toggle}
        >
          {fullscreen.active ? <Minimize2 size={14} /> : <Maximize2 size={14} />}
        </button>
      </div>
      <div className="xterm-host" ref={el} />
      <KeyBar
        modifiers={modifiers}
        onModifiers={setModifiers}
        onKey={(key, pressed) => {
          const t = terminalRef.current;
          if (!t) return;
          sendRef.current(sequence(t, key, pressed));
        }}
      />
    </div>
  );
}
