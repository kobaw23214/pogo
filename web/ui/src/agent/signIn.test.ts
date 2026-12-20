import { describe, expect, it } from "vitest";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";
import { cleanKey, refusedKeyProblem, signInProblem, signedIn } from "./signIn";

const refusal = (status: number) => Object.assign(new Error(`HTTP ${status}`), { status });
const say = (problem: { key: string; params?: Record<string, string> }, locale = "zh-CN") =>
  i18n.global.t(problem.key, problem.params ?? {}, { locale });

describe("the line under the field when a sign-in is refused", () => {
  it("says a wrong key is wrong, why that usually happens, and what to do", () => {
    expect(signInProblem(refusal(401), "token")).toEqual({ key: "signIn.keyWrong" });
    expect(say(signInProblem(refusal(401), "token"))).toBe("这个密钥不对。看看有没有多复制了空格或换行；自己装的，再对一下 init/admin-credentials.txt 里的那一行。");
  });

  it("does not say which of account and password was wrong", () => {
    expect(signInProblem(refusal(401), "password")).toEqual({ key: "signIn.passwordWrong" });
    expect(say(signInProblem(refusal(401), "password"))).toContain("账号或密码不对");
  });

  it("says how long to wait when guesses are being counted", () => {
    expect(signInProblem(refusal(429), "token")).toEqual({ key: "signIn.locked" });
    expect(signInProblem(refusal(429), "password")).toEqual({ key: "signIn.locked" });
    expect(say(signInProblem(refusal(429), "token"))).toContain("15 分钟");
  });

  it("tells no answer at all from an answer that was not yes", () => {
    expect(signInProblem(new TypeError("Failed to fetch"), "token")).toEqual({ key: "signIn.offline" });
    expect(signInProblem(refusal(502), "token")).toEqual({ key: "signIn.failed", params: { reason: "HTTP 502" } });
    expect(say(signInProblem(refusal(502), "token"))).toBe("没能验证（HTTP 502）。过一会儿重试。");
  });

  it("never shows an empty bracket", () => {
    expect(signInProblem(new Error("  "), "token")).toEqual({ key: "signIn.offline" });
    expect(signInProblem(undefined, "password")).toEqual({ key: "signIn.offline" });
    expect(signInProblem(new Error("boom"), "password")).toEqual({ key: "signIn.failed", params: { reason: "boom" } });
  });
});

describe("a key the page arrived with", () => {
  it("is named by where it came from", () => {
    expect(say(refusedKeyProblem(true))).toContain("链接里的密钥已经失效");
    expect(say(refusedKeyProblem(false))).toContain("之前用的密钥已经失效");
  });
});

describe("what is checked", () => {
  it("is the key without the spaces around it", () => {
    expect(cleanKey("  abc-123 \n")).toBe("abc-123");
    expect(cleanKey("   ")).toBe("");
  });
});

describe("in every language", () => {
  it("each refusal is a sentence of its own, with the detail in it", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const lines = [
        say(signInProblem(refusal(401), "token"), locale),
        say(signInProblem(refusal(401), "password"), locale),
        say(signInProblem(refusal(429), "token"), locale),
        say(signInProblem(new TypeError("x"), "token"), locale),
        say(refusedKeyProblem(true), locale),
        say(refusedKeyProblem(false), locale),
      ];
      expect(new Set(lines).size, locale).toBe(lines.length);
      expect(say(signInProblem(refusal(500), "token"), locale), locale).toContain("HTTP 500");
      for (const line of lines) expect(line, locale).not.toMatch(/^signIn\./);
    }
  });
});

describe("who the server says this page is", () => {
  it("is signed in as an account by name, or as the holder of the operator's key", () => {
    expect(signedIn({ user: "alice", admin: false })).toBe(true);
    expect(signedIn({ user: "", admin: true })).toBe(true);
    expect(signedIn({ user: "admin", admin: true })).toBe(true);
  });

  it("is nobody when the answer names no one: nothing behind the gate is asked for", () => {
    expect(signedIn({ user: "", admin: false })).toBe(false);
    expect(signedIn({})).toBe(false);
    expect(signedIn({ user: null, admin: null })).toBe(false);
  });
});
