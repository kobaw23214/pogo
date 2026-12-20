// What became of an import (ui-details 63 ③), line by line: what was added,
// what was there, what became of the files that are different, the lists of
// versions, how much it grew; and, of a local repository, what builds may miss.
import type { ImportResult, LocalSkipWhy } from "@/api/webDependencies";
import { sayBytes, sayNames, type Words } from "./amounts";

/** Of what a local repository had, what builds may miss: the rest is what
 *  Maven and Go keep for themselves, and the like. */
const MISSED: readonly LocalSkipWhy[] = ["snapshot", "outside", "unknown", "npm-cache"];

export interface OutcomeLine {
  ok: boolean;
  text: string;
}

/** `base`: the import went into the base library, which is what grew. */
export function importLines(t: Words, locale: string, done: ImportResult, base = false): OutcomeLine[] {
  const say = (key: string, params: Record<string, unknown>, n: number) => t(`webServiceSettings.cache.importing.${key}`, params, n);
  const count = (n: number) => new Intl.NumberFormat(locale).format(n);
  const lines: OutcomeLine[] = [{ ok: true, text: say("added", { n: count(done.added) }, done.added) }];
  if (done.present) lines.push({ ok: true, text: say("present", { n: count(done.present) }, done.present) });
  const took = done.took ?? 0;
  const differ = took + done.kept;
  const which = took && done.kept ? "differedBoth" : took ? "differedTook" : "differedKept";
  if (differ) lines.push({ ok: true, text: say(which, { n: count(differ), took: count(took), kept: count(done.kept) }, differ) });
  if (done.merged) lines.push({ ok: true, text: say("merged", { n: count(done.merged) }, done.merged) });
  if (done.bytes > 0) lines.push({ ok: true, text: say(base ? "grownBase" : "grown", { size: sayBytes(t, locale, done.bytes) }, 1) });
  const missed = (done.local?.skipped ?? []).filter((skip) => MISSED.includes(skip.why));
  if (missed.length) {
    const each = missed.map((skip) => t(`webServiceSettings.cache.reviewing.local.missed.${skip.why}`, { n: count(skip.count) }, skip.count));
    lines.push({ ok: false, text: say("leftOut", { list: sayNames(each, locale, each.length) }, 1) });
  }
  return lines;
}
