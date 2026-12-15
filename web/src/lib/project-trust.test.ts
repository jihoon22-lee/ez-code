import { describe, expect, it } from "vitest";
import { ApiError } from "./api";
import { buildImportApplyBody } from "./contracts";
import {
  hasProjectTrust,
  needsProjectTrust,
  PROJECT_TRUST_CARRY_FEATURE,
  PROJECT_TRUST_FEATURE,
  projectTrusted,
  registrationRequest,
  wideConfirmable,
  wideRefusal,
  withTrustAnswer,
} from "./project-trust";

const ON = [PROJECT_TRUST_FEATURE];
const OFF: string[] = [];
const fields = { directory: " /home/u/app ", repository: " owner/repo ", useGitHubLogin: true };

describe("needsProjectTrust", () => {
  it("asks only with the token, an untrusted Project and a config-reading Provider", () => {
    expect(hasProjectTrust(ON)).toBe(true);
    expect(hasProjectTrust(OFF)).toBe(false);
    expect(needsProjectTrust(ON, { configTrusted: false }, [{}])).toBe(true);
    expect(needsProjectTrust(ON, { configTrusted: false }, [{ enableProjectConfig: true }])).toBe(true);
    expect(needsProjectTrust(OFF, { configTrusted: false }, [{}])).toBe(false);
    expect(needsProjectTrust(ON, { configTrusted: true }, [{}])).toBe(false);
    // An older Daemon sends no field: absent means nothing is shown.
    expect(needsProjectTrust(ON, {}, [{}])).toBe(false);
    expect(needsProjectTrust(ON, undefined, [{}])).toBe(false);
    expect(needsProjectTrust(ON, { configTrusted: false }, [])).toBe(false);
    expect(needsProjectTrust(ON, { configTrusted: false }, [{ enableProjectConfig: false }])).toBe(false);
    expect(needsProjectTrust(ON, { configTrusted: false }, [{ enableProjectConfig: false }, {}])).toBe(true);
  });

  it("asks about a trust that came over from before the question for a Provider that did not read the config then", () => {
    const CARRY = [PROJECT_TRUST_FEATURE, PROJECT_TRUST_CARRY_FEATURE];
    const carried = { configTrusted: true, configTrustCarried: true };
    expect(needsProjectTrust(CARRY, carried, [{ configTrustCarrier: true }])).toBe(false);
    expect(needsProjectTrust(CARRY, carried, [{}])).toBe(true);
    expect(needsProjectTrust(CARRY, carried, [{ configTrustCarrier: true }, {}])).toBe(true);
    expect(needsProjectTrust(CARRY, carried, [{ enableProjectConfig: false }])).toBe(false);
    // An answer given since covers every Provider.
    expect(needsProjectTrust(CARRY, { configTrusted: true }, [{}])).toBe(false);
    // A Daemon that does not announce it is not asked about it.
    expect(needsProjectTrust(ON, carried, [{}])).toBe(false);
  });

  it("calls a Project trusted only when the Daemon says so", () => {
    expect(projectTrusted(ON, { configTrusted: true })).toBe(true);
    expect(projectTrusted(OFF, { configTrusted: true })).toBe(false);
    expect(projectTrusted(ON, { configTrusted: false })).toBe(false);
    expect(projectTrusted(ON, {})).toBe(false);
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

  it("sends the checkbox as trust with the token, checked or not", () => {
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
