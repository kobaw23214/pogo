import type { ComputedRef, InjectionKey } from "vue";
import { getLocale, gt } from "@/i18n";
import type { DiveSpan, DiveTiming } from "@/api/types";
import type { TimelineCall } from "./timeline";
import type { Exchange } from "./exchanges";
import { resolveToolIdentity } from "./toolIdentity";

export interface DiveStep {
  id: string;
  kind: "observe" | "act" | "finish" | "decision" | "pause";
  label: string;
  atMs: number;
  totalMs: number;
  executionMs: number;
  modelMs: number;
  firstMs?: number;
  afterMs?: number;
  ttfbMs?: number;
  thinkingMs?: number;
  outputMs?: number;
  inputTokens?: number;
  outputTokens?: number;
  reasoningTokens?: number;
  cacheRead?: number;
  captureMs?: number;
  waitMs?: number;
  model?: string;
  status?: "failed" | "cancelled" | "rejected";
  attempt?: number;
  httpAttempts?: number;
}

export const viewCounters = ["repeat_reads", "static_reads", "motion_reads", "coalesced_reads", "read_limits", "zoomed_view"] as const;
type ViewCounters = Partial<Record<typeof viewCounters[number], number>>;

export interface DiveReport {
  views?: ViewCounters;
  totalMs: number;
  modelMs: number;
  modelCalls: number;
  firstMs: number;
  afterMs: number;
  observeMs: number;
  actMs: number;
  pauseMs?: number;
  otherMs: number;
  steps: DiveStep[];
  legacy: boolean;
  partial: boolean;
}

export const diveReportKey: InjectionKey<ComputedRef<DiveReport | undefined>> = Symbol("diveReport");
export const diveRows: InjectionKey<ComputedRef<Map<string, DiveStep>>> = Symbol("diveRows");
const units = new Map<string, Intl.NumberFormat>();
export function formatDiveMs(ms: number) {
  if (!Number.isFinite(ms) || ms < 0) return "–";
  const unit = ms < 1000 ? "millisecond" : "second";
  const locale = getLocale();
  const key = locale + unit;
  let fmt = units.get(key);
  if (!fmt) {
    fmt = new Intl.NumberFormat(locale, { style: "unit", unit, unitDisplay: "short", maximumFractionDigits: unit === "second" ? 2 : 0 });
    units.set(key, fmt);
  }
  return fmt.format(unit === "second" ? ms / 1000 : ms);
}

function valid(x?: number): x is number { return x !== undefined && Number.isSafeInteger(x) && x >= 0; }
const observes = new Set(["observe", "watch", "wait_for", "list_apps", "list_windows", "active_window", "list_devices", "device_info", "status"]);
const verbLabels = new Map([
  ["type", "computer.write"], ["insert", "computer.write"], ["set_value", "computer.write"],
  ["press", "computer.keyboard"], ["hotkey", "computer.keyboard"], ["invoke", "computer.invoke"],
  ["wheel", "computer.scroll"], ["scroll", "computer.scroll"], ["point", "computer.point"],
  ["click", "diveTiming.click"], ["double_click", "diveTiming.doubleClick"], ["right_click", "diveTiming.rightClick"],
  ["move", "diveTiming.move"], ["drag", "diveTiming.drag"],
]);

// Use the same public vocabulary as the work log. Never display tool input,
// arbitrary shortcut names, or text from the remote screen.
function stepLabel(call: TimelineCall) {
  const kind = (call.args as { op?: {kind?: string} } | null)?.op?.kind;
  const key = kind && verbLabels.get(kind);
  const label = key ? gt(key) : resolveToolIdentity("computer", call.args).name;
  const control = (call.result?.details as {control_key?: string} | undefined)?.control_key;
  return control && /^(?:f11|space|enter|tab|ctrl\+[lt])$/.test(control) ? label + " · " + control.toUpperCase() : label;
}

// For transcripts without a host timing record (including old imports),
// retain only known call costs. A gap is not evidence of model latency.
function fromMessages(ex: Exchange): DiveTiming | undefined {
  if (!ex.turns.some(t => t.calls.some(c => c.name === "computer"))) return;
  const steps: DiveSpan[] = [];
  let cursor = 0, partial = false;
  const start = ex.startedAt ?? 0;
  for (const t of ex.turns) {
    const calls = t.calls.filter(c => c.name === "computer");
    if (t.calls.length && !calls.length) { partial = true; continue; }
    const c = t.call, offset = Math.max(0, (t.ts ?? start) - start);
    if (valid(c?.total_ms) && c.total_ms > 0) {
      const at = Math.max(cursor, offset - c.total_ms - (calls[0]?.result?.duration_ms ?? 0));
      steps.push({ kind: "model", at_ms: at, duration_ms: c.total_ms, status: calls.length ? "accepted" : "finish",
        call_id: calls[0]?.callId, model: c.model, ttfb_ms: c.ttfb_ms, ttft_ms: c.ttft_ms,
        attempt_ms: c.attempt_total_ms, http_attempts: c.attempts, thinking_ms: c.thinking_ms,
        generation_ms: c.generation_ms, first_output_ms: c.first_output_ms,
        usage_reported: !!c.usage, ...c.usage });
      cursor = at + c.total_ms;
    }
    for (const call of calls) {
      const ms = call.result?.duration_ms;
      const action = (call.args as { action?: string } | undefined)?.action;
      if (!valid(ms)) partial = true;
      const at = Math.max(cursor, offset - (ms ?? 0));
      steps.push({ kind: observes.has(action ?? "") ? "observe" : "act", at_ms: at, duration_ms: ms ?? 0,
        call_id: call.callId, status: call.result?.is_error ? "failed" : undefined });
      cursor = at + (ms ?? 0);
    }
  }
  const total = Math.max(cursor, (ex.endedAt ?? start) - start);
  return { run_id: ex.user?.runId ?? "", steps, total_ms: total, legacy: true, partial };
}

