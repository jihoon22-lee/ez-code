import { randomUUID } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";

// Creates real Native sub-agent (child) sessions for live tests. The fixture
// model cannot call the task tool, so the child is created the way the task
// tool does it: `POST /api/session {parentID}` on the Native serve process of
// this private instance (found through its OPENCODE_CONFIG under the instance
// root). Only processes of the isolated instance are ever contacted.

interface NativeServe {
  port: string;
  password: string;
}

function nativeServes(root: string): Record<string, NativeServe> {
  const out: Record<string, NativeServe> = {};
  for (const pid of readdirSync("/proc")) {
    if (!/^\d+$/.test(pid)) continue;
    try {
      const args = readFileSync(`/proc/${pid}/cmdline`).toString().split("\0");
      const env: Record<string, string> = {};
      for (const entry of readFileSync(`/proc/${pid}/environ`).toString().split("\0")) {
        const at = entry.indexOf("=");
        if (at > 0) env[entry.slice(0, at)] = entry.slice(at + 1);
      }
      const config = env.OPENCODE_CONFIG ?? "";
      if (!config.startsWith(root + "/") || !args.includes("serve")) continue;
      const profile = config.split("/config/")[0];
      out[profile.slice(profile.lastIndexOf("/") + 1)] = { port: args[args.indexOf("--port") + 1], password: env.OPENCODE_PASSWORD ?? "" };
    } catch {
      // Not ours or already gone.
    }
  }
  return out;
}

async function nativeRequest(root: string, provider: string, method: string, path: string, body?: unknown) {
  const serve = nativeServes(root)[provider];
  if (!serve) throw new Error(`No Native serve process of ${provider} in ${root}`);
  const response = await fetch(`http://127.0.0.1:${serve.port}${path}`, {
    method,
    headers: {
      "Content-Type": "application/json",
      Authorization: "Basic " + Buffer.from("opencode:" + serve.password).toString("base64"),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!response.ok) throw new Error(`Native ${method} ${path} failed: ${response.status}`);
  const text = await response.text();
  return text ? JSON.parse(text) : undefined;
}

/** Returns the Native ID of a new child of `parentKey` (`provider~native`). */
export async function createNativeChild(root: string, parentKey: string, title: string, agent = "build"): Promise<string> {
  const [provider, parentNative] = parentKey.split("~");
  const body = (await nativeRequest(root, provider, "POST", "/api/session", {
    parentID: parentNative, title, agent, model: { id: "demo", providerID: "demo" },
  })) as { data?: { id: string }; id?: string };
  const id = body.data?.id ?? body.id;
  if (!id) throw new Error("Native child creation returned no ID");
  return `${provider}~${id}`;
}

/**
 * Imports `rows` (Native V2 message rows) as a new session next to
 * `templateKey`, a session of the same provider and workspace, the way
 * history-test.py seeds long histories. Returns the new key.
 */
export async function importNativeSession(root: string, templateKey: string, title: string, directory: string, rows: unknown[]): Promise<string> {
  const [provider, template] = templateKey.split("~");
  const data = (value: { data?: unknown }) => value.data ?? value;
  const info = data(await nativeRequest(root, provider, "GET", "/api/session/" + template)) as Record<string, unknown>;
  const imported = data(await nativeRequest(root, provider, "POST", "/api/experimental/session/import", {
    info: { ...info, id: "ses_" + randomUUID().replaceAll("-", ""), title },
    messages: rows,
    location: { directory },
  })) as { id: string };
  return `${provider}~${imported.id}`;
}
