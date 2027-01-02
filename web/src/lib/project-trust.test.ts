import { describe, expect, it } from "vitest";
import { ApiError } from "./api";
import { buildImportApplyBody } from "./contracts";
import {
  hasProjectTrust,
  pendingTrust,
  PROJECT_TRUST_CARRY_FEATURE,
  PROJECT_TRUST_FEATURE,
  REGISTRATION_TRUST,
  registrationRequest,
  wideConfirmable,
  wideRefusal,
  withTrustAnswer,
} from "./project-trust";

const ON = [PROJECT_TRUST_FEATURE];
const OFF: string[] = [];
const fields = { directory: " /home/u/app ", repository: " owner/repo ", useGitHubLogin: true };

describe("pendingTrust", () => {
  it("asks only with the token, an untrusted Project and a config-reading Provider", () => {
    expect(hasProjectTrust(ON)).toBe(true);
    expect(hasProjectTrust(OFF)).toBe(false);
    expect(pendingTrust(ON, { configTrusted: false }, [{}])).toEqual(["repository"]);
    expect(pendingTrust(ON, { configTrusted: false }, [{ enableProjectConfig: true }])).toEqual(["repository"]);
    expect(pendingTrust(OFF, { configTrusted: false }, [{}])).toEqual([]);
    expect(pendingTrust(ON, { configTrusted: true }, [{}])).toEqual([]);
    // An older Daemon sends no field: absent means nothing is shown.
    expect(pendingTrust(ON, {}, [{}])).toEqual([]);
    expect(pendingTrust(ON, undefined, [{}])).toEqual([]);
    expect(pendingTrust(ON, { configTrusted: false }, [])).toEqual([]);
    expect(pendingTrust(ON, { configTrusted: false }, [{ enableProjectConfig: false }])).toEqual([]);
    expect(pendingTrust(ON, { configTrusted: false }, [{ enableProjectConfig: false }, {}])).toEqual(["repository"]);
  });

  it("asks about a trust that came over from before the question for a Provider that did not read the config then", () => {
    const CARRY = [PROJECT_TRUST_FEATURE, PROJECT_TRUST_CARRY_FEATURE];
    const carried = { configTrusted: true, configTrustCarried: true };
    expect(pendingTrust(CARRY, carried, [{ configTrustCarrier: true }])).toEqual([]);
    expect(pendingTrust(CARRY, carried, [{}])).toEqual(["repository"]);
    expect(pendingTrust(CARRY, carried, [{ configTrustCarrier: true }, {}])).toEqual(["repository"]);
    expect(pendingTrust(CARRY, carried, [{ enableProjectConfig: false }])).toEqual([]);
    // An answer given since covers every Provider.
    expect(pendingTrust(CARRY, { configTrusted: true }, [{}])).toEqual([]);
    // A Daemon that does not announce it is not asked about it.
    expect(pendingTrust(ON, carried, [{}])).toEqual([]);
  });

  it("asks about Claude Code on its own, whatever the usual answer is", () => {
    const claude = { protocol: "claude-code" };
    expect(pendingTrust(ON, { configTrusted: true }, [claude])).toEqual(["claude"]);
    expect(pendingTrust(ON, { configTrusted: false, configTrustClaude: true }, [claude])).toEqual([]);
    expect(pendingTrust(ON, { configTrusted: false }, [claude, { protocol: "v2" }])).toEqual(["repository", "claude"]);
    expect(pendingTrust(ON, { configTrusted: false }, [{ protocol: "acp" }])).toEqual(["repository"]);
  });
});

