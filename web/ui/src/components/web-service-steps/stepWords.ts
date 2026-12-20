import { gt } from "@/i18n";
import { reasonOf } from "@/api/webServiceErrors";
import { counted, type BriefError, type BriefFailure } from "@/agent/webServiceSteps";
import { versionName } from "@/components/web-services/versionLabel";

// The sentences under a Web service's step (ui-details 54), fetched with the
// first step that has one: why a call did not work, said by its code as the
// panel says it; the server's own words only where the page has none.

const say = (key: string, params: Record<string, unknown> = {}) => gt(`webServiceSteps.${key}`, params);
const strings = (value: unknown): string[] => Array.isArray(value) ? value.filter((item): item is string => typeof item === "string" && item.trim() !== "") : [];
const number = (value: unknown): number => typeof value === "number" && Number.isFinite(value) ? value : 0;
const baseName = (path: string) => path.split("/").pop() || path;

/** Why a call was refused, in a sentence: "这期间服务已经更新到 v8.0.0，改过 EnrichService.java。…" */
export function refusalNote(error: BriefError): string {
  const details = error.details ?? {};
  switch (error.code) {
    case "VERSION_STALE": {
      // The newest version by what it is called (versionLabel.ts); a refusal from before labels gives its number.
      const latest = typeof details.latest_label === "string" && details.latest_label ? details.latest_label : versionName(undefined, number(details.latest));
      const changed = strings(details.changed), all = changed.length + number(details.omitted);
      if (!latest) break;
      // The version the copy was made of keeps only its record, or its name (pogo/webunit/records.go): no files are known of it,
      // so what changed since cannot be told. Said as the version page says it.
      // An Agent's step reads the workspace path's based_on_kept; base_kept (the panel's) is not met here today, and is read in case.
      const kept = details.based_on_kept ?? details.base_kept;
      const base = typeof details.based_on_label === "string" && details.based_on_label ? details.based_on_label
        : typeof details.base_label === "string" && details.base_label ? details.base_label : versionName(undefined, number(details.based_on ?? details.base));
      if (!changed.length && base && (kept === "record" || kept === "name")) return say("note.staleKept", { n: latest, why: gt(`webServicePanel.versions.${kept === "record" ? "baseRecord" : "baseGone"}`, { n: base }) });
      if (!changed.length) return say("note.staleBare", { n: latest });
      const files = changed.slice(0, 3).map(baseName).join(gt("webServicePanel.listSeparator"));
      return all > 3 ? say("note.staleMore", { n: latest, files, count: all }) : say("note.stale", { n: latest, files });
    }
    case "CHECKOUT_CONFLICT":
      return say(details.reason === "edited" ? "note.edited" : "note.foreign", { folder: typeof details.project_root === "string" ? details.project_root : "" });
    case "MANIFEST_INVALID": {
      const problems = strings(details.problems);
      if (problems.length) return counted("note.manifest", problems.length, { first: problems[0] });
      break;
    }
    case "CONFIRMATION_UNAVAILABLE": return say("note.unattended");
    case "REQUEST_DECIDED": return say("note.decided");
    case "QUOTA_EXCEEDED":
      if (details.scope === "requests") return say("note.requests", { current: number(details.current), limit: number(details.limit) });
      break;
    case "PROFILE_UNAVAILABLE": {
      const allowed = strings(details.allowed), command = typeof details.command === "string" ? details.command : "";
      if (allowed.length && command) return say("note.commands", { commands: allowed.join(gt("webServicePanel.listSeparator")), command });
      break;
    }
  }
  const reason = reasonOf(error.code, details);
  return reason ? say("note.other", { reason }) : say("note.raw", { message: error.message || error.code });
}

/** A test that did not pass, named the way it is read: "UploadTest.keepsNameWithoutExtension". */
export function testName(failure: BriefFailure): string {
  const suite = (failure.suite ?? "").replace(/\.(py|js|mjs|cjs|ts|tsx|jsx|java|go|rb)$/i, "").split(/[./]/).filter(Boolean).pop() ?? "";
  return suite && !failure.name.startsWith(suite) ? `${suite}.${failure.name}` : failure.name;
}

/** The lines of an excerpt, the word for an error told apart (board 54: "错误" in red). */
export function excerptPieces(line: string): { text: string; bad: boolean }[] {
  const match = /(\[ERROR\]|\berror\b|\bERROR\b|错误|FAIL\b)/i.exec(line);
  return match ? [{ text: line.slice(0, match.index), bad: false }, { text: match[0], bad: true }, { text: line.slice(match.index + match[0].length), bad: false }] : [{ text: line, bad: false }];
}

/** The last lines that say what went wrong: at most twelve, without the empty ones at the end. */
export function excerptLines(excerpt: string): string[] {
  const lines = excerpt.replace(/\r/g, "").replace(/\n+$/, "").split("\n");
  return lines.slice(-12);
}
