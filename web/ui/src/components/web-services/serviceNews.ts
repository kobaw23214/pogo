// What becomes of a standing service by itself, as a system notification
// (ui-details 58, 61; the unit line's 2.3): it stopped and is not started
// again, a new version did not start and an earlier one runs again, putting
// its data back was cut short, or a version that was accepted was not put into
// use. One whose time ran out is told on its page only. Someone looking at the
// page sees it in the Web services panel and on its button in the rail; a
// page that is not looked at asks for the account's notices instead, every
// fifteen seconds, the way a background task's runs are asked for
// (agent/awayNews.ts), with notify=1 so that the account's webhook does not
// tell the same thing meanwhile. What was there when it began asking is not
// news. Where the Agent on the service was asked to look into it
// (web/web_units_wake.go), the notification says so, and opens that
// conversation; elsewhere it opens the service in the panel. A notice whose
// conversation is still being found waits for the next ask, a few moments at
// most.
import { serviceReason } from "@/api/webServiceErrors";
import type { UnitNotice } from "@/api/webUnits";
import { NEWS_POLL_MS } from "@/agent/awayNews";
import { clip, type Notice, type NotifyKind } from "@/agent/notifications";
import { gt } from "@/i18n";
import { sentence, sentences } from "./troubleWords";
import { versionName } from "./versionLabel";

/** How several of them are counted in one notification: "2 个停了，1 个退回了上一版。" */
const COUNTED: Record<string, string> = {
  "gave-up": "webServicePanel.notice.countGaveUp", "rolled-back": "webServicePanel.notice.countRolledBack",
  "restore-interrupted": "webServicePanel.notice.countRestore", "not-used": "webServicePanel.notice.countNotUsed",
};

/**
 * The notice for one (ui-details 58, 61), or null for a kind that is not told: a service whose time ran
 * out says so on its page only. "行情抓取 · 停了，没有再拉起" over "第 2 版 · 内存不够，被停掉了。代码讲解正在
 * 排查。" A click goes to the conversation its Agent looks into it in, else to the service in the panel.
 * agent is the name of the Agent the page's services are on.
 */
export function serviceNotice(notice: UnitNotice, kind: NotifyKind, agent = ""): Notice | null {
  // A version an Agent proposed while nobody was there to ask, or anything else it asked for then: it waits
  // for the owner (webunit.NoticeProposed, webunit.NoticeAsked). "扩线原料 · 等你确认" over "Web 服务 · 申请重启"
  // (board 60（二）H).
  if (notice.kind === "proposed" || notice.kind === "asked") {
    const what = gt(notice.kind === "proposed" ? "webServiceAsk.notice.proposed" : "webServiceAsk.notice.asked");
    const asked = notice.kind === "asked" && notice.ask ? gt("webServiceAsk.notice.askedWhat", { verb: gt(`webServiceAsk.verb.${["create", "start", "stop", "restart", "activate", "rename", "configure", "secret"].includes(notice.ask) ? notice.ask : "other"}`) }) : "";
    return {
      key: `service:${notice.id}`, kind, what, tally: "webServicePanel.notice.tally",
      title: gt("notify.title", { agent: notice.name.trim() || gt("webServicePanel.notice.service"), what }),
      body: clip([gt("webServicePanel.notice.service"), notice.version ? gt("webServicePanel.version", { n: versionName(notice.version_label, notice.version) }) : "", asked].filter(Boolean).join(" · ")),
      sessionId: "", service: notice.unit_id,
    };
  }
  // Putting its data back was cut short by a restart of the main program: it stays stopped until someone
  // acts (the unit line's 11.1). Its reason says so too, under any kind.
  const event = notice.kind === "restore-interrupted" || notice.reason?.code === "RESTORE_INTERRUPTED" ? "restore-interrupted" : notice.kind;
  const what = event === "restore-interrupted" ? gt("webServicePanel.notice.restoreInterrupted")
    : event === "gave-up" ? gt("webServicePanel.notice.gaveUp")
      : event === "rolled-back" ? gt("webServicePanel.notice.rolledBack")
        : event === "not-used" ? gt("webServicePanel.notice.notUsed")
          : "";
  if (!what) return null;
  const reason = notice.reason && event !== "restore-interrupted" ? serviceReason(notice.reason) : "";
  // Versions by what they are called (versionLabel.ts).
  const version = versionName(notice.version_label, notice.version), back = versionName(notice.restored_version_label, notice.restored_version);
  const said = event === "restore-interrupted" ? gt("webServicePanel.notice.restoreAgain")
    : event === "rolled-back" && version && back && reason ? gt("webServicePanel.notice.rolledBackBody", { n: version, back, reason })
      : event === "not-used" && version && back && reason ? gt("webServicePanel.notice.notUsedBody", { n: version, back, reason })
        : version && reason ? gt("webServicePanel.notice.versionReason", { n: version, reason })
          : reason || (version ? gt("webServicePanel.version", { n: version }) : "");
  const wake = notice.wake?.state;
  const looking = wake === "asking" || wake === "asked" || wake === "looking";
  const asked = wake === "asked" || wake === "looking" || wake === "done" ? notice.wake?.session ?? "" : "";
  // Told after the run is over (a short one, between two asks): it says so.
  const agentSays = looking ? gt("webServicePanel.notice.agentLooking", { agent: agent || "Agent" })
    : wake === "done" ? gt("webServicePanel.notice.agentDone", { agent: agent || "Agent" })
      : wake === "capped" ? gt("webServicePanel.notice.agentCapped", { n: notice.wake?.limit ?? "" })
        : "";
  return {
    key: `service:${notice.id}`,
    kind,
    what,
    count: COUNTED[event] ? gt(COUNTED[event]) : what,
    family: "webServicePanel.notice.tally",
    title: gt("notify.title", { agent: notice.name.trim() || gt("webServicePanel.notice.service"), what }),
    body: clip(sentences([said, agentSays].filter(Boolean).map(sentence))),
    sessionId: asked,
    service: asked ? undefined : notice.unit_id,
  };
}

