"use client";
import { useEffect, useRef } from "react";

export type Modifiers = { ctrl: boolean; alt: boolean };

type BarKey =
  | { label: string; key: string; ctrl?: boolean; name?: string; repeat?: boolean }
  | { label: string; modifier: keyof Modifiers; name: string };

// The keys a phone keyboard lacks for a terminal or a desktop: Esc, Tab, modifiers, arrows, paging, the usual
// control shortcuts, and symbols iOS hides behind two keyboard switches.
const KEYS: BarKey[] = [
  { label: "Esc", key: "Escape", name: "Escape" },
  { label: "Tab", key: "Tab", name: "Tab" },
  { label: "Ctrl", modifier: "ctrl", name: "Control (applies to the next key)" },
  { label: "Alt", modifier: "alt", name: "Alt (applies to the next key)" },
  { label: "←", key: "ArrowLeft", name: "Left arrow", repeat: true },
  { label: "↑", key: "ArrowUp", name: "Up arrow", repeat: true },
  { label: "↓", key: "ArrowDown", name: "Down arrow", repeat: true },
  { label: "→", key: "ArrowRight", name: "Right arrow", repeat: true },
  { label: "Home", key: "Home" },
  { label: "End", key: "End" },
  { label: "PgUp", key: "PageUp", name: "Page up", repeat: true },
  { label: "PgDn", key: "PageDown", name: "Page down", repeat: true },
  { label: "^C", key: "c", ctrl: true, name: "Control C" },
  { label: "^D", key: "d", ctrl: true, name: "Control D" },
  { label: "^Z", key: "z", ctrl: true, name: "Control Z" },
  { label: "^L", key: "l", ctrl: true, name: "Control L" },
  { label: "^R", key: "r", ctrl: true, name: "Control R" },
  { label: "|", key: "|", name: "Pipe" },
  { label: "/", key: "/", name: "Slash" },
  { label: "-", key: "-", name: "Dash" },
  { label: "~", key: "~", name: "Tilde" },
];

/**
 * A row of extra keys above a phone keyboard. Buttons never take focus, so the phone keyboard stays open; Ctrl and Alt
 * latch for the next key, from this bar or from the phone keyboard; arrows and paging repeat while held.
 */
export default function KeyBar({
  modifiers,
  onModifiers,
  onKey,
}: {
  modifiers: Modifiers;
  onModifiers: (modifiers: Modifiers) => void;
  onKey: (key: string, modifiers: Modifiers) => void;
}) {
  const repeat = useRef<{ delay?: ReturnType<typeof setTimeout>; every?: ReturnType<typeof setInterval> }>({});
  const stop = () => {
    clearTimeout(repeat.current.delay);
    clearInterval(repeat.current.every);
  };
  useEffect(() => stop, []);
  const press = (item: Exclude<BarKey, { modifier: string }>) => {
    onKey(item.key, { ctrl: modifiers.ctrl || !!item.ctrl, alt: modifiers.alt });
    if (modifiers.ctrl || modifiers.alt) onModifiers({ ctrl: false, alt: false });
  };
  return (
    <div className="key-bar" role="toolbar" aria-label="Extra keys">
      {KEYS.map((item) => {
        const latched = "modifier" in item && modifiers[item.modifier];
        return (
          <button
            key={item.label}
            type="button"
            tabIndex={-1}
            className={latched ? "latched" : undefined}
            aria-label={item.name || item.label}
            aria-pressed={"modifier" in item ? latched : undefined}
            onPointerDown={(event) => {
              event.preventDefault();
              if ("modifier" in item) {
                onModifiers({ ...modifiers, [item.modifier]: !modifiers[item.modifier] });
                return;
              }
              press(item);
              if (item.repeat) {
                stop();
                repeat.current.delay = setTimeout(() => {
                  repeat.current.every = setInterval(() => onKey(item.key, { ctrl: false, alt: false }), 70);
                }, 400);
              }
            }}
            onPointerUp={stop}
            onPointerCancel={stop}
            onPointerLeave={stop}
            onContextMenu={(event) => event.preventDefault()}
          >
            {item.label}
          </button>
        );
      })}
    </div>
  );
}
