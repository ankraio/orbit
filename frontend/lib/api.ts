export type Agent = {
  id: string;
  name: string;
  character: string;
  mission: string;
  customerId: string;
  status: string;
  profileId: string;
  version: number;
  draftId?: string;
  error?: string;
  // An account owns the agent; Code stays closed for it.
  memberOwned?: boolean;
};
export type Customer = {
  id: string;
  name: string;
  orgId: string;
  clusterId: string;
  status: string;
};
export type Identity = {
  role: string;
  agentId: string;
  email?: string;
  // The account's username; set for member sessions only.
  username?: string;
  // How many agents a member account may own.
  agentLimit?: number;
  runtimeMode: string;
  ankraConnected: boolean;
  modelConfigured: boolean;
  model: string;
  modelLocal: boolean;
  orgId: string;
};
export type Step = {
  id: string;
  at: string;
  tool: string;
  summary: string;
  status?: string;
  durationMs?: number;
  shot?: boolean;
};
export type Message = {
  role: string;
  content: string;
  at: string;
  steps?: Step[];
};
export type Lease = {
  // When the latest task started; the steps of the running task are the ones after it.
  started?: string;
  mine: boolean;
  busy: boolean;
  until: string;
  run?: boolean;
  chatError?: string;
  // Set when the last task ended by asking the user to take over (sign in, pay, approve).
  handoff?: { reason: string; at: string };
};
export async function api<T>(
  path: string,
  method = "GET",
  data?: unknown,
): Promise<T> {
  const r = await fetch("/api" + path, {
    method,
    headers: data ? { "Content-Type": "application/json" } : undefined,
    body: data ? JSON.stringify(data) : undefined,
  });
  const text = await r.text();
  let value: { error?: string } | undefined;
  try {
    value = text ? JSON.parse(text) : undefined;
  } catch {
    value = undefined;
  }
  if (!r.ok) {
    if (value?.error) throw new Error(value.error);
    throw new Error(
      r.status >= 500
        ? "Orbit is restarting or busy. Try again in a moment."
        : "Something went wrong",
    );
  }
  if (value === undefined) {
    throw new Error("Orbit is restarting or busy. Try again in a moment.");
  }
  return value as T;
}