/** How long a notice whose conversation is still being found waits to be told: the next ask has it. */
export const WAKE_SETTLING_MS = 30_000;

export interface ServiceWatchDeps {
  /** The Agent's services' notices, newest first. */
  notices(signal: AbortSignal): Promise<readonly UnitNotice[]>;
  push(notice: Notice | null): void;
  /** Notifications on, for what the account's webhook tells too: a conversation that waits or one that is done. */
  wanted(): boolean;
  /** The kind a notice is counted as: one of those the user has on. */
  kind(): NotifyKind;
  later(run: () => void, ms: number): unknown;
  cancel(handle: unknown): void;
  /** The time, as Date.now() says it. */
  now?(): number;
  /** The name of the Agent the services are on. */
  agent?(): string;
}

export function createServiceWatch(deps: ServiceWatchDeps) {
  /** Notices there were when asking began, or told since. */
  const seen = new Set<string>();
  let primed = false, away = false, off = false;
  let timer: unknown;
  let asking: AbortController | null = null;

  /** The Agent is being asked, and in which conversation is not known yet: told at the next ask, with it. */
  const settling = (notice: UnitNotice) => notice.wake?.state === "asking" && (deps.now?.() ?? Date.now()) - Date.parse(notice.at) < WAKE_SETTLING_MS;
  function take(notices: readonly UnitNotice[], tell: boolean) {
    for (const notice of [...notices].reverse()) {
      if (seen.has(notice.id) || tell && settling(notice)) continue;
      seen.add(notice.id);
      if (tell) deps.push(serviceNotice(notice, deps.kind(), deps.agent?.() ?? ""));
    }
  }
  function schedule(ms = NEWS_POLL_MS) {
    if (timer === undefined && away && !off && deps.wanted()) timer = deps.later(tick, ms);
  }
  async function tick() {
    timer = undefined;
    if (!away || off || !deps.wanted()) return;
    const controller = new AbortController();
    asking = controller;
    try {
      const notices = await deps.notices(controller.signal);
      if (asking === controller && away) { take(notices, primed); primed = true; }
    } catch (cause) {
      // A deployment without Web services, or a server from before notices: nothing to ask for on this page.
      const status = (cause as { status?: number } | undefined)?.status;
      if (status === 404 || status === 405 || status === 503) off = true;
    }
    if (asking === controller) asking = null;
    schedule();
  }
  /** The user stopped looking at the page. The first look is at once: what is there then is not news. */
  function leave() {
    if (away) return;
    away = true;
    primed = false;
    schedule(0);
  }
  /** Looking again: the panel and its button say what became of each. */
  function back() {
    away = false;
    if (timer !== undefined) deps.cancel(timer);
    timer = undefined;
    asking?.abort();
    asking = null;
  }
  return { leave, back, dispose: back };
}
