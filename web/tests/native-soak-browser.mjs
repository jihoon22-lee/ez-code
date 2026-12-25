import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";
import { existsSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as wait } from "node:timers/promises";

const fixtureRoot = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT ?? "");
if (!fixtureRoot.startsWith(resolve(homedir(), ".cache/ez-code-test-"))) {
  throw Error("Use a disposable Native soak fixture");
}
const { Local, Public } = JSON.parse(readFileSync(join(fixtureRoot, "access.json"), "utf8"));
if (!Local || Public !== 0) throw Error("Soak requires a loopback-only Gateway");
const { sessions } = JSON.parse(readFileSync(join(fixtureRoot, "performance.json"), "utf8"));
if (sessions.length !== 2 || sessions[0].key === sessions[1].key) throw Error("Two distinct fixture sessions required");
const keys = sessions.map(row => row.key);
const slots = sessions.map(row => row.slot ?? row.key.split("~")[0].replace(/^provider-/, ""));
const base = "http://localhost:" + Local;
const browser = await chromium.launch({
  headless: true,
  args: ["--disable-gpu", "--disable-gpu-compositing", "--disable-gpu-rasterization", "--disable-accelerated-2d-canvas"],
});
try {
  const context = await browser.newContext({ viewport: { width: 1600, height: 1000 } });
  const scripts = fileURLToPath(new URL("../../scripts/", import.meta.url));
  const cookie = execFileSync("python3", ["-c",
    "from instance import gateway_cookie; print(gateway_cookie().removeprefix('ez_session='))"],
    {cwd:scripts, encoding:"utf8"}).trim();
  await context.addCookies([{url:base, name:"ez_session", value:cookie, httpOnly:true}]);
  const page = await context.newPage();
  await page.addInitScript(({ tabs, slots }) => {
    const [first, second] = tabs;
    localStorage.setItem("ez-code-ui-v4", JSON.stringify({ version: 0, state: {
      mainView: "session", openTabs: tabs, activeSessionLeft: first, activeSessionRight: second,
      focusedPane: "left", splitMode: true,
    } }));
    const stats = {
      opens: 0, errors: 0, resets: 0, received: Object.fromEntries(slots.map(slot => [slot, {}])), assistantIds: Object.fromEntries(slots.map(slot => [slot, []])),
    };
    window.__nativeSoak = stats;
    const Native = window.EventSource;
    window.EventSource = class extends Native {
      constructor(...params) {
        super(...params);
        const url = new URL(String(params[0]), location.href);
        if (url.pathname !== "/api/events" || !tabs.every(key => url.searchParams.getAll("session").includes(key))) return;
        const tails = new Map();
        this.addEventListener("open", () => stats.opens++);
        this.addEventListener("error", () => { tails.clear(); stats.errors++; });
        this.addEventListener("snapshot", () => stats.resets++);
        const receive = event => {
          const receivedAt = performance.timeOrigin + performance.now();
          const packet = JSON.parse(event.data);
          const index = tabs.indexOf(packet.key);
          if (index === -1) return;
          const protocol = slots[index];
          const ids = stats.assistantIds[protocol];
          if (!ids.includes(packet.id)) ids.push(packet.id);
          // A single FX000000| marker can span successive text deltas.
          const last = tails.get(protocol);
          const prefix = event.type === "text-delta" && last?.id === packet.id ? last.tail : "";
          const text = prefix + (packet.delta ?? packet.text);
          tails.set(protocol, { id: packet.id, tail: text.slice(1 - "FX000000|".length) });
          for (const match of text.matchAll(/FX(\d{6})\|/g)) {
            stats.received[protocol][Number(match[1])] ??= receivedAt;
          }
        };
        this.addEventListener("text", receive);
        this.addEventListener("text-delta", receive);
      }
    };
  }, { tabs: keys, slots });
  await page.goto(base, { waitUntil: "domcontentloaded" });
  for (const { key } of sessions) await page.locator(`[data-session-key="${key}"] textarea`).waitFor({ timeout: 30000 });
  await page.waitForFunction(() => Object.values(window.__nativeSoak.received).every(rows => Object.keys(rows).length > 0), null, { timeout: 30000 });
  writeFileSync(join(fixtureRoot, "browser-soak-ready"), "", { mode: 0o600 });
  while (!existsSync(join(fixtureRoot, "browser-soak-stop"))) await wait(500);
  for (const { key } of sessions) {
    const response = await context.request.get(base + "/api/sessions/" + encodeURIComponent(key) + "/messages?limit=6");
    if (!response.ok()) throw Error("Canonical Native history could not be loaded");
    const rows = (await response.json()).messages;
    const message = rows.findLast((row) => row.role === "assistant");
    if (!message?.text.includes("FX")) throw Error("Final Native assistant message is missing");
    const target={key,id:message.id,expected:message.text.trimEnd()};
    try { await page.waitForFunction(({ key, id, expected }) => {
      const selector = `[data-session-key="${CSS.escape(key)}"] [data-message-id="${CSS.escape(id)}"] .prose-ez`;
      const text = Array.from(document.querySelectorAll(selector), (node) => node.innerText.trimEnd()).join("");
      return text.replace(/\s+/g, " ").trim() === expected.replace(/\s+/g, " ").trim();
    }, target, { timeout: 30000 }); } catch(error){
      const report=await page.evaluate(({key,id,expected})=>{
        const history=document.querySelector(`[data-session-key="${CSS.escape(key)}"]`);
        const node=history?.querySelector(`[data-message-id="${CSS.escape(id)}"]`);
        const body=Array.from(node?.querySelectorAll(".prose-ez") ?? [], n=>n.textContent.trimEnd()).join("");
        let matched=0;while(matched<body.length && body[matched]===expected[matched])matched++;
        return {pane:!!history, mounted:!!node, visibleRows:history?.querySelectorAll("[data-message-id]").length,
          scroll:history?.scrollTop,height:history?.scrollHeight,view:history?.clientHeight,
          expected:expected.length,rendered:body.length,matched,parts:node?.querySelectorAll(".prose-ez").length};
      },target);
      throw new Error("Canonical Native message did not reconcile: "+JSON.stringify(report),{cause:error});
    }
  }
  const stats = await page.evaluate(() => window.__nativeSoak);
  if (stats.opens < 2 || stats.errors < 1 || Object.values(stats.assistantIds).some(ids => ids.length !== 1)) {
    throw Error("Browser did not recover both live panes across the Gateway outage");
  }
  delete stats.assistantIds;
  writeFileSync(join(fixtureRoot, "browser-soak.json"), JSON.stringify(stats) + "\n", { mode: 0o600 });
} finally {
  await browser.close();
}