// Counters are task totals repeated on every read, except the one-frame
// zoom flag. Do not count snapshots twice when reconnecting or add these
// counts to the wall-time breakdown.
function recordView(report: DiveReport, step: DiveStep, call: TimelineCall) {
  const detail = call.result?.details as Record<string, unknown> | undefined;
  if (!detail?.full_desktop) return;
  for (const key of viewCounters) {
    const n = detail[key];
    if (key === "zoomed_view" && n === true) {
      step.label = gt("diveTiming.zoomLabel");
      const counters = report.views ??= {};
      counters[key] = (counters[key] ?? 0) + 1;
    } else if (key !== "zoomed_view" && typeof n === "number" && valid(n) && n > 0) {
      const counters = report.views ??= {};
      counters[key] = Math.max(counters[key] ?? 0, n);
    }
  }
}

function addModel(step: DiveStep, m: DiveSpan) {
  step.modelMs = m.duration_ms;
  step.model = m.model;
  step.attempt = m.attempt;
  step.httpAttempts = m.http_attempts;
  const finalAttempt = m.attempt_ms || m.duration_ms;
  if (m.ttft_ms && m.ttft_ms <= finalAttempt && finalAttempt <= m.duration_ms) {
    step.firstMs = m.ttft_ms;
    step.afterMs = finalAttempt - m.ttft_ms;
  }
  step.ttfbMs = m.ttfb_ms;
  step.thinkingMs = m.thinking_ms;
  step.outputMs = m.generation_ms;
  if (m.usage_reported) {
    step.inputTokens = m.input ?? 0;
    step.outputTokens = m.output ?? 0;
    step.reasoningTokens = m.reasoning;
    step.cacheRead = m.cache_read;
  }
}

export function diveReport(ex: Exchange): DiveReport | undefined {
  if (!ex.finished) return;
  const recorded = ex.user?.diveTiming;
  const data = recorded?.run_id && recorded.run_id === ex.user?.runId ? recorded : fromMessages(ex);
  if (!data || !valid(data.total_ms) || !data.total_ms || !Array.isArray(data.steps) || !data.steps.length) return;
  const calls = new Map(ex.turns.flatMap(t => t.calls.filter(c => c.name === "computer").map(c => [c.callId, c] as const)));
  const report: DiveReport = { totalMs: data.total_ms, modelMs: 0, modelCalls: 0, firstMs: 0, afterMs: 0, observeMs: 0,
    actMs: 0, pauseMs: 0, otherMs: 0, steps: [], legacy: !!data.legacy, partial: !!data.partial };
  const pending = new Map<string, DiveStep>();
  let cursor = 0;
  // Pauses are recorded around the user's wait. An in-flight model call or
  // tool may drain at its start. Count each millisecond only once.
  for (const [i, s] of [...data.steps].sort((a, b) => a.at_ms - b.at_ms).entries()) {
    if (!valid(s.at_ms) || !valid(s.duration_ms)) { report.partial = true; continue; }
    const at = Math.max(cursor, s.at_ms);
    const end = Math.min(data.total_ms, s.at_ms + s.duration_ms);
    const duration = Math.max(0, end - at);
    if (duration !== s.duration_ms && s.kind !== "pause") report.partial = true;
    cursor = Math.max(cursor, end);
    const step: DiveStep = { id: "dive-" + i, atMs: at, label: "", kind: "decision", totalMs: duration, executionMs: 0, modelMs: 0 };
    if (s.kind === "pause") {
      step.kind = "pause";
      step.label = gt("diveTiming.pause");
      report.pauseMs = (report.pauseMs ?? 0) + duration;
    } else if (s.kind === "model") {
      addModel(step, { ...s, duration_ms: duration });
      step.kind = s.status === "finish" ? "finish" : "decision";
      step.label = gt("diveTiming." + (s.status === "unattributed" ? "unattributed" : step.kind));
      if (s.status === "rejected" || s.status === "cancelled") step.status = s.status;
      if (s.status === "error") step.status = "failed";
      if (s.status === "accepted" && s.call_id) pending.set(s.call_id, step);
      report.modelMs += duration;
      report.firstMs += step.firstMs ?? 0;
      report.afterMs += step.afterMs ?? 0;
      report.modelCalls++;
    } else if (s.kind === "observe" || s.kind === "act") {
      const call = s.call_id ? calls.get(s.call_id) : undefined;
      const prior = s.call_id && pending.get(s.call_id);
      const target = prior || step;
      target.id = s.call_id || step.id;
      target.kind = s.kind;
      target.label = call ? stepLabel(call) : gt("diveTiming." + s.kind);
      if (s.kind === "observe" && call) recordView(report, target, call);
      target.totalMs = target.modelMs + duration;
      target.executionMs = duration;
      target.captureMs = s.capture_ms;
      target.waitMs = s.wait_ms;
      if (s.status === "failed" || call?.result?.is_error) target.status = "failed";
      if (s.kind === "observe") report.observeMs += duration;
      else report.actMs += duration;
      if (prior && s.call_id) { pending.delete(s.call_id); continue; }
    } else { report.partial = true; continue; }
    report.steps.push(step);
  }
  report.otherMs = Math.max(0, report.totalMs - report.modelMs - report.observeMs - report.actMs - (report.pauseMs ?? 0));
  return report.steps.length ? report : undefined;
}