describe("registrationRequest", () => {
  it("sends today's bodies without the token, whatever the answer", () => {
    const answer = { trust: true, confirmWide: true };
    expect(registrationRequest("local", fields, answer, OFF)).toEqual({ endpoint: "/api/projects", body: { directory: "/home/u/app" } });
    expect(registrationRequest("new", fields, answer, OFF)).toEqual({ endpoint: "/api/projects/new", body: { directory: "/home/u/app" } });
    expect(registrationRequest("github", fields, answer, OFF)).toEqual({
      endpoint: "/api/projects",
      body: { repository: "owner/repo", useGitHubLogin: true },
    });
  });

  it("sends the answer for both kinds of settings to a Daemon that takes both", () => {
    const both = [...ON, REGISTRATION_TRUST];
    for (const trust of [true, false]) {
      for (const tab of ["local", "new", "github"] as const) {
        expect(registrationRequest(tab, fields, { trust }, both).body).toMatchObject({ trust, trustClaude: trust });
      }
    }
    // A Worktree has no answer of its own.
    expect(withTrustAnswer(both, { directory: "/w" }, { confirmWide: true })).toEqual({ directory: "/w", confirmWide: true });
    expect(registrationRequest("local", fields, { trust: true }, [REGISTRATION_TRUST]).body).toEqual({ directory: "/home/u/app" });
  });

  it("sends the answer as trust with the token, whichever it is", () => {
    expect(registrationRequest("local", fields, { trust: false }, ON).body).toEqual({ directory: "/home/u/app", trust: false });
    expect(registrationRequest("local", fields, { trust: true }, ON).body).toEqual({ directory: "/home/u/app", trust: true });
    expect(registrationRequest("new", fields, { trust: true }, ON).body).toEqual({ directory: "/home/u/app", trust: true });
    expect(registrationRequest("github", fields, { trust: true }, ON).body).toEqual({
      repository: "owner/repo",
      useGitHubLogin: true,
      trust: true,
    });
  });

  it("resends with confirmWide after the Daemon called the path wide", () => {
    const refusal = new ApiError(409, "홈 폴더는 범위가 넓습니다. 확인한 뒤 다시 등록하세요.", undefined, "project-path-wide");
    const sentence = wideRefusal(ON, refusal);
    expect(sentence).toBe(refusal.message);
    expect(wideConfirmable("local")).toBe(true);
    const first = registrationRequest("local", fields, { trust: false, confirmWide: false }, ON);
    expect(first.body).not.toHaveProperty("confirmWide");
    const again = registrationRequest("local", fields, { trust: false, confirmWide: Boolean(sentence) }, ON);
    expect(again).toEqual({ endpoint: "/api/projects", body: { directory: "/home/u/app", trust: false, confirmWide: true } });
  });

  it("never sends confirmWide to /api/projects/new", () => {
    expect(wideConfirmable("new")).toBe(false);
    expect(registrationRequest("new", fields, { trust: true, confirmWide: true }, ON).body).toEqual({ directory: "/home/u/app", trust: true });
  });
});

describe("wideRefusal", () => {
  it("takes only a 409 named project-path-wide, and only with the token", () => {
    const wide = new ApiError(409, "넓은 경로", undefined, "project-path-wide");
    expect(wideRefusal(OFF, wide)).toBe("");
    expect(wideRefusal(ON, new ApiError(409, "신뢰 필요", undefined, "project-untrusted"))).toBe("");
    expect(wideRefusal(ON, new ApiError(400, "넓은 경로", undefined, "project-path-wide"))).toBe("");
    expect(wideRefusal(ON, new Error("x"))).toBe("");
  });
});

describe("withTrustAnswer", () => {
  it("adds the import fields only with the token", () => {
    const base = buildImportApplyBody("p1", "e1", [{ directory: "/a", native: "s1" }]);
    expect(withTrustAnswer(OFF, base, { trust: true, confirmWide: true })).toEqual(base);
    expect(withTrustAnswer(ON, base, { trust: false, confirmWide: false })).toEqual({ ...base, trust: false });
    expect(withTrustAnswer(ON, base, { trust: true, confirmWide: true })).toEqual({ ...base, trust: true, confirmWide: true });
  });

  it("leaves trust out of the worktree form", () => {
    expect(withTrustAnswer(ON, { directory: "/w" }, { confirmWide: true })).toEqual({ directory: "/w", confirmWide: true });
    expect(withTrustAnswer(ON, { directory: "/w" }, { confirmWide: false })).toEqual({ directory: "/w" });
  });
});
