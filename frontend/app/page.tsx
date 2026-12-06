"use client";
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  FormEvent,
} from "react";
import dynamic from "next/dynamic";
import { useFullscreen } from "@/lib/fullscreen";
import {
  ArrowUp,
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  Plus,
  Search,
  Settings2,
  MessageSquarePlus,
  Square,
  Monitor,
  MessageSquare,
  TerminalSquare,
  Folder,
  Globe,
  Share2,
  X,
  Sun,
  Moon,
  LogOut,
  Hand,
  Play,
  Maximize2,
  Minimize2,
  RefreshCw,
  Copy,
  Check,
  Layers,
  Users,
  Unplug,
  ExternalLink,
  Sparkles,
  LoaderCircle,
  Link2,
  ArrowLeft,
  Home as HomeIcon,
  FileText,
  Download,
  Code2,
  PanelLeftClose,
  PanelLeftOpen,
  Menu,
} from "lucide-react";
import { Agent, Customer, Identity, Message, Lease, api, Step } from "@/lib/api";
import { MessageContent } from "@/components/message-content";
import StepTrail from "@/components/steps";
import { Character } from "@/components/character";

const ankraLoginErrors: Record<string, string> = {
  not_allowed: "This Ankra account is not an administrator of this workspace.",
  cancelled: "Sign in with Ankra was cancelled.",
  expired: "That sign-in expired. Please try again.",
  unavailable:
    "Ankra sign-in is unavailable right now. Please try again shortly.",
  failed: "Sign in with Ankra did not complete. Please try again.",
};
const Terminal = dynamic(() => import("@/components/terminal"), { ssr: false });
const LiveScreen = dynamic(() => import("@/components/live-screen"), {
  ssr: false,
});
type Modal = "create" | "share" | "connect" | "customer" | "settings" | null;
type WorkspaceFile = {
  name: string;
  directory: boolean;
  size: number;
  modified: string;
};
type Share = { id: string; role: string; expires: string; revoked: boolean };
const characters = [
  { id: "atlas", name: "Atlas", description: "Your calm, capable co-pilot." },
  {
    id: "scout",
    name: "Scout",
    description: "Curious. Quick. Up for anything.",
  },
  { id: "sage", name: "Sage", description: "A thoughtful pair of eyes." },
];
export default function Home() {
  const [me, setMe] = useState<Identity | null>(null),
    [loading, setLoading] = useState(true),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(""),
    [browserActivity, setBrowserActivity] = useState({ action: "", url: "" }),
    [agents, setAgents] = useState<Agent[]>([]),
    [customers, setCustomers] = useState<Customer[]>([]),
    [customer, setCustomer] = useState("studio"),
    [selected, setSelected] = useState(""),
    [modal, setModal] = useState<Modal>(null),
    [view, setView] = useState<"chat" | "desktop" | "spaces">("chat"),
    [computerOpen, setComputerOpen] = useState(false),
    [navCollapsed, setNavCollapsed] = useState(false),
    [navOpen, setNavOpen] = useState(false),
    [narrow, setNarrow] = useState(false),
    [messages, setMessages] = useState<Message[]>([]),
    [pendingMessage, setPendingMessage] = useState<{
      agentId: string;
      text: string;
    } | null>(null),
    // The agent whose task is running in this tab, and the steps its computer has recorded so far.
    [liveRun, setLiveRun] = useState(""),
    [liveSteps, setLiveSteps] = useState<Step[]>([]),
    [stopping, setStopping] = useState(false),
    [draft, setDraft] = useState(""),
    [query, setQuery] = useState(""),
    [lease, setLease] = useState<Lease>({
      mine: false,
      busy: false,
      until: "",
    }),
    [tab, setTab] = useState<"home" | "screen" | "terminal" | "files" | "code">(
      "home",
    ),
    [files, setFiles] = useState<WorkspaceFile[]>([]),
    [folder, setFolder] = useState(""),
    [fileQuery, setFileQuery] = useState(""),
    [codeFile, setCodeFile] = useState(""),
    [codeMounted, setCodeMounted] = useState(false),
    [shares, setShares] = useState<Share[]>([]),
    [shareURL, setShareURL] = useState(""),
    [copy, setCopy] = useState(false),
    [screenKey, setScreenKey] = useState(0),
    [screenError, setScreenError] = useState(false),
    [dark, setDark] = useState(false),
    [username, setUsername] = useState(""),
    [password, setPassword] = useState(""),
    [creatingAccount, setCreatingAccount] = useState(false),
    [signupOpen, setSignupOpen] = useState(false),
    [ankraSignIn, setAnkraSignIn] = useState(false),
    [character, setCharacter] = useState("atlas");
  const scroll = useRef<HTMLDivElement>(null);
  const a = agents.find((a) => a.id === selected);
  // A member's computer could serve its own page in Code's place, so Code opens only for administrators' agents.
  const codeAvailable = !a?.memberOwned;
  const managedComputers =
    me?.runtimeMode === "docker" || me?.runtimeMode === "kubernetes";
  const c = customers.find((c) => c.id === customer);
  const admin = me?.role === "admin";
  const member = me?.role === "member";
  // Administrators and members create agents, start their computers and invite people; invitations do not.
  const manages = admin || member;
  const canCreate =
    admin || (member && agents.length < (me?.agentLimit ?? 0));
  const visibleAgents = agents.filter(
    (x) => !admin || x.customerId === customer,
  );
  const baseTitle = useRef("");
  // A waiting hand-off shows in the tab title, so it is noticed from another tab.
  useEffect(() => {
    if (!baseTitle.current) baseTitle.current = document.title;
    document.title =
      lease.handoff && !lease.mine && a
        ? `${a.name} needs you · ${baseTitle.current}`
        : baseTitle.current;
  }, [lease.handoff, lease.mine, a]);
  const selectedRef = useRef(selected);
  selectedRef.current = selected;
  const watchedRun = useRef("");
  const inputQueue = useRef<Promise<void>>(Promise.resolve());
  const dialogRef = useRef<HTMLElement>(null);
  const codeWorkspace = useRef<HTMLDivElement>(null);
  const codeFullscreen = useFullscreen(codeWorkspace);
  const load = useCallback(async () => {
    const identity = await api<Identity>("/me");
    setMe(identity);
    if (identity.role === "admin") {
      const [aa, cc] = await Promise.all([
        api<Agent[]>("/agents"),
        api<Customer[]>("/customers"),
      ]);
      setAgents(aa);
      setCustomers(cc);
      setSelected((s) => s || aa[0]?.id || "");
      setCustomer((s) => (cc.some((c) => c.id === s) ? s : cc[0]?.id || ""));
    } else if (identity.role === "member") {
      const owned = await api<Agent[]>("/agents");
      setAgents(owned);
      setSelected((s) => s || owned[0]?.id || "");
    } else {
      const agent = await api<Agent>("/agents/" + identity.agentId);
      setAgents([agent]);
      setSelected(agent.id);
      setComputerOpen(true);
    }
  }, []);
  useEffect(() => {
    const hash = new URLSearchParams(location.hash.slice(1));
    const share = hash.get("share");
    if (share) history.replaceState(null, "", location.pathname);
    const loginError = new URLSearchParams(location.search).get("login_error");
    if (loginError) {
      history.replaceState(null, "", location.pathname);
      setError(ankraLoginErrors[loginError] ?? ankraLoginErrors.failed);
    }
    api<{ ankra: boolean; signup: boolean }>("/auth/options")
      .then((options) => {
        setAnkraSignIn(options.ankra);
        setSignupOpen(options.signup);
      })
      .catch(() => setAnkraSignIn(false));
    const saved = localStorage.getItem("orbit-theme") !== "light";
    setDark(saved);
    document.documentElement.dataset.theme = saved ? "dark" : "light";
    (async () => {
      try {
        if (share) await api("/share-session", "POST", { token: share });
        await load();
      } catch (e) {
        if (share) setError((e as Error).message);
      } finally {
        setLoading(false);
      }
    })();
  }, [load]);
  useEffect(() => {
    const query = window.matchMedia("(max-width: 900px)");
    const update = () => {
      setNarrow(query.matches);
      if (!query.matches) setNavOpen(false);
    };
    update();
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);
  useEffect(() => {
    if (!navOpen) return;
    const key = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") setNavOpen(false);
    };
    document.addEventListener("keydown", key);
    return () => document.removeEventListener("keydown", key);
  }, [navOpen]);
  useEffect(() => {
    if (!selected) return;
    let active = true;
    setMessages([]);
    setTab("home");
    setBrowserActivity({ action: "", url: "" });
    watchedRun.current = "";
    setFolder("");
    setCodeFile("");
    setCodeMounted(false);
    setFiles([]);
    setScreenError(false);
    setLease({ mine: false, busy: false, until: "" });
    api<Message[]>("/agents/" + selected + "/messages")
      .then((m) => active && setMessages(m))
      .catch((e) => active && setError(e.message));
    return () => {
      active = false;
    };
  }, [selected]);
  useEffect(() => {
    if (!selected || !me) return;
    let active = true;
    const poll = () =>
      api<Lease>("/agents/" + selected + "/lease")
        .then((l) => active && setLease(l))
        .catch(() => {});
    const observe = async () => {
      await poll();
      try {
        const observed = await api<Agent>("/agents/" + selected);
        if (active)
          setAgents((items) =>
            items.map((item) => (item.id === observed.id ? observed : item)),
          );
      } catch {}
    };
    void observe();
    const id = setInterval(observe, 5000);
    return () => {
      active = false;
      clearInterval(id);
    };
  }, [selected, me]);
  useEffect(() => {
    if (!selected || !me) return;
    let active = true;
    let polling = false;
    const observe = async () => {
      if (polling) return;
      polling = true;
      try {
        const result = await api<{
          running: boolean;
          started: string;
          activity: { app: string; action: string; url: string };
        }>(`/agents/${selected}/activity`);
        if (!active) return;
        const event = result.activity;
        setBrowserActivity(
          result.running && event.app === "browser"
            ? { action: event.action, url: event.url }
            : { action: "", url: "" },
        );
        if (event.app === "browser" && watchedRun.current !== result.started) {
          watchedRun.current = result.started;
          setComputerOpen(true);
          setTab("screen");
          setScreenError(false);
          setScreenKey((key) => key + 1);
        }
      } catch {
      } finally {
        polling = false;
      }
    };
    void observe();
    const timer = setInterval(observe, 1000);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, [selected, me]);
  useEffect(() => {
    if (!lease.mine || !selected) return;
    const id = setInterval(
      () =>
        api<Lease>("/agents/" + selected + "/lease", "POST", {})
          .then(setLease)
          .catch((e) => {
            setLease((l) => ({ ...l, mine: false }));
            setError(e.message);
          }),
      15000,
    );
    return () => clearInterval(id);
  }, [lease.mine, selected]);
  useEffect(() => {
    scroll.current?.scrollIntoView({ behavior: "smooth" });
  }, [messages, busy]);
  useEffect(() => {
    if (!modal) return;
    const previous = document.activeElement as HTMLElement | null;
    const dialog = dialogRef.current;
    const focusable = () =>
      Array.from(
        dialog?.querySelectorAll<HTMLElement>(
          "button:not(:disabled),input:not(:disabled),select:not(:disabled),textarea:not(:disabled),a[href]",
        ) || [],
      );
    focusable()
      .find((e) => e.tagName === "INPUT")
      ?.focus();
    const key = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        setModal(null);
        return;
      }
      if (e.key === "Tab") {
        const items = focusable(),
          first = items[0],
          last = items[items.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last?.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first?.focus();
        }
      }
    };
    document.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("keydown", key);
      previous?.focus();
    };
  }, [modal]);
  async function act(label: string, fn: () => Promise<void>) {
    setError("");
    setBusy(label);
    try {
      await fn();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy("");
    }
  }
  function theme() {
    const d = !dark;
    setDark(d);
    document.documentElement.dataset.theme = d ? "dark" : "light";
    localStorage.setItem("orbit-theme", d ? "dark" : "light");
  }
  function pick(agent: Agent) {
    setSelected(agent.id);
    setCustomer(agent.customerId);
    setView("chat");
    setNavOpen(false);
  }
  async function send(e: FormEvent) {
    e.preventDefault();
    if (draft.trim()) await sendText(draft);
  }
  async function sendText(text: string) {
    if (!a || busy || lease.mine || me?.role === "view") return false;
    // Asked while the user is sending, so a long task can say when it is done if they switch tabs.
    if ("Notification" in window && Notification.permission === "default")
      void Notification.requestPermission().catch(() => {});
    setDraft("");
    setPendingMessage({ agentId: a.id, text });
    await act("Thinking", async () => {
      let accepted = false;
      try {
        await ensureComputer();
        const started = await api<{ status: string; message: Message }>(
          `/agents/${a.id}/chat`,
          "POST",
          { message: text },
        );
        accepted = true;
        if (selectedRef.current === a.id)
          setMessages((ms) => [...ms, started.message]);
        setPendingMessage(null);
        setLiveRun(a.id);
        setLiveSteps([]);
        // The agent answers in the background, so a slow model never holds a request open past a proxy timeout.
        const deadline = Date.now() + 12 * 60 * 1000;
        let finished: Lease | null = null;
        while (Date.now() < deadline) {
          await new Promise((resolve) => setTimeout(resolve, 2000));
          const progress = await api<Lease>(`/agents/${a.id}/lease`);
          if (!progress.run) {
            finished = progress;
            break;
          }
          if (progress.started && selectedRef.current === a.id)
            setLiveSteps(
              await api<Step[]>(
                `/agents/${a.id}/steps?since=${encodeURIComponent(progress.started)}`,
              ).catch(() => []),
            );
        }
        const latest = await api<Message[]>(`/agents/${a.id}/messages`);
        if (selectedRef.current === a.id) {
          setMessages(latest);
          if (finished) setLease(finished);
        }
        if (finished && !finished.chatError)
          notify(
            finished.handoff ? `${a.name} needs you` : `${a.name} finished`,
            finished.handoff?.reason ||
              latest[latest.length - 1]?.content.slice(0, 140) ||
              "",
          );
        if (!finished)
          throw new Error(
            "The agent is still working. Its reply will appear here when it is ready.",
          );
        if (finished.chatError) throw new Error(finished.chatError);
      } catch (error) {
        if (!accepted && selectedRef.current === a.id) setDraft(text);
        throw error;
      } finally {
        setPendingMessage(null);
        setLiveRun("");
        setLiveSteps([]);
        setStopping(false);
      }
    });
    return true;
  }
  // A desktop notification for a task that ends while Orbit is not the visible tab.
  function notify(title: string, body: string) {
    if (
      !document.hidden ||
      !("Notification" in window) ||
      Notification.permission !== "granted"
    )
      return;
    const notification = new Notification(title, { body, icon: "/ankra-symbol.svg" });
    notification.onclick = () => {
      window.focus();
      notification.close();
    };
  }
  // Stop the running task; send() is still polling and picks up the "Stopped" reply.
  async function stopTask(agentId: string) {
    setStopping(true);
    try {
      await api(`/agents/${agentId}/stop`, "POST", {});
    } catch (error) {
      setError((error as Error).message);
      setStopping(false);
    }
  }
  async function newConversation() {
    if (!a) return;
    const agentId = a.id;
    await act("New chat", async () => {
      await api(`/agents/${agentId}/messages`, "DELETE", {});
      if (selectedRef.current === agentId) setMessages([]);
      setLease(await api<Lease>(`/agents/${agentId}/lease`));
    });
  }
  async function take() {
    if (!a) return;
    await act("Control", async () =>
      setLease(
        await api<Lease>(
          `/agents/${a.id}/lease`,
          lease.mine ? "DELETE" : "POST",
          {},
        ),
      ),
    );
  }
  // The agent asked for the user: take control and show the live screen where the step is waiting.
  async function takeOver() {
    if (!a) return;
    await act("Control", async () => {
      setLease(await api<Lease>(`/agents/${a.id}/lease`, "POST", {}));
      setTab("screen");
      setView("desktop");
    });
  }
  // Hand the computer back and tell the agent the step it asked for is done, so it continues on its own.
  async function handBackAndContinue() {
    if (!a || !lease.handoff) return;
    const reason = lease.handoff.reason;
    await act("Control", async () =>
      setLease(await api<Lease>(`/agents/${a.id}/lease`, "DELETE", {})),
    );
    setView("chat");
    await sendText(`Done: ${reason}. Please continue.`);
  }
  async function ensureComputer() {
    if (!a) throw new Error("Choose an agent first.");
    if (a.status === "ready" && (!manages || !managedComputers)) return a;
    if (!manages || !managedComputers)
      throw new Error("Ask the workspace owner to connect this computer.");
    let updated: Agent;
    if (a.status === "starting") {
      updated = await api<Agent>(`/agents/${a.id}`);
    } else {
      try {
        updated = await api<Agent>(`/agents/${a.id}/start`, "POST", {});
      } catch (error) {
        // A start already under way (from opening the agent, or another tab) answers busy: follow that one.
        updated = await api<Agent>(`/agents/${a.id}`);
        if (updated.status !== "starting") throw error;
      }
    }
    // The computer starts in the background (pulling an image and starting the agent can outlast a proxy's
    // request timeout), so follow the agent's status until it is ready or says why it is not.
    const deadline = Date.now() + 6 * 60 * 1000;
    while (updated.status === "starting" && Date.now() < deadline) {
      await new Promise((resolve) => setTimeout(resolve, 2000));
      updated = await api<Agent>(`/agents/${a.id}`);
    }
    setAgents((old) =>
      old.map((item) => (item.id === updated.id ? updated : item)),
    );
    if (updated.status === "error")
      throw new Error(updated.error || "The computer could not start.");
    if (updated.status !== "ready")
      throw new Error("The computer is still starting. Try again in a moment.");
    setScreenError(false);
    return updated;
  }
  async function browseFiles(path = "") {
    if (!a) return;
    const agentId = a.id;
    const entries = await api<WorkspaceFile[]>(
      `/agents/${agentId}/files?path=${encodeURIComponent(path)}`,
    );
    if (selectedRef.current !== agentId) return;
    setFiles(
      entries.sort(
        (a, b) =>
          Number(b.directory) - Number(a.directory) ||
          a.name.localeCompare(b.name),
      ),
    );
    setFolder(path);
    setFileQuery("");
    setTab("files");
  }
  async function openFile(path: string) {
    await launchApp("code", path);
  }
  function codeURL() {
    const params = new URLSearchParams({ folder: "/home/agent/workspace" });
    if (codeFile)
      params.set(
        "payload",
        JSON.stringify([
          [
            "openFile",
            `vscode-remote://${location.host}/home/agent/workspace/${codeFile.split("/").map(encodeURIComponent).join("/")}`,
          ],
        ]),
      );
    return `/api/agents/${a?.id}/ide/?${params}`;
  }
  async function launchApp(
    app: "browser" | "files" | "code" | "terminal",
    file = "",
  ) {
    if (!a || me?.role === "view") return;
    const agentId = a.id;
    setComputerOpen(true);
    await act(
      a.status === "ready" ? "Opening app" : "Setting up workspace",
      async () => {
        await ensureComputer();
        const control = await api<Lease>(
          `/agents/${agentId}/lease`,
          "POST",
          {},
        );
        if (selectedRef.current !== agentId) {
          await api(`/agents/${agentId}/lease`, "DELETE", {});
          return;
        }
        setLease(control);
        if (app === "terminal") {
          setTab("terminal");
        } else if (app === "files") {
          await browseFiles(folder);
        } else if (app === "code") {
          // X11 is ready before code-server on a freshly created computer.
          for (let attempt = 0; ; attempt++) {
            try {
              await api(`/agents/${agentId}/ide/healthz`);
              break;
            } catch {
              if (attempt >= 39)
                throw new Error(
                  "Code is still starting. Choose Code again in a moment.",
                );
              await new Promise((resolve) => setTimeout(resolve, 500));
            }
          }
          if (selectedRef.current !== agentId) return;
          if (file) setCodeFile(file);
          setCodeMounted(true);
          setTab("code");
          setView("desktop");
        } else {
          await inputQueue.current;
          await api(`/agents/${agentId}/input`, "POST", {
            type: "launch",
            app,
          });
          if (selectedRef.current !== agentId) return;
          setScreenError(false);
          setScreenKey((k) => k + 1);
          setTab("screen");
        }
      },
    );
  }
  async function share() {
    setModal("share");
    setShareURL("");
    if (a)
      try {
        setShares(await api(`/agents/${a.id}/shares`));
      } catch (e) {
        setError((e as Error).message);
      }
  }
  function close() {
    setModal(null);
    setShareURL("");
  }
  const button = (
    icon: React.ReactNode,
    title: string,
    click: () => void,
    cls = "",
  ) => (
    <button
      className={`icon ${cls}`}
      title={title}
      aria-label={title}
      onClick={click}
    >
      {icon}
    </button>
  );
  function desktop() {
    return (
      <section className={`computer ${view === "desktop" ? "expanded" : ""}`}>
        <div className="computer-heading">
          <div>
            {button(
              <ArrowLeft size={18} />,
              "Back to chat",
              () => {
                setComputerOpen(false);
                setView("chat");
              },
              "computer-back",
            )}
            <Monitor size={16} />
            <strong>{a?.name}’s computer</strong>
            <span className="badge">
              {a?.status === "ready" ? "Connected" : "Not connected"}
            </span>
          </div>
          <div>
            {button(
              <X size={16} />,
              "Close computer",
              () => {
                setComputerOpen(false);
                setView("chat");
              },
              "computer-close",
            )}
            {button(<RefreshCw size={15} />, "Reconnect stream", () => {
              setScreenKey((k) => k + 1);
              setScreenError(false);
            })}
            {button(
              view === "desktop" ? (
                <Minimize2 size={15} />
              ) : (
                <Maximize2 size={15} />
              ),
              view === "desktop" ? "Back to chat" : "Expand computer",
              () => setView(view === "desktop" ? "chat" : "desktop"),
              "computer-expand",
            )}
          </div>
        </div>
        <nav className="computer-tabs" aria-label="Workspace apps">
          <button
            className={tab === "home" ? "active" : ""}
            onClick={() => setTab("home")}
          >
            <HomeIcon size={16} /> Home
          </button>
          {(
            [
              ["browser", "Browser", Globe, "screen"],
              ["code", "Code", Code2, "code"],
              ["files", "Files", Folder, "files"],
              ["terminal", "Terminal", TerminalSquare, "terminal"],
            ] as const
          )
            .filter(([id]) => id !== "code" || codeAvailable)
            .map(([id, label, Icon, activeTab]) => (
            <button
              key={id}
              className={tab === activeTab ? "active" : ""}
              disabled={!!busy || lease.busy || me?.role === "view"}
              onClick={() => launchApp(id)}
            >
              <Icon size={16} /> {label}
            </button>
          ))}
          {me?.role === "view" && (
            <button
              onClick={() => setTab("screen")}
              disabled={a?.status !== "ready"}
            >
              <Monitor size={16} /> Live screen
            </button>
          )}
        </nav>
        <div className="screen-wrap">
          {tab === "home" || a?.status !== "ready" ? (
            <div className="workspace-home">
              <div className="workspace-welcome">
                <Character kind={a?.character} large />
                <span className="eyebrow">PRIVATE WORKSPACE</span>
                <h3>Make yourself at home.</h3>
                <p>Your browser, files, and tools. Shared with {a?.name}.</p>
              </div>
              <div className="workspace-apps">
                {[
                  {
                    id: "browser" as const,
                    icon: <Globe />,
                    name: "Browser",
                    description: "Explore, sign in, make it yours",
                    color: "blue",
                  },
                  {
                    id: "files" as const,
                    icon: <Folder />,
                    name: "Files",
                    description: "Your downloads and projects",
                    color: "amber",
                  },
                  {
                    id: "code" as const,
                    icon: <Code2 />,
                    name: "Code",
                    description: "Your full VS Code workspace",
                    color: "violet",
                  },
                  {
                    id: "terminal" as const,
                    icon: <TerminalSquare />,
                    name: "Terminal",
                    description: "Build and run projects",
                    color: "ink",
                  },
                ]
                  .filter((app) => app.id !== "code" || codeAvailable)
                  .map((app) => (
                  <button
                    className="workspace-app"
                    key={app.id}
                    onClick={() => launchApp(app.id)}
                    disabled={!!busy || lease.busy || me?.role === "view"}
                  >
                    <span className={`app-tile ${app.color}`}>{app.icon}</span>
                    <strong>{app.name}</strong>
                    <small>{app.description}</small>
                  </button>
                ))}
              </div>
              {busy ? (
                <div className="workspace-tip">
                  <LoaderCircle size={16} className="spin" />
                  {busy}…
                </div>
              ) : (
                <p className="workspace-tip">
                  {me?.role === "view"
                    ? "You have a viewing invitation. Open Live screen to follow along."
                    : a?.status === "ready"
                      ? "Choose an app to start. Your files and browser stay here between visits."
                      : "Choose an app. We’ll set up your private computer for you."}
                </p>
              )}
              {a?.status !== "ready" && admin && !managedComputers && (
                <button className="primary" onClick={() => setModal("connect")}>
                  Connect computer
                </button>
              )}
              {a?.status === "ready" && (
                <button
                  className="workspace-resume"
                  onClick={() => setTab("screen")}
                >
                  <Monitor size={15} /> See what’s on the computer{" "}
                  <ArrowUpRight size={14} />
                </button>
              )}
            </div>
          ) : tab === "files" ? (
            <div className="workspace-files">
              <div className="files-heading">
                <div>
                  <span className="eyebrow">YOUR WORKSPACE</span>
                  <h3>Everything in its place.</h3>
                  <p>Open a file in Code. Your agent works here too.</p>
                </div>
                {button(
                  <RefreshCw size={16} />,
                  "Refresh files",
                  () => void act("Refreshing files", () => browseFiles(folder)),
                )}
              </div>
              <div className="file-toolbar">
                <nav aria-label="Folder path">
                  <button
                    onClick={() =>
                      void act("Opening folder", () => browseFiles(""))
                    }
                  >
                    <HomeIcon size={15} /> Workspace
                  </button>
                  {folder
                    .split("/")
                    .filter(Boolean)
                    .map((part, i, parts) => (
                      <span key={i}>
                        <ChevronRight size={14} />
                        <button
                          onClick={() =>
                            void act("Opening folder", () =>
                              browseFiles(parts.slice(0, i + 1).join("/")),
                            )
                          }
                        >
                          {part}
                        </button>
                      </span>
                    ))}
                </nav>
                <label className="file-search">
                  <Search size={15} />
                  <input
                    aria-label="Find a file"
                    placeholder="Find a file…"
                    value={fileQuery}
                    onChange={(e) => setFileQuery(e.target.value)}
                  />
                </label>
              </div>
              <div className="file-list">
                {folder && (
                  <button
                    className="file-row"
                    onClick={() =>
                      void act("Opening folder", () =>
                        browseFiles(folder.split("/").slice(0, -1).join("/")),
                      )
                    }
                  >
                    <ArrowLeft size={18} />
                    <strong>Back to parent folder</strong>
                  </button>
                )}
                {files
                  .filter((f) =>
                    f.name.toLowerCase().includes(fileQuery.toLowerCase()),
                  )
                  .map((f) => (
                    <button
                      key={f.name}
                      className="file-row"
                      disabled={
                        !f.directory &&
                        me?.role === "view" &&
                        !/\.(pptx|docx|pdf|zip|png|jpe?g|xlsx)$/i.test(f.name)
                      }
                      onClick={() => {
                        const path = [folder, f.name].filter(Boolean).join("/");
                        if (f.directory)
                          void act("Opening folder", () => browseFiles(path));
                        else if (
                          !codeAvailable ||
                          /\.(pptx|docx|pdf|zip|png|jpe?g|xlsx)$/i.test(f.name)
                        )
                          window.location.assign(
                            `/api/agents/${a.id}/file?path=${encodeURIComponent(path)}`,
                          );
                        else void openFile(path);
                      }}
                    >
                      <span
                        className={`file-symbol ${f.directory ? "is-folder" : ""}`}
                      >
                        {f.directory ? (
                          <Folder size={20} />
                        ) : (
                          <FileText size={20} />
                        )}
                      </span>
                      <strong>{f.name}</strong>
                      <small>
                        {f.directory
                          ? "Folder"
                          : f.size < 1024
                            ? `${f.size} B`
                            : `${Math.ceil(f.size / 1024)} KB`}
                      </small>
                      {!codeAvailable ||
                      /\.(pptx|docx|pdf|zip|png|jpe?g|xlsx)$/i.test(f.name) ? (
                        <Download size={16} />
                      ) : (
                        <ChevronRight size={16} />
                      )}
                    </button>
                  ))}
                {!files.length && (
                  <div className="files-empty">
                    <Folder size={32} />
                    <h4>A little room to create.</h4>
                    <p>
                      {codeAvailable
                        ? "Ask your agent to make something, or start a project in Code."
                        : "Ask your agent to make something."}
                    </p>
                    {codeAvailable && (
                      <button
                        className="secondary"
                        onClick={() => launchApp("code")}
                      >
                        Open Code <ArrowUpRight size={14} />
                      </button>
                    )}
                  </div>
                )}
                {!!files.length &&
                  !files.some((f) =>
                    f.name.toLowerCase().includes(fileQuery.toLowerCase()),
                  ) && (
                    <p className="files-empty">No files match “{fileQuery}”.</p>
                  )}
              </div>
              <div className="files-footer">
                {files.length} items <span>Saved on {a.name}’s computer</span>
              </div>
            </div>
          ) : tab === "code" ? null : tab === "terminal" ? (
            lease.mine ? (
              <Terminal agentId={a.id} />
            ) : (
              <div className="computer-empty">
                <Hand />
                <p>Choose Terminal to resume your session.</p>
              </div>
            )
          ) : screenError ? (
            <div className="computer-empty">
              <Unplug />
              <h3>The computer isn’t responding.</h3>
              <button
                onClick={() => {
                  setScreenError(false);
                  setScreenKey((k) => k + 1);
                }}
                className="secondary"
              >
                Reconnect
              </button>
            </div>
          ) : (
            <LiveScreen
              key={`${a.id}-${screenKey}`}
              agentId={a.id}
              name={a.name}
              controlling={lease.mine}
              onUnavailable={() => setScreenError(true)}
              onError={setError}
            >
              {lease.mine ? (
                <div className="live-control-banner" role="status">
                  <Hand size={14} />
                  <span>
                    You’re in control. {a.name} is paused and not watching.
                  </span>
                  {lease.handoff ? (
                    <button
                      className="primary"
                      onClick={handBackAndContinue}
                      disabled={!!busy}
                    >
                      Done, hand back
                    </button>
                  ) : (
                    <button onClick={take} disabled={!!busy}>
                      Hand back
                    </button>
                  )}
                </div>
              ) : (
                lease.handoff &&
                me?.role !== "view" && (
                  <div className="live-handoff" role="status">
                    <Hand size={18} />
                    <strong>{a.name} needs you</strong>
                    <span>{lease.handoff.reason}</span>
                    <button className="primary" onClick={takeOver}>
                      Take over
                    </button>
                  </div>
                )
              )}
              <div className="live-badge">
                <span className="dot" />
                {browserActivity.action || "Live computer"}
                {browserActivity.url && (
                  <span className="live-location">{browserActivity.url}</span>
                )}
              </div>
            </LiveScreen>
          )}
          {codeMounted && a && a.status === "ready" && (
            <div
              ref={codeWorkspace}
              className={`code-workspace ${codeFullscreen.cover ? "cover-window" : ""}`}
              style={{ display: tab === "code" ? "flex" : "none" }}
            >
              <div className="code-toolbar">
                <button
                  onClick={() =>
                    void act("Opening files", () => browseFiles(folder))
                  }
                >
                  <ArrowLeft size={15} /> Back to files
                </button>
                <span>
                  <Code2 size={15} />
                  {codeFile || "Workspace"}
                </span>
                <button
                  aria-label={
                    codeFullscreen.active ? "Exit full screen" : "Full screen"
                  }
                  title={
                    codeFullscreen.active ? "Exit full screen" : "Full screen"
                  }
                  onClick={codeFullscreen.toggle}
                >
                  {codeFullscreen.active ? (
                    <Minimize2 size={16} />
                  ) : (
                    <Maximize2 size={16} />
                  )}
                </button>
                <button
                  aria-label="Close editor"
                  title="Close editor"
                  onClick={() => {
                    codeFullscreen.exit();
                    if (document.fullscreenElement) void document.exitFullscreen();
                    setTab("home");
                  }}
                >
                  <X size={16} />
                </button>
              </div>
              {lease.mine ? (
                <iframe
                  key={`${a.id}-${codeFile}`}
                  className="code-frame"
                  title="VS Code workspace"
                  src={codeURL()}
                  allow="clipboard-read; clipboard-write"
                />
              ) : (
                <div className="computer-empty">
                  <Code2 />
                  <h3>Your code is right here.</h3>
                  <p>Take control to continue editing.</p>
                  <button
                    className="primary"
                    onClick={() => launchApp("code", codeFile)}
                  >
                    Resume Code
                  </button>
                </div>
              )}
            </div>
          )}
        </div>
        <div className="computer-dock">
          <div className="dock-apps">
            <button
              className={tab === "home" ? "dock-launch active" : "dock-launch"}
              onClick={() => setTab("home")}
              title="Workspace home"
            >
              <HomeIcon size={18} />
              <span>Home</span>
            </button>
            <button
              className="dock-launch"
              disabled={!!busy || lease.busy || me?.role === "view"}
              onClick={() => launchApp("browser")}
              title="Open your browser"
            >
              <Globe size={18} />
              <span>Browser</span>
            </button>
            {codeAvailable && (
              <button
                className="dock-launch"
                disabled={!!busy || lease.busy || me?.role === "view"}
                onClick={() => launchApp("code")}
                title="Open Code"
              >
                <Code2 size={18} />
                <span>Code</span>
              </button>
            )}
            <button
              className="dock-launch"
              disabled={!!busy || lease.busy || me?.role === "view"}
              onClick={() => launchApp("files")}
              title="Open your files"
            >
              <Folder size={18} />
              <span>Files</span>
            </button>
          </div>
          <span className="spacer" />
          {me?.role !== "view" && (
            <button
              className={lease.mine ? "primary" : "secondary"}
              disabled={a?.status !== "ready" || !!busy}
              onClick={take}
            >
              <Hand size={14} />
              {lease.mine ? "Hand back to agent" : "Use computer"}
            </button>
          )}
        </div>
      </section>
    );
  }
  if (loading)
    return (
      <div className="loading">
        <LoaderCircle className="spin" />
        <span>Opening Orbit…</span>
      </div>
    );
  if (!me)
    return (
      <main className="login">
        <div className="login-brand">
          <img src="/ankra-symbol.svg" alt="Ankra" />
          <span>
            Orbit <small>by Ankra</small>
          </span>
        </div>
        <div className="login-art">
          <Character kind="scout" large />
          <Character kind="atlas" large />
          <Character kind="sage" large />
        </div>
        <h1>A little more possible.</h1>
        <p>Your agents. Their computers. One place to get things done.</p>
        {ankraSignIn && !creatingAccount && (
          <>
            <a className="primary ankra-sign-in" href="/api/auth/ankra">
              <img src="/ankra-symbol.svg" alt="" />
              Sign in with Ankra
            </a>
            <div className="login-divider">or use your username</div>
          </>
        )}
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void act(
              creatingAccount ? "Creating account" : "Signing in",
              async () => {
                await api(creatingAccount ? "/signup" : "/login", "POST", {
                  username,
                  password,
                });
                await load();
                setPassword("");
              },
            );
          }}
        >
          <label htmlFor="username">Username</label>
          <input
            id="username"
            autoComplete="username"
            autoCapitalize="none"
            spellCheck={false}
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            placeholder={
              creatingAccount
                ? "3 to 32 letters, digits, dots or dashes"
                : "Your username"
            }
            minLength={creatingAccount ? 3 : undefined}
            maxLength={32}
            required={creatingAccount}
          />
          <label htmlFor="password">Password</label>
          <input
            id="password"
            type="password"
            autoComplete={creatingAccount ? "new-password" : "current-password"}
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder={
              creatingAccount ? "At least 10 characters" : "Your password"
            }
            minLength={creatingAccount ? 10 : undefined}
            required
          />
          <button className="primary" disabled={!!busy}>
            {creatingAccount ? "Create account" : "Open your workspace"}{" "}
            <ArrowUpRight size={16} />
          </button>
          {!creatingAccount && (
            <span className="login-hint">
              Leave the username empty to use the workspace password.
            </span>
          )}
        </form>
        {signupOpen && (
          <button
            type="button"
            className="login-switch"
            onClick={() => {
              setCreatingAccount(!creatingAccount);
              setError("");
            }}
          >
            {creatingAccount
              ? "Already have an account? Sign in"
              : "New here? Create an account"}
          </button>
        )}
        {error && (
          <div className="error" role="alert">
            {error}
          </div>
        )}
        <small>A computer for every agent. A place for every idea.</small>
      </main>
    );
  return (
    <div
      className={`shell ${navCollapsed && !narrow ? "nav-collapsed" : ""} ${navOpen ? "nav-open" : ""}`}
    >
      <button
        className="nav-scrim"
        aria-label="Close navigation"
        tabIndex={-1}
        onClick={() => setNavOpen(false)}
      />
      <aside className="sidebar" id="orbit-navigation">
        <a className="brand" href="/" aria-label="Orbit by Ankra">
          <img src="/ankra-symbol.svg" alt="" />
          <span>
            Orbit<small>by ankra</small>
          </span>
        </a>
        {admin ? (
          <div className="space-switch">
            <span className="space-icon">{c?.name.charAt(0) || "A"}</span>
            <select
              aria-label="Customer space"
              value={customer}
              onChange={(e) => {
                setCustomer(e.target.value);
                const first = agents.find(
                  (a) => a.customerId === e.target.value,
                );
                setSelected(first?.id || "");
                setView("chat");
                setNavOpen(false);
              }}
            >
              {customers.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
            <ChevronDown size={13} />
          </div>
        ) : member ? (
          <div className="space-switch">
            <HomeIcon size={16} />
            Your workspace
          </div>
        ) : (
          <div className="space-switch">
            <Share2 size={16} />
            Shared workspace
          </div>
        )}
        {canCreate && (
          <button
            className="new-agent"
            onClick={() => {
              setCharacter("atlas");
              setModal("create");
              setNavOpen(false);
            }}
          >
            <Plus size={16} />
            New agent <kbd>＋</kbd>
          </button>
        )}
        <div className="side-label">
          Agents{" "}
          <span>{visibleAgents.length}</span>
        </div>
        <div className="search">
          <Search size={14} />
          <input
            aria-label="Search agents"
            placeholder="Find an agent…"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>
        <nav className="agents">
          {visibleAgents
            .filter((x) => x.name.toLowerCase().includes(query.toLowerCase()))
            .map((agent) => (
              <button
                title={agent.name}
                key={agent.id}
                className={`agent-row ${a?.id === agent.id && view !== "spaces" ? "selected" : ""}`}
                onClick={() => pick(agent)}
              >
                <Character kind={agent.character} />
                <span>
                  <strong>{agent.name}</strong>
                  <small>
                    {agent.status === "ready"
                      ? "Online"
                      : agent.status === "starting"
                        ? "Waking up…"
                        : agent.status === "stopped"
                          ? "Asleep"
                          : "Ready to set up"}
                  </small>
                </span>
                {agent.status === "ready" && <span className="dot" />}
              </button>
            ))}
          {visibleAgents.length === 0 && (
            <p className="side-empty">
              Your next teammate
              <br />
              starts here.
            </p>
          )}
        </nav>
        <div className="side-bottom">
          {admin && (
            <>
              <button
                className={view === "spaces" ? "active" : ""}
                onClick={() => {
                  setView("spaces");
                  setNavOpen(false);
                }}
              >
                <Users size={16} />
                Customer spaces
              </button>
              <button
                onClick={() => {
                  setModal("settings");
                  setNavOpen(false);
                }}
              >
                <Settings2 size={16} />
                Connections
              </button>
            </>
          )}
          <button onClick={theme}>
            {dark ? <Sun size={16} /> : <Moon size={16} />}{" "}
            {dark ? "Light appearance" : "Dark appearance"}
          </button>
          <div className="account">
            <div className="human">
              {admin
                ? "A"
                : member
                  ? (me.username || "M").charAt(0).toUpperCase()
                  : "G"}
            </div>
            <span>
              {admin
                ? me.email || "Studio workspace"
                : member
                  ? me.username
                  : "Guest session"}
              <small>
                {admin
                  ? "Administrator"
                  : member
                    ? "Member"
                    : me.role === "view"
                      ? "View only"
                      : "Can control"}
              </small>
            </span>
            {button(<LogOut size={15} />, "Sign out", () =>
              act("Signing out", async () => {
                await api("/logout", "POST", {});
                setMe(null);
                setAgents([]);
                setCustomers([]);
                setSelected("");
                setMessages([]);
              }),
            )}
          </div>
        </div>
      </aside>
      <main className="main">
        <header className="topbar">
          <button
            className="icon nav-toggle"
            aria-label={
              narrow
                ? navOpen
                  ? "Close navigation"
                  : "Open navigation"
                : navCollapsed
                  ? "Expand sidebar"
                  : "Collapse sidebar"
            }
            aria-controls="orbit-navigation"
            aria-expanded={narrow ? navOpen : !navCollapsed}
            onClick={() =>
              narrow ? setNavOpen(!navOpen) : setNavCollapsed(!navCollapsed)
            }
          >
            {narrow ? (
              <Menu size={20} />
            ) : navCollapsed ? (
              <PanelLeftOpen size={19} />
            ) : (
              <PanelLeftClose size={19} />
            )}
          </button>
          <div className="conversation-title">
            {a && view !== "spaces" && <Character kind={a.character} />}
            <span>
              {view === "spaces" ? "Customer spaces" : a?.name || "Orbit"}
              <small>
                {a && view !== "spaces"
                  ? busy === "Thinking"
                    ? "Working on your task"
                    : "Your AI teammate"
                  : "Your workspace"}
              </small>
            </span>
          </div>
          <div className="header-right">
            {a &&
              view !== "spaces" &&
              me?.role !== "view" &&
              messages.length > 0 && (
                <button
                  className="new-chat"
                  aria-label="New chat"
                  title="New chat (the current one is kept in the archive)"
                  disabled={!!busy || lease.busy}
                  onClick={newConversation}
                >
                  <MessageSquarePlus size={17} />
                  <span>New chat</span>
                </button>
              )}
            {a && view !== "spaces" && (
              <button
                className={`computer-toggle ${computerOpen || view === "desktop" ? "active" : ""}`}
                aria-label="Computer"
                onClick={() => {
                  setComputerOpen(!computerOpen);
                  if (view === "desktop") setView("chat");
                }}
              >
                <Monitor size={17} />
                <span>Computer</span>
                {a.status === "ready" && <span className="dot" />}
              </button>
            )}
            {a && view !== "spaces" && manages && (
              <button
                className="icon"
                aria-label="Share computer"
                title="Share computer"
                onClick={share}
              >
                <Share2 size={17} />
              </button>
            )}
          </div>
        </header>
        {error && (
          <div className="page-error" role="alert">
            <span>{error}</span>
            {button(<X size={15} />, "Dismiss error", () => setError(""))}
          </div>
        )}
        {view === "spaces" ? (
          <section className="spaces-page">
            <div className="page-title">
              <div>
                <span className="eyebrow">ROOM TO GROW</span>
                <h1>A space for every customer.</h1>
                <p>
                  Separate agents, separate playgrounds. Everything in its
                  place.
                </p>
              </div>
              <button className="primary" onClick={() => setModal("customer")}>
                <Plus size={16} />
                Add customer
              </button>
            </div>
            <div className="spaces-list">
              {customers.map((c) => (
                <div className="customer-card" key={c.id}>
                  <div className="space-icon">{c.name.charAt(0)}</div>
                  <div>
                    <h2>{c.name}</h2>
                    <p>
                      {agents.filter((a) => a.customerId === c.id).length}{" "}
                      agents ·{" "}
                      {c.clusterId
                        ? "Ankra playground linked"
                        : c.orgId
                          ? "Organisation connected"
                          : "Local workspace"}
                    </p>
                  </div>
                  <span className="spacer" />
                  {c.orgId && !c.clusterId && (
                    <button
                      className="secondary"
                      disabled={!!busy}
                      onClick={() =>
                        act("Creating playground", async () => {
                          await api(
                            `/customers/${c.id}/playground`,
                            "POST",
                            {},
                          );
                          await load();
                        })
                      }
                    >
                      Create playground
                    </button>
                  )}
                  <button
                    className="icon"
                    aria-label={`Open ${c.name}`}
                    onClick={() => {
                      setCustomer(c.id);
                      setSelected(
                        agents.find((a) => a.customerId === c.id)?.id || "",
                      );
                      setView("chat");
                    }}
                  >
                    <ArrowUpRight size={18} />
                  </button>
                </div>
              ))}
            </div>
            <p className="footnote">
              Each connected customer gets a dedicated Ankra organisation and
              playground.
            </p>
          </section>
        ) : !a ? (
          <section className="welcome">
            <div className="friend-group">
              <Character kind="scout" large />
              <Character kind="atlas" large />
              <Character kind="sage" large />
            </div>
            <span className="eyebrow">
              A LITTLE HELP. A LOT OF POSSIBILITY.
            </span>
            <h1>
              Your next great idea
              <br />
              could use a teammate.
            </h1>
            <p>
              Create an agent, give it a computer,
              <br />
              and see what you can make together.
            </p>
            {canCreate && (
              <button className="primary" onClick={() => setModal("create")}>
                <Plus size={16} />
                Meet your first agent
              </button>
            )}
            <div className="welcome-notes">
              <span>
                <MessageSquare size={15} />
                Talk naturally
              </span>
              <span>
                <Monitor size={15} />
                Work side by side
              </span>
              <span>
                <Share2 size={15} />
                Invite someone in
              </span>
            </div>
          </section>
        ) : (
          <>
            <div
              className={`work-area ${view === "desktop" ? "desktop-only" : computerOpen ? "with-computer" : "chat-only"}`}
            >
              {view === "chat" && (
                <section
                  className={`chat ${messages.length === 0 ? "empty-chat" : "has-messages"}`}
                >
                  <div className="messages">
                    {messages.length === 0 ? (
                      <div className="chat-welcome">
                        <Character kind={a.character} large />
                        <h2>What’s on your mind?</h2>
                        <p>
                          I’m {a.name}. Let’s turn an idea into something real.
                        </p>
                      </div>
                    ) : (
                      messages.map((m, i) => (
                        <div key={i} className={`message ${m.role}`}>
                          {m.role === "assistant" && (
                            <Character kind={a.character} />
                          )}
                          <div>
                            <small>
                              {m.role === "assistant" ? a.name : "You"}
                            </small>
                            {m.role === "assistant" ? (
                              <MessageContent content={m.content} />
                            ) : (
                              <p>{m.content}</p>
                            )}
                            {m.role === "assistant" && m.steps?.length ? (
                              <StepTrail agentId={a.id} steps={m.steps} />
                            ) : null}
                          </div>
                        </div>
                      ))
                    )}
                    {pendingMessage?.agentId === a.id && (
                      <div className="message user">
                        <div>
                          <p>{pendingMessage.text}</p>
                        </div>
                      </div>
                    )}
                    {busy === "Thinking" &&
                      (pendingMessage?.agentId === a.id ||
                        liveRun === a.id) && (
                        <div
                          className="thinking"
                          role="status"
                          title={browserActivity.url}
                        >
                          <Character kind={a.character} />
                          <div>
                            <span>
                              {browserActivity.action || `${a.name} is on it`}{" "}
                              <i />
                              <i />
                              <i />
                            </span>
                            {liveRun === a.id && (
                              <StepTrail agentId={a.id} steps={liveSteps} live />
                            )}
                            {liveRun === a.id && me.role !== "view" && (
                              <button
                                type="button"
                                className="stop-task"
                                disabled={stopping}
                                onClick={() => void stopTask(a.id)}
                              >
                                <Square size={11} />
                                {stopping ? "Stopping…" : "Stop"}
                              </button>
                            )}
                          </div>
                        </div>
                      )}
                    <div ref={scroll} />
                  </div>
                  {lease.handoff && !lease.mine && !busy && (
                    <div className="handoff-request" role="status">
                      <Hand size={16} />
                      <div>
                        <strong>{a.name} needs you</strong>
                        <span>{lease.handoff.reason}</span>
                      </div>
                      {me.role !== "view" && (
                        <button className="primary" onClick={takeOver}>
                          Take over
                        </button>
                      )}
                    </div>
                  )}
                  <form className="composer" onSubmit={send}>
                    <textarea
                      aria-label={`Message ${a.name}`}
                      placeholder={`Ask ${a.name} anything…`}
                      value={draft}
                      onChange={(e) => setDraft(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" && !e.shiftKey) {
                          e.preventDefault();
                          if (draft.trim() && !busy && !lease.mine)
                            void send(e);
                        }
                      }}
                    />
                    <div>
                      <span>
                        <Sparkles size={13} />
                        {me.modelLocal
                          ? `${me.model} · Local`
                          : me.model || "Hermes agent"}
                      </span>
                      <button
                        aria-label="Send message"
                        disabled={
                          !draft.trim() ||
                          !!busy ||
                          lease.mine ||
                          me.role === "view"
                        }
                        type="submit"
                      >
                        <ArrowUp size={17} />
                      </button>
                    </div>
                  </form>
                  {lease.mine ? (
                    <button
                      className="handoff-hint"
                      onClick={take}
                      disabled={!!busy}
                    >
                      <Hand size={14} /> Hand back to {a.name} to send a task{" "}
                      <ArrowUpRight size={13} />
                    </button>
                  ) : (
                    <p className="composer-hint">
                      A little intelligence. A computer of its own.
                    </p>
                  )}
                  {messages.length === 0 && (
                    <div className="suggestions">
                      {[
                        "Research an idea",
                        "Build something",
                        "Organise my files",
                      ].map((t) => (
                        <button
                          key={t}
                          onClick={() => {
                            setDraft(t);
                            document
                              .querySelector<HTMLTextAreaElement>(
                                ".composer textarea",
                              )
                              ?.focus();
                          }}
                        >
                          <Sparkles size={14} />
                          {t}
                        </button>
                      ))}
                    </div>
                  )}
                  <div className="chat-tools">
                    <button
                      disabled={!!busy || me.role === "view"}
                      onClick={() => launchApp("browser")}
                    >
                      <Globe size={15} /> Open browser
                    </button>
                    <button
                      disabled={!!busy || me.role === "view"}
                      onClick={() => launchApp("files")}
                    >
                      <Folder size={15} /> Files
                    </button>
                    <button
                      disabled={!!busy || me.role === "view"}
                      onClick={() => launchApp("terminal")}
                    >
                      <TerminalSquare size={15} /> Terminal
                    </button>
                  </div>
                </section>
              )}
              {(computerOpen || view === "desktop") && desktop()}
            </div>
          </>
        )}
      </main>
      {modal && (
        <div
          className="modal-backdrop"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) close();
          }}
        >
          <section
            ref={dialogRef}
            className="modal"
            role="dialog"
            aria-modal="true"
            aria-labelledby="modal-title"
          >
            <button
              className="modal-close icon"
              aria-label="Close dialog"
              onClick={close}
            >
              <X size={19} />
            </button>
            {modal === "create" ? (
              <>
                <span className="eyebrow">MEET YOUR NEXT TEAMMATE</span>
                <h2 id="modal-title">Meet your next agent.</h2>
                <p>Every agent gets their own Hermes stack and computer.</p>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    const f = new FormData(e.currentTarget);
                    void act("Creating agent", async () => {
                      const agent = await api<Agent>("/agents", "POST", {
                        name: f.get("name"),
                        mission: f.get("mission"),
                        character,
                        customerId: customer,
                      });
                      setAgents((old) => [...old, agent]);
                      pick(agent);
                      close();
                    });
                  }}
                >
                  <div className="character-picker">
                    {characters.map((ch) => (
                      <button
                        key={ch.id}
                        type="button"
                        className={character === ch.id ? "chosen" : ""}
                        onClick={() => setCharacter(ch.id)}
                      >
                        <Character kind={ch.id} large />
                        <strong>{ch.name}</strong>
                        <small>{ch.description}</small>
                      </button>
                    ))}
                  </div>
                  <label>
                    Agent name
                    <input
                      autoFocus
                      name="name"
                      key={character}
                      defaultValue={
                        characters.find((c) => c.id === character)?.name
                      }
                      maxLength={40}
                      required
                    />
                  </label>
                  <label>
                    A little direction
                    <textarea
                      name="mission"
                      placeholder="What should they help you with?"
                      maxLength={4000}
                    />
                  </label>
                  <div className="profile-choice">
                    <Layers size={19} />
                    <span>
                      {me.modelLocal
                        ? `${me.model} · Local`
                        : me.model || "Hermes agent"}
                      <small>Ankra stack profile · version 11</small>
                    </span>
                    <span className="badge">Private computer</span>
                  </div>
                  <button className="primary wide" disabled={!!busy}>
                    Create agent <ArrowUpRight size={16} />
                  </button>
                </form>
              </>
            ) : modal === "share" ? (
              <>
                <div className="modal-mascot">
                  <Character kind={a?.character} />
                  <Share2 size={20} />
                </div>
                <h2 id="modal-title">Invite someone in.</h2>
                <p>Invite someone into {a?.name}’s computer.</p>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    const f = new FormData(e.currentTarget);
                    void act("Creating invitation", async () => {
                      const out = await api<{ url: string }>(
                        `/agents/${a?.id}/shares`,
                        "POST",
                        { role: f.get("role"), hours: Number(f.get("hours")) },
                      );
                      setShareURL(out.url);
                      setShares(await api(`/agents/${a?.id}/shares`));
                    });
                  }}
                >
                  <label>
                    They can
                    <select name="role">
                      <option value="view">Watch the computer</option>
                      <option value="control">
                        Use the computer and terminal
                      </option>
                    </select>
                  </label>
                  <label>
                    Invitation expires
                    <select name="hours">
                      <option value="1">In one hour</option>
                      <option value="24">In 24 hours</option>
                      <option value="168">In one week</option>
                    </select>
                  </label>
                  <button className="primary wide" disabled={!!busy}>
                    <Link2 size={16} />
                    Create invitation
                  </button>
                </form>
                {shareURL && (
                  <div className="copy-link">
                    <input aria-label="Share URL" readOnly value={shareURL} />
                    <button
                      className="icon"
                      aria-label="Copy invitation"
                      onClick={() =>
                        act("Copying", async () => {
                          await navigator.clipboard.writeText(shareURL);
                          setCopy(true);
                          setTimeout(() => setCopy(false), 2000);
                        })
                      }
                    >
                      {copy ? <Check size={16} /> : <Copy size={16} />}
                    </button>
                  </div>
                )}
                <div className="share-list">
                  {shares
                    .filter(
                      (s) => !s.revoked && new Date(s.expires) > new Date(),
                    )
                    .map((s) => (
                      <div key={s.id}>
                        <span>
                          {s.role === "view" ? "Can watch" : "Can control"}
                          <small>
                            Until {new Date(s.expires).toLocaleString()}
                          </small>
                        </span>
                        <button
                          onClick={() =>
                            act("Revoking", async () => {
                              await api(
                                `/agents/${a?.id}/shares/${s.id}`,
                                "DELETE",
                                {},
                              );
                              setShares((ss) =>
                                ss.map((x) =>
                                  x.id === s.id ? { ...x, revoked: true } : x,
                                ),
                              );
                            })
                          }
                        >
                          Revoke
                        </button>
                      </div>
                    ))}
                </div>
              </>
            ) : modal === "customer" ? (
              <>
                <span className="eyebrow">MAKE ROOM FOR SOMEONE NEW</span>
                <h2 id="modal-title">Create a customer space.</h2>
                <p>A dedicated space for a customer’s agents and computers.</p>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    const f = new FormData(e.currentTarget);
                    void act("Creating customer", async () => {
                      const c = await api<Customer>("/customers", "POST", {
                        name: f.get("name"),
                        provision: f.get("provision") === "on",
                      });
                      setCustomers((cs) => [...cs, c]);
                      setCustomer(c.id);
                      setSelected("");
                      close();
                    });
                  }}
                >
                  <label>
                    Customer name
                    <input
                      autoFocus
                      name="name"
                      required
                      minLength={2}
                      maxLength={80}
                      placeholder="Acme Studio"
                    />
                  </label>
                  <label className="checkbox">
                    <input
                      type="checkbox"
                      name="provision"
                      disabled={!me.ankraConnected}
                    />
                    Create a dedicated Ankra organisation
                  </label>
                  {!me.ankraConnected && (
                    <p className="footnote">
                      Connect Ankra to provision organisations and playgrounds.
                    </p>
                  )}
                  <button className="primary wide" disabled={!!busy}>
                    Create customer space <ArrowUpRight size={16} />
                  </button>
                </form>
              </>
            ) : modal === "connect" ? (
              <>
                <h2 id="modal-title">Give {a?.name} a computer.</h2>
                <p>
                  Connect the Orbit runtime running alongside this Hermes agent.
                </p>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    const f = new FormData(e.currentTarget);
                    void act("Connecting", async () => {
                      const agent = await api<Agent>(
                        `/agents/${a?.id}/connect`,
                        "POST",
                        { url: f.get("url"), token: f.get("token") },
                      );
                      setAgents((aa) =>
                        aa.map((x) => (x.id === agent.id ? agent : x)),
                      );
                      setScreenError(false);
                      close();
                    });
                  }}
                >
                  <label>
                    Runtime address
                    <input
                      name="url"
                      type="url"
                      placeholder="https://computer.example.com"
                      required
                    />
                  </label>
                  <label>
                    Runtime token
                    <input
                      name="token"
                      type="password"
                      autoComplete="off"
                      required
                      minLength={32}
                    />
                  </label>
                  <button className="primary wide" disabled={!!busy}>
                    Connect computer <ArrowUpRight size={16} />
                  </button>
                </form>
                {me.ankraConnected && (
                  <button
                    className="text-button"
                    disabled={!!busy || !!a?.draftId}
                    onClick={() =>
                      act("Preparing stack", async () => {
                        const agent = await api<Agent>(
                          `/agents/${a?.id}/draft`,
                          "POST",
                          {},
                        );
                        setAgents((aa) =>
                          aa.map((x) => (x.id === agent.id ? agent : x)),
                        );
                      })
                    }
                  >
                    {a?.draftId
                      ? "Hermes stack draft prepared"
                      : "Prepare a Hermes stack draft in Ankra"}
                  </button>
                )}
              </>
            ) : (
              <>
                <h2 id="modal-title">Connections</h2>
                <p>Your agents’ infrastructure stays with Ankra.</p>
                <div className="connection-row">
                  <Layers size={20} />
                  <span>
                    Ankra platform
                    <small>
                      {me.ankraConnected
                        ? "Service connection configured"
                        : "Service token needed"}
                    </small>
                  </span>
                  <span className="badge">
                    {me.ankraConnected ? "Connected" : "Not connected"}
                  </span>
                </div>
                <div className="connection-row">
                  <Sparkles size={20} />
                  <span>
                    {me.modelLocal ? "Local model" : "Model connection"}
                    <small>
                      {me.modelConfigured
                        ? `${me.model}${me.modelLocal ? " · Runs on this Mac" : ""}`
                        : "Hermes runtime needs a scoped model connection"}
                    </small>
                  </span>
                </div>
                <div className="connection-row">
                  <Monitor size={20} />
                  <span>
                    Computer provider
                    <small>
                      {me.runtimeMode === "docker"
                        ? "Local Docker development"
                        : me.runtimeMode === "kubernetes"
                          ? "Computers on the Ankra cluster"
                          : "Ankra runtime connections"}
                    </small>
                  </span>
                </div>
                <p className="footnote">
                  Credentials are configured on the Go server. They never appear
                  in the browser.
                </p>
                <a
                  className="secondary"
                  href="https://platform.ankra.app/next"
                  target="_blank"
                  rel="noreferrer"
                >
                  Open Ankra <ExternalLink size={14} />
                </a>
              </>
            )}
            {error && (
              <p className="error" role="alert">
                {error}
              </p>
            )}
            {busy && (
              <div className="modal-busy">
                <LoaderCircle size={14} className="spin" />
                {busy}…
              </div>
            )}
          </section>
        </div>
      )}
    </div>
  );
}
