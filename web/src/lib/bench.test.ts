import fixture from "../../../internal/ade/testdata/bench-latest-v1.json";
import { expect, it } from "vitest";
import { provider } from "../../tests/component-fixture";
import { benchGroup, benchOrigin, benchQuery, matchingRows, newBenchLink, sessionBenchThinking, type BenchResponse, type BenchResult } from "./bench";

const model = "lab/테스트 모델/A +#";
const p = { ...provider, id: "lab-pi", models: [model], variants: { [model]: ["high"] } };

it("only uses a single registered model, native variant and protocol", () => {
  for (const [protocol, harness] of [["v2", "opencode"], ["pi-rpc", "pi"], ["omp-acp", "omp"]]) {
    const params = new URLSearchParams(benchQuery({ ...p, protocol }, model, "high"));
    expect(Object.fromEntries(params)).toEqual({ provider_id: p.id, harness, model, thinking: "high", profile: "stock" });
  }
  expect(benchQuery({ ...p, protocol: "unknown" }, model, "")).toBe("");
  expect(benchQuery({ ...p, models: [model, model] }, model, "")).toBe("");
  expect(benchQuery(p, model, "missing")).toBe("");
  expect(benchQuery(p, model + " ", "")).toBe("");
  expect(benchQuery(p, model, "")).not.toContain("thinking");
});

it("restricts links to the other loopback name or a private HTTPS tailnet host with the configured HTTP port", () => {
  for (const [source, target] of [
    ["http://localhost:3000/?session=private#private", "http://127.0.0.1:23456"],
    ["http://127.0.0.1:3456/", "http://localhost:23456"],
    ["https://lab.demo.ts.net:8443/?a=1", "http://lab.demo.ts.net:23456"],
  ]) {
    const origin = benchOrigin(new URL(source), 23456);
    expect(origin).toBe(target);
    const link = new URL(newBenchLink(origin!, p.id, model, "high"));
    expect(link.origin).toBe(target);
    expect(link.search).toBe("");
    expect(Object.fromEntries(new URLSearchParams(link.hash.slice(6)))).toEqual({ target: "ezcode:lab-pi", model, thinking: "high" });
    expect(newBenchLink(origin!, p.id, model, "")).not.toContain("thinking");
  }
  for (const url of ["https://lab.demo.ts.net.example.org", "http://lab.demo.ts.net", "https://proxy.invalid"]) {
    expect(benchOrigin(new URL(url), 23456)).toBeNull();
  }
  expect(benchOrigin(new URL("http://localhost"), 65536)).toBeNull();
});

it("isolates datasets and provider versions, rejects wrong selections and ambiguous rows", () => {
  const query = benchQuery(p, model, "");
  const base = {
    ...fixture.results[0],
    provider_id: p.id, model, harness: "opencode", profile: "stock", thinking: null, benchmark_id: "lab", run_id: "run-a",
    dataset_version: "1", provider_version: "1.0", harness_versions: ["1.0"], warnings: [],
  } as BenchResult;
  const next = { ...base, dataset_version: "2" };
  const version = { ...base, provider_version: "1.1" };
  const response = (results: BenchResult[]) => ({ api_version: 1, state: "ok", results }) as BenchResponse;
  expect(matchingRows(query, response([base, next, version, { ...base, thinking: "high" }]))).toEqual([base, next, version]);
  expect(matchingRows(query, response([base, base, next]))).toEqual([next]);
  expect(benchGroup({ ...base, provider_version: null, harness_versions: ["a", "b"] })).toBe(
    benchGroup({ ...base, provider_version: null, harness_versions: ["b", "a"] }),
  );
});

it("maps a v2 post-turn sentinel only when default isn't an offered variant", () => {
  expect(sessionBenchThinking(p, model, "default")).toBe("");
  const listed = { ...p, variants: { [model]: ["default"] } };
  for (const protocol of ["v2", "pi-rpc", "omp-acp"]) {
    const source = { ...listed, protocol };
    const choice = sessionBenchThinking(source, model, "default");
    expect(benchQuery(source, model, choice)).toContain("thinking=default");
  }
  expect(benchQuery(p, model, "default")).toBe("");
  expect(sessionBenchThinking({ ...p, protocol: "pi-rpc" }, model, "default")).toBe("default");
  expect(benchQuery(p, model, sessionBenchThinking(p, model, "unknown"))).toBe("");
});
