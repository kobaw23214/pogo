// What the card and the dialog of filling in say of a fill's parts.
import type { FillFailure, FillSource, RepositoryKind } from "@/api/webDependencies";
import type { Words } from "./amounts";

const FAILURE_CODES = [
  "not-configured", "missing", "unresolved", "no-file", "unauthorized", "timeout", "unreachable", "dns", "tls", "error",
  "file-host", "busy", "too-large", "disk", "gone", "address", "bad-answer", "mismatch", "unreadable",
] as const;

/** Why something was not got, in the page's words where it has some. */
export function failureWords(t: Words, failure: FillFailure): string {
  return (FAILURE_CODES as readonly string[]).includes(failure.code) ? t(`webServiceSettings.fill.why.${failure.code}`, {}, 1) : failure.message;
}

/** A failure's thing as a person reads it: without the kind, which is said beside it. */
export function failureThing(failure: FillFailure): string {
  return failure.path.startsWith(`/${failure.kind}/`) ? failure.path.slice(failure.kind.length + 2) : failure.path;
}

/** A path that builds asked for, without the kind. */
export function missedThing(kind: RepositoryKind, path: string): string {
  const rest = path.startsWith(`/${kind}/`) ? path.slice(kind.length + 2) : path;
  try {
    return decodeURIComponent(rest);
  } catch {
    return rest;
  }
}

/** What one file of a fill comes to, in a line. */
export function sourceWords(t: Words, source: FillSource): string {
  const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.fill.dialog.${key}`, params, n);
  if (source.form === "unknown") return say("form.unknown");
  if (source.form === "pom") return `${say("form.pom", { about: source.about ?? "" })} · ${say("follows")}`;
  return `${say(`form.${source.form}`)} · ${say("things", { n: source.things }, source.things)}`;
}
