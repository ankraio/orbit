# Orbit

[![Deploy on Ankra](https://platform.ankra.app/deploy-on-ankra.svg)](https://platform.ankra.app/next/deploy?repo=ankraio/orbit)

Orbit gives AI agents their own computers. Each agent is a [Hermes](https://github.com/NousResearch/hermes-agent) agent with a persistent Linux desktop, a browser, a terminal, a file manager and VS Code, and you can watch it work live, take control, hand control back, and share a view or control link with collaborators.

It is a Go API and desktop worker with a Next.js frontend, and runs locally on Docker or on any Kubernetes cluster.

![Atlas's computer open beside the chat](docs/screenshots/computer.png)

| | |
| --- | --- |
| ![The agent's browser, streamed live while you hold control](docs/screenshots/browser.png) | ![VS Code in the agent's workspace](docs/screenshots/code.png) |
| **Browser** - a real Chromium window on the agent's desktop, streamed live. Take control, then hand back. | **Code** - a full VS Code workspace on the same files the agent uses. |
| ![The workspace file manager](docs/screenshots/files.png) | ![A shell on the agent's computer](docs/screenshots/terminal.png) |
| **Files** - downloads, reports and artifacts the agent creates. | **Terminal** - a real shell on the agent's computer. |
| ![Chat with an agent](docs/screenshots/chat.png) | ![Sign in](docs/screenshots/signin.png) |
| **Chat** - give the agent a task; it works on its own computer. | **Sign in** - accounts, the workspace password, or OpenID Connect. |

## Deploy in one click

Press **Deploy on Ankra** above. Ankra opens a short wizard: sign in (or sign up), keep the default target, your free **playground** cluster, or pick a cluster you already run, give Orbit a model endpoint and key, and deploy. Orbit is live on its own HTTPS address in a few minutes. The wizard deploys [`.ankra/deploy.yaml`](.ankra/deploy.yaml), which uses the published images by digest; nothing is built in your account.

## Run locally

Requirements: Go 1.26+, Node 22.14+, Docker, Python 3.

```sh
cp .env.example .env
# Set ORBIT_ADMIN_PASSWORD to a random password of at least 16 characters.
npm --prefix frontend ci
npm --prefix frontend run build
docker build -f desktop/Dockerfile -t orbit-desktop:0.1.6 .
python3 scripts/start.py
```

Open **http://localhost:8088**. Create an account (or sign in as the administrator with an empty username and the workspace password in `.env`), create an agent, and send a message. Orbit starts its local computer before the first task. Select **Computer** to open the workspace, or use the Browser, Files, and Terminal shortcuts under chat. Persistent **Home / Browser / Code / Files / Terminal** navigation stays above every app. **Code** opens a full VS Code workspace; clicking a file opens it in Code with explicit **Back to files** and **Close editor** controls. Choosing an app sets up the computer if necessary, acquires control, and opens the app. Use **Home** to switch apps and **Hand back to agent** before sending a task. **Live screen** lets collaborators watch without acquiring control.

The local supervisor runs both services and records its PID in `.data/server.pid`. Start Docker (or OrbStack) before using the computer. Do not expose this development server directly to the internet.

A computer counts as ready only when its agent can answer: the worker's `/healthz` reports `agent` as `ready` once Hermes' gateway is running (`/health/detailed`) and the model endpoint accepts the computer's key (`GET <base>/models`). Starting a computer waits for that, a chat sent meanwhile waits up to 90 seconds, and a model call that fails with an authentication or availability error is retried once and reported as an error, never stored as the agent's reply.

Runtime 0.1.6 clears stale display locks during startup and uses an ephemeral `/tmp` mount. Existing computers restart with their original runtime credential and persistent home volume. If Docker was stopped, choose an app to reconnect and refresh its published port. Replacing a runtime container to update its image or model configuration must retain its `orbit-agent-<agent-id>` home volume.

For web research, Hermes uses `orbit-browser` to navigate the visible Chromium window and read its actual page content. Browser activity automatically opens the live Browser tab without taking human control; the chat and screen show the current action. The adapter exposes search, open, read, click, scroll and back commands through the terminal tool. Browser debugging stays on the container loopback interface.

The browser has a dedicated profile in each agent’s persistent home. Bookmarks and website sessions stay with that agent; downloads go to `workspace/Downloads`. Browser resumes its existing window when reopened. Files is a web file manager with nested folders, breadcrumbs and search. Code uses pinned code-server 4.146.0 inside the agent computer, with persistent editor settings and extensions. Its integrated terminal and file editing operate on the same workspace as Hermes. The IDE opens expanded for room to work; navigation always remains outside its frame.

## What runs

- **Go API:** same-origin reverse proxy, account and workspace-password sessions, durable bbolt storage, customer spaces, agent configuration, Ankra API adapter, chat, share grants, control leases, desktop mediation and terminal WebSockets.
- **Next.js:** real API-driven UI with customer switching, character selection, chat history, desktop takeover, xterm terminal, workspace listing, expiring invitations, revocation and light/dark themes. There are no simulated model replies or desktop windows.
- **Go desktop worker:** X11 capture through one shared ffmpeg H.264 encoder (1440×900, 25 FPS, ultrafast/zerolatency, one fragmented-MP4 fragment per frame) fanned out to every viewer over a WebSocket and decoded in the browser with WebCodecs; a new viewer starts from the cached keyframe and the encoder stops a few seconds after the last viewer leaves. Browsers without WebCodecs get the MJPEG stream at 10 FPS. The controller's pointer and keyboard go over a second WebSocket: moves are coalesced and injected through a persistent XTEST connection, keys and text through xdotool. Also a real bash PTY, native apps and the Hermes API server. No VNC and no audio.
- **Hermes:** `hermes-agent` 0.19.0 from PyPI (Nous Research's release; 0.16.0 fixed CVE-2026-53869), with `aiohttp` for its API server. It runs in the same container as the desktop with a persistent home directory. Orbit extends it only through Hermes' supported surfaces: `configure.py` writes `config.yaml` (model, toolsets, reasoning off) and installs the `orbit_browser` user plugin and the bundled skills into the agent's Hermes home; `check-hermes.py` fails the image build if a Hermes release stops honouring them. Chat tasks run on demand through its API. The cron tool can create persistent recurring checks when the user requests them; schedules run while the computer and gateway are running, with local delivery and timestamped files under `workspace/Reports`. No recurring job is created by default.

The development Docker provider is opt-in (`ORBIT_RUNTIME_MODE=docker`), runs on the host, binds each worker to loopback, and never mounts the Docker socket inside an agent. Production uses `connect` mode and Ankra-managed runtimes. One container/namespace and persistent home per agent; one organisation/playground per customer.

## Model connection

Each computer's Hermes uses the model Orbit is configured with (`OPENAI_BASE_URL`, `OPENAI_API_KEY`, `LLM_MODEL`, optional `ORBIT_MODEL_CONTEXT_LENGTH`), with optional reasoning disabled. An OpenRouter base URL is configured as Hermes' own `openrouter` provider. There is no automatic cloud fallback.

For local development, an optional **Qwen3 8B (`qwen3:8b`) through llama.cpp** runs on the host: install `llama-server`, provide the GGUF, set `ORBIT_LOCAL_MODEL=true`, `ORBIT_LOCAL_MODEL_FILE` to its path, `LLM_MODEL=qwen3:8b`, `OPENAI_BASE_URL=http://host.docker.internal:11434/v1`, and `OPENAI_API_KEY` to a private random local credential. `scripts/start.py` supervises the model on loopback port 11434, checks readiness, and writes `.data/local-model.log`. The launcher configures 65,536 context with YaRN scaling and quantized KV cache to meet Hermes' 64K minimum; long-context quality has not been evaluated. Settings and the chat composer show the selected model.

**Claude through the Claude Code wrapper does not work as Orbit's model.** Ankra's [`claude-code-openai-wrapper`](https://github.com/ankraio/ankra-charts/tree/main/claude-code-openai-wrapper) chart puts Claude Code behind an OpenAI-compatible `/v1/chat/completions`, and it looks like a drop-in endpoint, but its upstream (v2.3.0) does not support function calling: it ignores the `tools` a request offers and never answers with a tool call. Hermes does everything in Orbit through tool calls (the terminal, files and the browser), so an agent on the wrapper can only chat. To run Orbit's agents on Claude, use a provider that passes tool calls through, such as Claude on OpenRouter (`anthropic/claude-haiku-5.5` is the deploy default).

Ankra's organisation AI settings are not an exportable application credential or a Hermes-compatible inference proxy. For deployment, wire an application credential into `OPENAI_API_KEY`, its URL into `OPENAI_BASE_URL`, and a supported model into `LLM_MODEL`; in Ankra use a namespace-local Secret (SOPS-encrypted in Git). Restarting an existing Docker container does not change its environment; recreate it with its existing home volume when updating model configuration. Cluster computers are re-applied on every start and roll forward.

## Access boundaries

When sign-up is on (`ORBIT_SIGNUP=on`; it is off by default), anyone can create an account with a username and password (`POST /api/signup`) and is then signed in as a **member**. Usernames are 3 to 32 characters of `a-z 0-9 . _ -`, unique regardless of case; passwords have at least 10 characters (at most 72 bytes) and are stored only as bcrypt hashes in the `accounts` bucket. A member sees and operates only the agents their account created: listing, chat, stop, the computer (start, stream, control, terminal, files) and invitations. Code is not offered for member-owned agents (see below). Every other agent answers 404, and members never reach customer spaces, Ankra profiles, drafts or `connect`. Member agents belong to the **Orbit members** customer space, which administrators see with every other agent.

| Variable | Default | Effect |
| --- | --- | --- |
| `ORBIT_SIGNUP` | `off` | `on` lets anyone create an account; `off` closes sign-up and existing accounts can still sign in. |
| `ORBIT_MEMBER_AGENT_LIMIT` | `1` | Agents each account may own (each agent can run a computer); `0` lets accounts sign in but not create agents. |
| `ORBIT_MEMBER_COMPUTER_LIMIT` | `3` | Member-owned computers running at once across all accounts. A start beyond it answers "All demo computers are busy, try again later"; administrators' computers do not count. |
| `ORBIT_MEMBER_IDLE_MINUTES` | `20` | A member-owned computer with no chat, live screen, control or terminal activity for this long is stopped (scaled to zero; its home volume stays) and starts again when opened. `0` never stops one. |
| `ORBIT_TRUSTED_PROXY_CIDRS` | empty | Comma-separated proxies whose `X-Forwarded-For` names the client for rate limits; empty uses the connection's peer. |

Sign-in allows 20 attempts a minute per client address and 10 per username; sign-up allows 20 attempts an hour per client address (IPv6 counts per /64). Each also has a backstop of 300 a minute across all callers. A failed sign-in always answers "Incorrect username or password". Every computer receives the workspace's model key (`OPENAI_API_KEY`) and members control their computer's terminal, so with open sign-up treat that key as reachable by anyone who signs up: use a key with a spending limit, or switch sign-up off.

The administrator signs in with an empty username and the workspace password (`ORBIT_ADMIN_PASSWORD`). Sign in with Ankra is optional: OpenID Connect against the Ankra platform's Auth0 tenant (`ORBIT_OIDC_ISSUER`, `ORBIT_OIDC_CLIENT_ID`, `ORBIT_OIDC_CLIENT_SECRET`); a verified email listed in `ORBIT_ADMIN_EMAILS` or under `ORBIT_ADMIN_EMAIL_DOMAINS` receives the administrator session. Sessions last 12 hours and live in memory, so a restart signs everyone out. Customer-owned billing is not implemented.

Share links contain random 256-bit capabilities in the URL fragment; the client removes the fragment and exchanges it for an HttpOnly cookie. Only hashes are stored. Grants expire and can be revoked. Viewers cannot use chat, terminal, input, management endpoints, or another agent's data. Control grants permit arbitrary terminal execution inside that agent and therefore access to its files and in-container credentials; issue them only to trusted collaborators.

Whoever controls a computer controls what it serves, and Orbit relays what computers serve on its own origin. Every API response therefore carries `Content-Security-Policy: sandbox allow-scripts allow-forms allow-popups allow-downloads` (no `allow-same-origin`), so a page from a computer runs in an opaque origin, without Orbit's cookies or API. Files download as attachments, except PNG, JPEG, GIF and WebP images served inline with their fixed type, and the screen stream has a fixed type. code-server needs Orbit's origin (its cookie and WebSockets) and cannot run sandboxed, so Code is refused for member-owned agents, for the administrator as well; it stays available for agents an administrator created.

The API validates exact mutation Origin and WebSocket Origin, uses SameSite cookies, and checks terminal input against a 45-second control lease. Stream, terminal and IDE sessions recheck access every second. Code requires an active control lease, including HTTP assets and WebSockets; revocation or hand-back closes its connection. The code-server port binds only inside the container and is reached through the authenticated worker and Go proxy. Workspace folder listing uses a confined filesystem root. Live state and leases are process-local; deploy one Go replica. Hermes cron runs get only the terminal and file tools, never the visible desktop or browser, so they cannot collide with a person holding control.

## Security notes

Read [Access boundaries](#access-boundaries) before you open Orbit to other people. Two limits matter most today:

- Every computer receives the workspace's model key, and anyone who can use a computer's terminal can read it. With
  sign-up on, use a key with a spending limit. A per-computer model token is planned.
- **Code** serves code-server on Orbit's own origin. Only offer it on agents whose computers you trust: a person with a
  control share, or an agent following instructions from a web page, controls what that computer serves.

Docker runtime mode is for single-user local development. Report vulnerabilities as described in [SECURITY.md](SECURITY.md).

## Development

```sh
cd backend && go test -race ./...
cd ../frontend && npm run build
cd .. && node scripts/smoke.mjs
node scripts/workspace-smoke.mjs
# Optional: verify configured Hermes tool use (writes model-tool-check.txt).
node scripts/workspace-smoke.mjs --model
```

The live smoke tests need a running computer and `.env`; they create files and save a desktop JPEG under `.data/`, so run them only against a local development workspace.

`backend/cmd/orbit` is the Go service, `backend/cmd/desktop` is the Go computer worker, `frontend` is Next.js, `desktop` contains the runtime image and Hermes configuration, and `deploy/manifests` holds the Kubernetes sources for an agent computer. The top-level Dockerfile packages the Go service and Next standalone server into one non-root container.

## Default agent tools

Runtime 0.1.6 includes Ankra CLI 0.40.0, Claude Code 2.1.302, Codex CLI 0.163.0,
Node.js 22.23.3, python-pptx 1.0.2 and python-docx 1.2.0. The image build verifies
CLI versions and pins the Node and Ankra binary checksums. Claude Code and Codex
are available in Terminal and the VS Code integrated terminal. Sign in within each
agent computer; host logins are not copied into customer computers. The Codex
launcher removes Hermes's OpenRouter environment so it cannot accidentally use the
chat connection as a native OpenAI credential.

Ankra defaults to the customer's organisation and playground. `ankra login` opens
the agent's browser when authentication is needed. Bundled Ankra instructions are
installed for Hermes, Claude Code and Codex. Publishing a site uses the selected
playground's reported public domain; local file creation does not publish a site.

`orbit-create pptx outline.json deck.pptx`, `orbit-create docx outline.json report.docx`
and `orbit-create html outline.json slides.html` write real deliverables into
`workspace/Artifacts`. The outline format is documented in
[the workspace skill](desktop/skills/orbit-workspace/SKILL.md). PowerPoint and Word
files download directly from Files; all generated files can be linked from chat via
the authenticated `/api/agents/<id>/file?path=Artifacts/<filename>` endpoint.
HTML is downloaded as an attachment so user-created scripts never execute on Orbit's origin.

Monitoring uses Hermes's persistent cron scheduler. Ask the agent to create, list,
pause or remove a schedule. Background checks use read-only CLI/HTTP tools and save
reports in Files; they do not automatically send email, Slack or Orbit chat alerts.
Closing the browser tab does not stop monitoring, but stopping Docker or the agent's
computer does. No coding-assistant subscription or Ankra credentials are bundled in the image.

## Contributing and security

See [CONTRIBUTING.md](CONTRIBUTING.md). Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License

Orbit is licensed under the [Apache License 2.0](LICENSE). Copyright 2026 Ankra AB. Third-party notices are in [NOTICE](NOTICE).
