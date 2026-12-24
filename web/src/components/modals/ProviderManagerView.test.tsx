import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../../store/app-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../store/app-store")>();
  type State = ReturnType<typeof actual.useAppStore.getState>;
  const useAppStore = Object.assign(<T,>(selector: (s: State) => T) => selector(actual.useAppStore.getState()), actual.useAppStore);
  return { ...actual, useAppStore };
});

import type { Provider } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { providerPathKeys } from "./ProviderPaths";
import { ProviderManagerView } from "./ProviderManagerView";
import { baseProvider } from "../../lib/wire-fixtures";

let initial: ReturnType<typeof useAppStore.getState>;
beforeEach(() => {
  initial = useAppStore.getState();
});
afterEach(() => {
  useAppStore.setState(initial, true);
});

describe("ProviderManagerView multi-provider badges", () => {
  it("renders OpenCode, OMP ACP, and Pi RPC providers cleanly", () => {
    const providers: Provider[] = [
      {
        ...baseProvider, id: "oc-main", name: "OpenCode 2.5.1", version: "2.5.1", protocol: "v2",
        lifecycle: "running", epoch: "e1", models: ["pics/PICS LLM"], agents: ["build"],
        health: { process: true, api: true, stream: true },
      },
      {
        ...baseProvider, id: "omp-main", name: "OMP 19.1.1", version: "19.1.1", protocol: "omp-acp",
        lifecycle: "running", epoch: "e2", models: ["pics/PICS LLM"], agents: ["default", "plan"],
        health: { process: true, api: true, stream: true },
      },
      {
        ...baseProvider, id: "pi-main", name: "Pi 1.6.0", version: "1.6.0", protocol: "pi-rpc",
        lifecycle: "running", epoch: "e3", models: ["pics/PICS LLM"], agents: ["build", "review"],
        health: { process: true, api: true, stream: true },
      },
    ];
    useAppStore.setState({ providers });
    const html = renderToStaticMarkup(<ProviderManagerView />);
    expect(html).toContain("OMP · ACP");
    expect(html).toContain("Pi · RPC");
    expect(html).toContain("19.1.1");
    expect(html).toContain("1.6.0");
    // opencode.json editor button only appears once (for OpenCode v2), while OMP/Pi show their native config buttons.
    expect((html.match(/opencode\.json/g) ?? []).length).toBe(1);
    expect(html).toContain("models.yml");
    expect(html).toContain("config.yml");
    expect(html).toContain("models.json");
    expect(html).toContain("settings.json");
  });
});

it("offers session overrides only for the protocols that can reopen them", () => {
  expect(providerPathKeys("v2")).toContain("OPENCODE_DB");
  expect(providerPathKeys("pi-rpc")).toContain("PI_CODING_AGENT_SESSION_DIR");
  expect(providerPathKeys("omp-acp")).toContain("PI_CODING_AGENT_DIR");
  expect(providerPathKeys("omp-acp")).not.toContain("PI_CODING_AGENT_SESSION_DIR");
  expect(providerPathKeys("pi-rpc")).not.toContain("OPENCODE_DB");
  expect(providerPathKeys("claude-code")).toEqual(["CLAUDE_CONFIG_DIR"]);
  expect(providerPathKeys("codex-app-server")).toEqual(["CODEX_HOME"]);
  expect(providerPathKeys("acp")).toEqual([]);
});
