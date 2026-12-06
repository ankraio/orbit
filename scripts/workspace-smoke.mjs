// Local-only integration: --model writes model-tool-check.txt through Hermes.
import fs from "node:fs";
import { createRequire } from "node:module";
const require = createRequire(
  new URL("../frontend/package.json", import.meta.url),
);
const { WebSocket } = require("next/dist/compiled/ws");
const root = new URL("../", import.meta.url).pathname;
const cfg = Object.fromEntries(
  fs
    .readFileSync(root + "/.env", "utf8")
    .split("\n")
    .filter((l) => l && !l.startsWith("#") && l.includes("="))
    .map((l) => [l.slice(0, l.indexOf("=")), l.slice(l.indexOf("=") + 1)]),
);
let cookie = "";
async function request(path, method = "GET", body) {
  let r = await fetch(cfg.ORBIT_ORIGIN + path, {
    method,
    headers: {
      Origin: cfg.ORBIT_ORIGIN,
      Cookie: cookie,
      ...(body ? { "Content-Type": "application/json" } : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
  });
  if (r.headers.get("set-cookie"))
    cookie = r.headers.get("set-cookie").split(";")[0];
  if (!r.ok) throw Error(`${path}: ${r.status} ${await r.text()}`);
  return r;
}
await request("/api/login", "POST", { password: cfg.ORBIT_ADMIN_PASSWORD });
const agents = await (await request("/api/agents")).json();
const id = agents[0]?.id;
if (!id) throw Error("Create a local agent first");
const base = "/api/agents/" + id;
await request(base + "/start", "POST", {});
console.log("Runtime ready");
const me = await (await request("/api/me")).json();
console.log("Model:", me.model, "local:", me.modelLocal);
await request(base + "/lease", "POST", {});
// Match the UI heartbeat while a fresh IDE downloads its initial assets.
const heartbeat = setInterval(() => {
  request(base + "/lease", "POST", {}).catch(error => console.error("Lease renewal failed:", error.message));
}, 10000);
try {
  for (let attempt = 0; ; attempt++) {
    try {
      await request(base + "/ide/healthz");
      break;
    } catch (error) {
      if (attempt >= 39) throw error;
      await new Promise((resolve) => setTimeout(resolve, 500));
    }
  }
  const r = await request(base + "/ide/?folder=/home/agent/workspace");
  const html = await r.text();
  if (!html.includes("vscode-workbench-web-configuration"))
    throw Error("Missing IDE");
  if (r.headers.get("x-frame-options") !== "SAMEORIGIN")
    throw Error("IDE frame blocked");
  const script = html.match(/src="([^"]+workbench.js)"/)[1];
  const resource = await request(base + "/ide/" + script);
  if (!(await resource.text()).includes("openFile"))
    throw Error("Invalid IDE module");
  console.log(
    "Real VS Code HTML and workbench JavaScript through authenticated proxy: passed",
  );
  const ws = new WebSocket(
    cfg.ORBIT_ORIGIN.replace("http", "ws") +
      base +
      "/ide/?reconnectionToken=orbit-integration-test&reconnection=false&skipWebSocketFrames=false",
    { headers: { Cookie: cookie, Origin: cfg.ORBIT_ORIGIN } },
  );
  await new Promise((ok, fail) => {
    ws.on("open", ok);
    ws.on("error", fail);
  });
  console.log("Real VS Code WebSocket upgrade through both proxies: passed");
  ws.close();
  const files = await (await request(base + "/files")).json();
  console.log("Workspace files:", files.length);
  const folder = await request(base + "/files?path=Downloads");
  console.log("Nested folder:", folder.status);
  const invalid = await fetch(cfg.ORBIT_ORIGIN + base + "/files?path=../", {
    headers: { Cookie: cookie },
  });
  if (invalid.status !== 400) throw Error("Traversal accepted");
  console.log("Folder confinement: passed");
} finally {
  clearInterval(heartbeat);
  await request(base + "/lease", "DELETE", {});
}
if (process.argv.includes("--model")) {
  const start = Date.now();
  const marker = "ORBIT_TOOL_" + Date.now();
  const chatBody = JSON.stringify({
    message: `Use your terminal tool now. Execute the following shell command, then report its output:\nprintf '%s' '${marker}' > /home/agent/workspace/model-tool-check.txt && cat /home/agent/workspace/model-tool-check.txt\n You must actually call the terminal tool; a text-only response does not complete this task.`,
  });
  // Chat is asynchronous: POST /chat answers 202 and the lease reports progress until the reply is stored.
  await request(base + "/chat", "POST", JSON.parse(chatBody));
  let reply;
  for (;;) {
    if (Date.now() - start > 630000) throw Error("Model request timed out");
    await new Promise((resolve) => setTimeout(resolve, 2000));
    const lease = await (await request(base + "/lease")).json();
    if (lease.busy) continue;
    if (lease.chatError) throw Error("Chat failed: " + lease.chatError);
    const messages = await (await request(base + "/messages")).json();
    reply = messages[messages.length - 1];
    break;
  }
  const files = await (await request(base + "/files")).json();
  const saved = files.find((f) => f.name === "model-tool-check.txt");
  if (
    !saved ||
    saved.size !== marker.length ||
    new Date(saved.modified).getTime() < start
  ) {
    throw Error("Model replied but did not write the requested file");
  }
  console.log(
    "Verified Hermes file action from Orbit API (" +
      Math.round((Date.now() - start) / 1000) +
      "s):",
    JSON.stringify(reply),
  );
}
