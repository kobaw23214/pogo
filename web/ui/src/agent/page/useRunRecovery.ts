import { computed, provide, watch } from "vue";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import { runOutcome } from "../runOutcome";
import { runUnconfirmedKey } from "../unattended";
import { runFallbackKey } from "../resumeLater";
import { planPolicyKey } from "../planDecision";
import { toast } from "@/components/base/toast";
import { defaultGroupName, openAllowRules, ruleEffect, ruleRefusal } from "../allowRules";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { CommandsApi } from "./useCommands";
import type { ComposerReferencesApi } from "./useComposerReferences";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi, "stream" | "current" | "busy" | "t" | "showFlash" | "stop" | "pickerModels"> &
  Pick<RoomApi, "roomViewer"> &
  Pick<CommandsApi, "switchModel"> &
  Pick<ComposerReferencesApi, "focusComposer">;

// How the last run went, at the end of the turn it happened in (board 17), and
// the two ways on from a run that did not finish: send "continue" — what the
// page used to ask the reader to type — or switch the model first.
export function useRunRecovery(page: Needs) {
  const { stream, current, busy, t, showFlash, stop, roomViewer, switchModel, pickerModels, focusComposer } = page;

  const lastRunOutcome = computed(() => stream.switching.value ? null
    // At a limit with a backup model the conversation goes on at once
    // (web/resume_later.go): no card for the moment before that run starts.
    : !stream.run.value.active && stream.run.value.limit?.fallback ? null
    : runOutcome({
    active: stream.run.value.active,
    retry: stream.retry.value,
    lastRetry: stream.lastRetry.value,
    endReason: stream.run.value.end_reason,
    abortReason: stream.run.value.abort_reason,
    error: stream.run.value.error,
    endStatus: stream.run.value.http_status,
    limit: stream.run.value.limit,
    // A connection problem is the connection bar's to say.
    streamError: stream.connected.value ? stream.streamError.value : null,
  }));
  // Steps nobody was there to confirm, above the answer of the run they were
  // in (core-finish 5eb8698e): only once that run is over.
  provide(runUnconfirmedKey, computed(() => stream.run.value.active ? 0 : stream.run.value.unconfirmed ?? 0));
  // The backup model a limit switched to, on the line of the run that goes on with it.
  provide(runFallbackKey, computed(() => stream.run.value.active ? stream.fallback.value : null));
  // The plan card's default level: where the conversation is, and where it
  // was before plan mode (agent/planDecision.ts).
  provide(planPolicyKey, computed(() => stream.policy.value));
  // "以后都允许" and "总是拒绝" on a confirmation card: say that the rule was
  // saved, or that it was not and why (core-permissions).
  watch(() => stream.savedRule.value, rule => {
    if (!rule) return;
    const label = rule.kind === "prefix" ? (rule.prefix ?? []).join(" ") : rule.command ?? "";
    // Into a rule group since board 67: the notice names it, and 查看 opens it with the rule lit.
    const group = rule.group_name || (rule.group ? defaultGroupName(rule.group) : undefined);
    const open = () => openAllowRules(rule.group ? { group: rule.group, rule: rule.id } : undefined);
    toast(group ? t("allowRules.savedTo", { group, label }) : t(ruleEffect(rule) === "deny" ? "allowRules.denySaved" : "gateCard.ruleSaved", { label }), { action: { label: t("allowRules.view"), run: open } });
  });
  watch(() => stream.ruleNotSaved.value, refusal => {
    if (refusal) toast(t(refusal.deny ? "allowRules.denyNotSaved" : "gateCard.ruleNotSaved", { reason: ruleRefusal(refusal.reason) }), { tone: "error" });
  });
  /** Whether the reader may act on the run here: a viewer of a group cannot, nor an embedded page. */
  const canActOnRun = computed(() => !!current.value && !roomViewer.value && !isDelegatedEmbed);

  /** Resolves once no run is going, or after a while without that happening. */
  function idle(): Promise<void> {
    if (!busy.value) return Promise.resolve();
    return new Promise(resolve => {
      const timer = setTimeout(done, 10_000);
      const unwatch = watch(busy, value => { if (!value) done(); });
      function done() { clearTimeout(timer); unwatch(); resolve(); }
    });
  }
  async function retryRun(model?: string) {
    const sid = current.value;
    if (!sid || !canActOnRun.value) return;
    // A slow wait can move to another model (board 14): the run in flight
    // stops first, and the question is asked again once it has.
    if (busy.value) {
      if (!model) return;
      await stop();
      await idle();
      if (busy.value || current.value !== sid) return;
    }
    if (model) await switchModel(model);
    try {
      // The model reads "继续" as before; the mark draws it as "重试了这一轮".
      await api.send(sid, t("runNotice.continuePrompt"), undefined, undefined, undefined, undefined, true);
    } catch (err) {
      showFlash(t("agentView.flash.sendFailed", { msg: (err as Error).message }), "error");
    }
  }
  function stopRun() {
    if (canActOnRun.value && current.value) void stop();
  }
  /**
   * "立即重试" on the retry line (board 17): the wait the request is in ends
   * now, and the request it was waiting to make goes at once. Not one more
   * attempt — the count stays as it was. Nothing waiting any more (the wait
   * ended as it was pressed) is not an error: the line moves on by itself.
   */
  async function retryNow() {
    const sid = current.value;
    if (!sid || !canActOnRun.value) return;
    try {
      await api.retryNow(sid);
    } catch (err) {
      showFlash(t("runNotice.retryNowFailed", { msg: (err as Error).message }), "error");
    }
  }

  /** For the lines inside a turn that can act on its run (agent/runActions.ts). */
  const runActions = {
    canAct: canActOnRun,
    models: computed(() => pickerModels.value.map(model => ({ id: model.id }))),
    currentModel: computed(() => stream.run.value.model),
    stop: stopRun,
    retryWith: (model: string) => { void retryRun(model); },
    focusComposer,
  };

  // "取消" next to "额度用完，15:45 自动继续" (web/resume_later.go): the plan
  // goes, on every page, by the resume_changed that follows.
  async function cancelResume() {
    const sid = current.value;
    if (!sid || !canActOnRun.value) return;
    try {
      await api.cancelResume(sid);
    } catch (err) {
      showFlash(t("runNotice.cancelResumeFailed", { msg: (err as Error).message }), "error");
    }
  }

  return { lastRunOutcome, canActOnRun, retryRun, retryNow, stopRun, runActions, cancelResume };
}

export type RunRecoveryApi = ReturnType<typeof useRunRecovery>;
