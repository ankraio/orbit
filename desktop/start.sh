#!/bin/sh
set -eu
export DISPLAY=:99
export HOME=/home/agent
export HERMES_HOME=/home/agent/.hermes
export GTK_THEME=Adwaita:dark
# The CLI refuses to trust a login file other users could read; the volume does not keep 0600 on its own.
if [ -f "$HOME/.ankra.yaml" ]; then chmod 600 "$HOME/.ankra.yaml"; fi
mkdir -p "$HOME/workspace/Artifacts" "$HOME/workspace/Reports" "$HOME/workspace/Downloads" "$HOME/.config/orbit-browser" "$HOME/workspace" "$HOME/.config/openbox" "$HOME/.config/gtk-3.0" "$HERMES_HOME"
cp /opt/orbit/openbox.xml "$HOME/.config/openbox/rc.xml"
printf '[Settings]\ngtk-theme-name=Adwaita\ngtk-application-prefer-dark-theme=1\ngtk-font-name=Sans 11\n' > "$HOME/.config/gtk-3.0/settings.ini"
# This container exclusively owns display 99. Its old process cannot survive
# a container restart, but Docker's writable layer can retain its lock/socket.
rm -f /tmp/.X99-lock /tmp/.X11-unix/X99
# Chromium singleton locks are tied to the previous container process/hostname.
rm -f "$HOME/.config/orbit-browser/SingletonLock" "$HOME/.config/orbit-browser/SingletonSocket" "$HOME/.config/orbit-browser/SingletonCookie"
# Forget the browser's saved window bounds so it always opens filling the display, not at an old size.
python3 - "$HOME/.config/orbit-browser/Default/Preferences" <<'PY'
import json, pathlib, sys
path = pathlib.Path(sys.argv[1])
try:
    preferences = json.loads(path.read_text())
except (OSError, ValueError):
    sys.exit(0)
if isinstance(preferences.get('browser'), dict) and preferences['browser'].pop('window_placement', None) is not None:
    path.write_text(json.dumps(preferences))
PY
Xvfb :99 -screen 0 1440x900x24 -nolisten tcp &
xvfb_pid=$!
attempt=0
until timeout 1 xdpyinfo >/dev/null 2>&1; do
  if ! kill -0 "$xvfb_pid" 2>/dev/null; then
    echo 'Display server exited during startup' >&2
    exit 1
  fi
  attempt=$((attempt + 1))
  if [ "$attempt" -ge 100 ]; then
    echo 'Display server did not become ready' >&2
    exit 1
  fi
  sleep .1
done
xsetroot -solid '#151519'
openbox &
mkdir -p "$HOME/.local/share/code-server/User"
if [ ! -f "$HOME/.local/share/code-server/User/settings.json" ]; then
  printf '%s\n' '{"workbench.colorTheme":"Default Dark Modern","workbench.startupEditor":"none","workbench.activityBar.location":"top","window.menuBarVisibility":"compact","editor.fontSize":14,"editor.minimap.enabled":false,"security.workspace.trust.enabled":false,"telemetry.telemetryLevel":"off"}' > "$HOME/.local/share/code-server/User/settings.json"
fi
code-server --bind-addr 127.0.0.1:8082 --auth none --disable-telemetry --disable-update-check --disable-proxy "$HOME/workspace" > "$HOME/.local/share/code-server/orbit.log" 2>&1 &
export API_SERVER_ENABLED=true
export API_SERVER_HOST=127.0.0.1
export API_SERVER_PORT=8642
export API_SERVER_KEY="$ORBIT_RUNTIME_TOKEN"
export TERMINAL_ENV=local
python /opt/orbit/configure.py
if [ -n "${OPENAI_API_KEY:-}" ]; then
  case "${OPENAI_BASE_URL:-}" in
    https://openrouter.ai/*) export OPENROUTER_API_KEY="${OPENROUTER_API_KEY:-$OPENAI_API_KEY}" ;;
  esac
  hermes gateway run &
fi
exec /usr/local/bin/orbit-desktop
