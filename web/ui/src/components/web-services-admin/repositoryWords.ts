// How the settings page says what a connection test of a repository found and
// what a build did not get (webdeps/types.go Check.Code and Problem.Code). Keys
// are below webServiceSettings.repos.
import type { RepositoryCheck, RepositoryKind, RepositoryProblem } from "@/api/webDependencies";
import { REPOSITORY_NAMES } from "./repositoryDraft";

/** ok: builds get their dependencies; warn: perhaps; bad: they do not; idle: nothing to say about that. */
export type Tone = "ok" | "warn" | "bad" | "idle";

export interface CheckWords {
  tone: Tone;
  key: string;
  params: Record<string, string | number>;
  /** A line on what that means, or on what to do about it. */
  more?: string;
}

const PLAIN: Record<string, string> = { "not-found": "notFound", timeout: "timeout", unreachable: "unreachable" };

/** `has`: what the settings that were tested have of these. */
export function checkWords(kind: RepositoryKind, check: RepositoryCheck, has: { account: boolean; private: boolean }): CheckWords {
  const params = { name: REPOSITORY_NAMES[kind], host: check.host ?? "", status: check.status ?? 0 };
  const bad = (key: string, more?: string): CheckWords => ({ tone: "bad", key: `check.${key}`, params, ...(more ? { more: `more.${more}` } : {}) });
  switch (check.code) {
    case "ok":
      return { tone: "ok", key: "check.ok", params };
    // It answers, but has not got what most have. npm shows what it is all the
    // same; of the others that is not sure.
    case "answers":
      return { tone: check.ok ? "ok" : "warn", key: check.ok ? "check.ok" : "check.answers", params, more: check.ok ? "more.answersAllTheSame" : "more.answers" };
    case "unauthorized":
      return bad(has.account ? "accountWrong" : "accountNeeded");
    case "file-host":
      // Where the files were found, which "Allow" beside it lets builds go to (62).
      return { ...bad("fileHost", "fileHost"), params: { ...params, host: check.missing_hosts?.[0] ?? check.host ?? "" } };
    case "address":
      return bad("address", has.private ? "addressEver" : "address");
    case "dns":
      // It is the name that is unknown, whatever the port.
      return check.host ? { ...bad("dns"), params: { ...params, host: check.host.replace(/:\d+$/, "") } } : bad("unreachable");
    case "tls":
      return bad("tls", "tls");
    case "not-repository":
      return bad("notRepository", "notRepository");
    case "not-configured":
      return { tone: "idle", key: "cacheOnly", params };
    default:
      if (PLAIN[check.code]) return bad(PLAIN[check.code]!);
      // Any other answer, and codes of a newer proxy.
      return check.ok ? { tone: "ok", key: "check.ok", params } : bad(check.status ? "status" : "failed");
  }
}

/** Hosts a test found files on that the draft does not allow yet. */
export function hostsToAllow(check: RepositoryCheck | undefined, allowed: readonly string[]): string[] {
  return (check?.missing_hosts ?? []).filter((host) => !allowed.includes(host));
}

const PROBLEMS = ["unauthorized", "file-host", "address", "dns", "timeout", "unreachable", "tls", "bad-answer", "mismatch", "too-large", "busy", "disk"];

/** Why a build did not get something; empty where it is not a failure. */
export function problemWords(problem: RepositoryProblem | undefined): { key: string; params: Record<string, string> } | null {
  // "stale": the copy in the cache was given out instead.
  if (!problem || problem.code === "stale" || problem.code === "not-configured") return null;
  const known = PROBLEMS.includes(problem.code) ? problem.code.replace(/-([a-z])/g, (_, letter: string) => letter.toUpperCase()) : "other";
  const key = (known === "fileHost" || known === "address" || known === "dns") && !problem.host ? "other" : known;
  return { key: `build.${key}`, params: { host: problem.host ?? "" } };
}
