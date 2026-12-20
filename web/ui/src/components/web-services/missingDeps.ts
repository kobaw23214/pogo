import { settingsPathForTab } from "@/agent/studioPresentation";
import { navigateStudio } from "@/api/platform";
import type { AvailableVersion, MissingDependency } from "@/api/webUnits";

/** Settings › Web services is to show the card of filling in when it opens, once (SettingsDialog). */
export const FILL_SEEK_KEY = "pogo:web-deps-fill";

/** The dependencies a build's page lists before "还有 N 个" (ui-details 59). */
export const SHOWN_MISSING = 3;
/** The versions of one that it lists. */
export const SHOWN_VERSIONS = 4;

type Say = (key: string, params?: Record<string, unknown>) => string;

/** What a sentence calls a package: Maven's by its artifact, the others whole. */
export function shortName(item: Pick<MissingDependency, "kind" | "name">): string {
  if (item.kind !== "maven") return item.name;
  const at = item.name.lastIndexOf(":");
  return at >= 0 ? item.name.slice(at + 1) : item.name;
}

/** The versions here that a build could take instead: not those only for another platform. */
export const usable = (item: MissingDependency): AvailableVersion[] => (item.available ?? []).filter(version => !version.elsewhere);

/** Whether a build could take something here instead of any of what it missed. */
export const canSwitch = (items: readonly MissingDependency[]): boolean => items.some(item => usable(item).length > 0);

/** Of one package, once: two misses of it (its pom and its jar, say) are one thing to change. */
function once(items: readonly MissingDependency[]): MissingDependency[] {
  const seen = new Set<string>();
  return items.filter(item => {
    const key = `${item.kind}\n${shortName(item)}`;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

/**
 * What "让 Agent 改用…" puts into the input box: which build, and of each
 * package the newest version here, or that there is none to take. The person
 * reads it before it is sent.
 */
export function switchDraft(items: readonly MissingDependency[], about: { name: string; version?: string }, say: Say): string {
  const all = once(items);
  const and = say("build.missing.draft.and");
  const changes = all.filter(item => usable(item).length).map(item => say("build.missing.draft.change", { name: shortName(item), version: usable(item)[0].version }));
  const others = all.filter(item => !usable(item).length).map(shortName);
  const head = about.version ? say("build.missing.draft.headN", { name: about.name, n: about.version }) : say("build.missing.draft.head", { name: about.name });
  const body = others.length ? say("build.missing.draft.bodyOthers", { changes: changes.join(and), others: others.join(and) }) : say("build.missing.draft.body", { changes: changes.join(and) });
  return head + body;
}

/** What "让 Agent 修" puts into the input box, of a build that did not pass for another reason. */
export function fixDraft(about: { name: string; version?: string; step: string }, say: Say): string {
  return about.version ? say("build.fixDraftN", { name: about.name, n: about.version, step: about.step }) : say("build.fixDraft", { name: about.name, step: about.step });
}

/** Settings › Web services, at the card of filling in. Only an administrator has it. */
export function openDependencyFill(): void {
  try {
    sessionStorage.setItem(FILL_SEEK_KEY, "1");
  } catch {
    // Without storage the page opens at its top, which is near enough.
  }
  void navigateStudio(settingsPathForTab("general"));
}

/** Whether Settings › Web services was asked to show the card of filling in; asking is used up. */
export function takeFillSeek(): boolean {
  try {
    const asked = sessionStorage.getItem(FILL_SEEK_KEY) === "1";
    sessionStorage.removeItem(FILL_SEEK_KEY);
    return asked;
  } catch {
    return false;
  }
}
