import { useI18n } from "vue-i18n";
import { serviceReason } from "@/api/webServiceErrors";
import { buildOver, type BuildRun, type BuildStep, type UnitPreviewMark, type UnitVersion } from "@/api/webUnits";
import { formatDay, formatDuration, formatRelativeShort, formatRelativeTime } from "@/agent/timeText";
import { baseStatus, itemVersionName, languageName, serviceBuilding, serviceStatus, serviceSwapping, stepSeconds, timeLeft, upFor, versionTrouble, type ServiceItem } from "./model";
import { versionName } from "./versionLabel";

/** Who a row's second line names, and what its owner has seen already (ui-details 50). */
export interface RowWho {
  /** What the Agent on the services is called. */
  agent: string;
  /** A notice shown already is not said again. */
  seen?: (id: string) => boolean;
}

/** The sentences the panel makes of a service, in one place: a row, its name to a screen reader and the top of its page say the same. */
/** Failed health checks in a row after which the server says a service does not answer (webservice/manager.go). */
const HEALTH_FAILURES = 3;

export function useServiceWords() {
  const { t, locale } = useI18n();
  const say = (key: string, params: Record<string, unknown> = {}, count?: number) => count === undefined ? t(`webServicePanel.${key}`, params) : t(`webServicePanel.${key}`, params, count);

  /** A version as a line names it: what it is called (versionLabel.ts). */
  const versionWord = (label: string) => say("version", { n: label });
  /** A sentence with a name in it, spaced where the name's Latin letters or digits meet Chinese ("走查 S29-1 的预览在跑"). */
  const named = (text: string) => locale.value.startsWith("zh")
    ? text.replace(/([A-Za-z0-9])(?=\p{Script=Han})/gu, "$1 ").replace(/(\p{Script=Han})(?=[A-Za-z0-9])/gu, "$1 ")
    : text;
  const language = (item: { profile: string; profileVersion: string }) => languageName(item.profile, item.profileVersion);
  const stateWord = (item: ServiceItem) => say(`state.${serviceStatus(item).key}`);

  /** "还剩 23 小时", "时间到了" */
  function leftWord(stamp: string | undefined, now: number): string {
    if (!stamp) return "";
    const left = timeLeft(stamp, now);
    return left ? say(`left.${left.unit}`, { n: left.n }, left.n) : say("left.over");
  }
  function upWord(stamp: string | undefined, now: number): string {
    const since = Date.parse(stamp ?? "");
    if (since > 0 && now - since < 60_000) return say("line.started", { time: formatRelativeShort(since, now, locale.value) });
    const up = upFor(stamp, now);
    return up ? say(`up.${up.unit}`, { n: up.n }, up.n) : "";
  }

  /** A build step's name: its own words for the four the panel knows, the command for the rest. */
  function stepName(step: BuildStep, steps: readonly BuildStep[]): string {
    if (step.kind === "source" || step.kind === "start") return say(`build.step.${step.kind}`);
    if (step.kind === "test") return steps.filter(other => other.kind === "test").length > 1 ? say("build.step.testN", { n: steps.filter(other => other.kind === "test").indexOf(step) + 1 }) : say("build.step.test");
    const own = steps.filter(other => other.kind === "build");
    return own.length > 1 ? say("build.step.buildN", { n: own.indexOf(step) + 1 }) : say("build.step.build");
  }
  const runningStep = (run: BuildRun | undefined): BuildStep | undefined => run && !buildOver(run) ? run.steps.find(step => step.state === "running") : undefined;

  /**
   * The one thing that last happened, for a row, and the colour it is said in. `brief` is a phone's: which step is built, and
   * when it started, are for its page. With `who`, the second phase's lines too (ui-details 50): one thing only, in this order —
   * a version waits for its owner; something went wrong (and the Agent looks into it, said in red); a build; it went back to
   * the version before (in amber, until that was seen); a preview runs; how it usually is.
   */
  function rowNews(item: ServiceItem, now: number, brief = false, who?: RowWho): { text: string; tone: "" | "red" | "amber" } {
    const base = baseStatus(item), a = item.activation, unit = item.unit;
    const said = (text: string, tone: "" | "red" | "amber" = "") => ({ text, tone });
    if (who?.agent && item.awaiting && item.latest > item.version) return said(named(say("line.proposed", { agent: who.agent, n: item.latestLabel })));
    const lately = who ? unit?.lately : undefined;
    if (lately?.looking && who?.agent && (lately.kind === "gave-up" || lately.kind === "restore-interrupted") && !serviceBuilding(item))
      return said(named(say(lately.kind === "gave-up" ? "line.stoppedLooking" : "line.restoreLooking", { agent: who.agent })), "red");
    if (serviceBuilding(item)) {
      const step = brief ? undefined : runningStep(item.build), n = a?.version ? itemVersionName(item, a.version) : "";
      if (n && step && item.build) return said(say("line.buildingStep", { n, step: stepName(step, item.build.steps) }));
      if (n) return said(say("line.building", { n }));
      return said(step && item.build ? say("line.buildingNow", { step: stepName(step, item.build.steps) }) : "");
    }
    if (a?.state === "restoring") return said(say("line.restoring", { n: itemVersionName(item, a.version) }));
    if (a && a.version !== item.version && serviceSwapping(item)) return said(say("line.swapping", { n: itemVersionName(item, a.version) }));
    // That it was not built is what the row says at its end; why is said where there is more to it.
    if (base.key === "notBuilt" && item.error?.code === "BUILD_FAILED") return said("");
    if (base.key === "failed" || base.key === "notBuilt" || base.key === "unresponsive") return said(serviceReason(item.error));
    if (lately?.kind === "rolled-back" && lately.version && lately.restored_version && !who?.seen?.(lately.id))
      return said(say("line.wentBack", { n: versionName(lately.version_label, lately.version), m: versionName(lately.restored_version_label, lately.restored_version) }), "amber");
    const preview = who ? unit?.preview : undefined;
    if (who && preview && preview.count > 0) return said(previewWord(preview, who));
    if (item.kind === "unit" && item.version > 0 && item.latest > item.version) return said(say("line.newer", { n: item.latestLabel }));
    if (base.key === "running" && item.startedAt && !brief) return said(say("line.started", { time: formatRelativeShort(Date.parse(item.startedAt), now, locale.value) }));
    return said("");
  }
  const eventWord = (item: ServiceItem, now: number, brief = false, who?: RowWho) => rowNews(item, now, brief, who).text;
  /** What colour the second line is said in. */
  const subTone = (item: ServiceItem, now: number, who: RowWho) => rowNews(item, now, false, who).tone;

  /** "代码讲解的预览在跑": whose, where there is one; how many, where there are more. */
  function previewWord(preview: UnitPreviewMark, who: RowWho): string {
    if (preview.count > 1) return say("line.previews", { n: preview.count }, preview.count);
    if (preview.agent && who.agent) return named(say("line.previewOf", { who: who.agent }));
    if (preview.account) return named(say("line.previewOf", { who: preview.account }));
    return say(preview.agent ? "line.previewAgent" : "line.previewMine");
  }

  /** The line under a service's name. `brief` is a phone's: the last part only where there is room for one. */
  function subLine(item: ServiceItem, now: number, brief = false, who?: RowWho): string {
    const { text: event, tone } = rowNews(item, now, brief, who);
    // Something that went wrong, or a way back, says which version itself.
    if (tone) return [language(item), event].join(" · ");
    if (item.kind === "site") {
      const failed = baseStatus(item).key === "failed" || baseStatus(item).key === "notBuilt";
      const parts = [language(item), event || (brief ? "" : say("line.withConversation"))];
      if (!failed) parts.push(leftWord(item.expiresAt, now));
      return parts.filter(Boolean).join(" · ");
    }
    const version = item.version > 0 ? versionWord(item.versionLabel) : "";
    return (brief && event ? [language(item), event] : [language(item), version, event]).filter(Boolean).join(" · ");
  }

  /** A row as one sentence for a screen reader: name, how it is, what it is written in, which version. */
  const rowLabel = (item: ServiceItem, now: number, who?: RowWho) => [item.name, stateWord(item), subLine(item, now, false, who)].filter(Boolean).join(say("separator"));

  /** How long it has been going on, from a second up. */
  const waited = (since: string, now: number) => formatDuration(Math.max(1000, now - Date.parse(since)), locale.value);

  /**
   * The line under "正在运行" at the top of a service's page (ui-details 58): which version, and what
   * goes on with it. `startLimit` is how long a start may take, in seconds, where it is known.
   */
  function statusLine(item: ServiceItem, now: number, startLimit = 0): string {
    const base = baseStatus(item), a = item.activation;
    const version = item.version > 0 ? versionWord(item.versionLabel) : "";
    if (a?.state === "restoring") return say("line.restoring", { n: itemVersionName(item, a.version) });
    // Putting another version in its place: the one that runs is still this one, and says so first.
    if (a && serviceSwapping(item) && a.version !== item.version) return [version, say("overview.swapping", { n: itemVersionName(item, a.version), seconds: waited(a.at, now) })].filter(Boolean).join(" · ");
    switch (base.key) {
      case "running": return [version, upWord(item.startedAt, now)].filter(Boolean).join(" · ");
      case "unresponsive": return [version, unhealthy(item)].filter(Boolean).join(" · ");
      case "starting": {
        // Since the start was asked for: the version being put in place, or the start of this one.
        const since = a?.at ?? item.startedAt, time = since ? waited(since, now) : "";
        // The limit in seconds, as the settings set it ("最多等 120 秒").
        return [version, time ? say(startLimit > 0 ? "overview.waitedUpTo" : "overview.waited", { time, limit: say("config.seconds", { n: startLimit }, startLimit) }) : ""].filter(Boolean).join(" · ");
      }
      default: return version;
    }
  }
  /**
   * Why it does not answer. The server calls a service that answered before unresponsive after
   * HEALTH_FAILURES checks in a row have failed (webservice.Manager), and says which path it asks.
   */
  function unhealthy(item: ServiceItem): string {
    if (item.error?.code !== "HEALTH_CHECK_FAILED" || item.state !== "degraded") return serviceReason(item.error);
    const path = (item.unit?.last_health_check ?? item.site?.last_health_check)?.relative_path || "/";
    return say("overview.unhealthyTimes", { path, n: HEALTH_FAILURES });
  }
  /** "出错了：内存不够，被停掉了" — how it is, and why when that is bad news. */
  function headline(item: ServiceItem): string {
    const base = baseStatus(item), word = say(`state.${base.key}`);
    if (item.phase === "deleting") return say("state.deleting");
    return (base.key === "failed" || base.key === "notBuilt" && item.error?.code !== "BUILD_FAILED") && item.error ? say("overview.because", { state: word, reason: serviceReason(item.error) }) : word;
  }

  // ── versions and builds ───────────────────────────────────────────────────
  const when = (stamp: string, now = Date.now()) => formatRelativeTime(Date.parse(stamp), now, locale.value);
  const day = (stamp: string) => formatDay(Date.parse(stamp), Date.now(), locale.value);
  const seconds = (value: number | null | undefined) => value === null || value === undefined ? "" : formatDuration(value * 1000, locale.value) || say("underASecond");
  const stepTime = (step: BuildStep, now: number) => seconds(stepSeconds(step, now));
  /** What a version is called: what its author wrote, or where it came from. */
  const versionTitle = (version: UnitVersion) => version.note || say(`versions.source.${["new", "import", "keep", "edit", "agent", "copy"].includes(version.source) ? version.source : "other"}`);
  /** Who made it: an Agent's are stored under the owner's name, and are the Agent's. */
  const versionBy = (version: UnitVersion, me: string) => version.source === "agent" ? say("versions.byAgent") : !version.created_by || version.created_by === me ? say("you") : version.created_by;
  /** "改了 2 个文件", or how many files a first version has. */
  function versionSize(version: UnitVersion): string {
    const changed = version.added + version.modified + version.deleted;
    return version.base === 0 && version.number === 1 || changed === 0 ? say("versions.files", { n: version.files }, version.files) : say("versions.changed", { n: changed }, changed);
  }
  /** How long it took to build, and how its tests went, where a build of it is kept. */
  function versionMade(version: UnitVersion, run: BuildRun | undefined): string[] {
    if (!run || run.reused || versionTrouble(version) || run.state !== "succeeded") return [];
    const own = run.steps.filter(step => step.kind === "build"), took = own.reduce((sum, step) => sum + (stepSeconds(step, Date.now()) ?? 0), 0);
    const tests = run.tests, all = tests ? tests.passed + tests.failed : 0;
    return [own.length ? say("versions.took", { time: seconds(took) }) : "", all ? say("versions.tested", { passed: tests!.passed, all }) : ""].filter(Boolean);
  }
  function versionFate(version: UnitVersion): string {
    const trouble = versionTrouble(version);
    if (!trouble) return "";
    if (trouble === "rolledBack") return version.outcome?.restored ? say("versions.rolledBack", { n: versionName(version.restored_label, version.outcome.restored) }) : say("versions.failed");
    if (trouble === "notBuilt") return say(version.current ? "state.notBuilt" : "versions.notBuilt");
    return say("versions.failed");
  }

  return { t, say, locale, named, versionWord, language, stateWord, leftWord, upWord, stepName, runningStep, eventWord, subLine, subTone, previewWord, rowLabel, statusLine, headline, when, day, seconds, stepTime, versionTitle, versionBy, versionSize, versionMade, versionFate };
}
