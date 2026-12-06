#!/bin/sh
set -eu
PORT=3000 HOSTNAME=127.0.0.1 node server.js &
frontend_pid=$!
trap 'kill "$frontend_pid" 2>/dev/null || true' EXIT
/usr/local/bin/orbit &
backend_pid=$!
trap 'kill "$frontend_pid" "$backend_pid" 2>/dev/null || true' INT TERM
wait "$backend_pid"
