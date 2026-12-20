import type { RunInfo } from "@/api/types";
import type { ComputerModelIssue } from "@/api/client";

// Only the server's fixed labels may cross from model diagnostics to the UI.
// An unknown code still gets useful guidance, without exposing provider text.
const modelIssues: Record<ComputerModelIssue, string> = {
  model_schema: "computerModelSchema",
  model_vision: "computerModelVision",
  model_thinking: "computerModelThinking",
  model_tools: "computerModelTools",
  model_parameters: "computerModelParameters",
};
function knownIssue(reason?: string): reason is ComputerModelIssue {
  return typeof reason === "string" && Object.prototype.hasOwnProperty.call(modelIssues, reason);
}
export function computerModelIssueKey(reason?: string): string {
  return knownIssue(reason) ? modelIssues[reason] : "computerModelIncompatible";
}
const decisionPrefix = "computer_decision/";
export function safeComputerDetail(end: string | undefined, detail: string): string {
  if (end !== "computer_decision" || !detail || detail === legacyDecision) return detail;
  if (!detail.startsWith(decisionPrefix)) return "computer_decision";
  const code = detail.slice(decisionPrefix.length);
  if (code.startsWith("model_") && !knownIssue(code)) return decisionPrefix + "model_incompatible";
  return /^[a-z_]{1,48}$/.test(code) ? detail : "computer_decision";
}

// Older servers put local controller errors in transport_error. Recognize only
// their exact diagnostics, never fragments quoted by a provider. A status or
// limit from the provider takes precedence over this compatibility path.
const legacyDecision = "computer session requires one permitted decision; no action was sent";
const controlFailures = new Map([
  ["computer unavailable", "computerOffline"],
  ["computer service unavailable", "computerOffline"],
  ["computer or run already in use", "computerBusy"],
  ["computer capability denied", "computerDenied"],
  ["computer client does not support the requested mode", "computerDenied"],
  ["computer observation no longer current", "computerStale"],
  ["computer lease expired", "computerExpired"],
  ["USER_TAKEOVER", "computerTakeover"],
  ["computer action requires reconciliation", "computerUnknown"],
  ["outcome unknown; do not repeat the action; ask the user to verify", "computerUnknown"],
  ["操作已发出，未能核实结果。本次任务已停止，不会重复执行。", "computerUnknown"],
  ["invalid computer protocol response", "computerControl"],
  ["computer approval stopped", "computerControl"],
]);

// Only interpret short node codes on a confirmed computer event. In an
// ordinary transport_error, e.g. TIMEOUT can also mean a model timeout.
const nodeFailures = new Map([
  ["TARGET_CHANGED", "computerWindowChanged"],
  ["STALE_OBSERVATION", "computerStale"],
  ["DESKTOP_UNAVAILABLE", "computerCaptureUnavailable"],
  ["DESKTOP_PROTECTED", "computerProtected"],
  ["LOCKED", "computerLocked"],
  ["TIMEOUT", "computerExpired"],
  ["EXPIRED", "computerExpired"],
  ["STALE_LEASE", "computerExpired"],
  ["USER_STOP", "computerStopped"],
  ["REVOKED", "computerRevoked"],
  ["CAPABILITY_CHANGED", "computerDenied"],
  ["LOCAL_FAILURE", "computerLocalFailure"],
]);

export function computerControlKey(detail: string): string | undefined {
  return nodeFailures.get(detail) ?? controlFailures.get(detail);
}

// A stored result may include a citation header and a separate storage
// reference. Match a whole diagnostic line only, never arbitrary substrings.
export function computerStepKey(text: string): string | undefined {
  const lines = text.trim().split(/\r?\n/);
  const index = lines[0]?.startsWith("[cite:") ? 1 : 0;
  return computerControlKey(lines[index]?.trim() ?? "");
}

export function computerEndReason(end: string | undefined, detail: string | undefined) {
  if (end === "transport_error" && detail) {
    if (detail === legacyDecision) return "computer_decision";
    if (controlFailures.has(detail)) return "computer_control";
  }
  return end;
}

// Use the same presentation reason in the card, the work log and the screen
// reader, both on an event and when reopening a saved conversation.
export function normalizeComputerRun(run: RunInfo): RunInfo {
  if (run.active) return run;
  const end = run.limit || run.http_status ? run.end_reason : computerEndReason(run.end_reason, run.error);
  const error = run.error && safeComputerDetail(end, run.error);
  return end === run.end_reason && error === run.error ? run : { ...run, end_reason: end, error };
}

export function computerFailureKey(end: string | undefined, detail = ""): string | undefined {
  if (end === "computer_control") return computerControlKey(detail) ?? "computerControl";
  if (end !== "computer_decision") return;
  if (detail.startsWith(decisionPrefix + "model_")) return computerModelIssueKey(detail.slice(decisionPrefix.length));
  // A decision was rejected before dispatch. This says nothing about
  // actions already sent earlier in the same run.
  switch (detail) {
    case "computer_decision/key_unavailable": return "computerKey";
    case "computer_decision/invalid_coordinates": return "computerCoordinates";
    case "computer_decision/vision_unavailable": return "computerVision";
    case "computer_decision/binding":
    case "computer_decision/state_changed": return "computerTarget";
    case "computer_decision/action":
    case "computer_decision/scope": return "computerAction";
    case "computer_decision/missing_argument":
    case "computer_decision/invalid_argument":
    case "computer_decision/repair_mismatch":
    case "computer_decision/extra_fields":
    case "computer_decision/value_type":
    case "computer_decision/missing_value":
    case "computer_decision/value_format": return "computerArguments";
    case "computer_decision/protocol":
    case "computer_decision/call_shape":
    case "computer_decision/shape": return "computerFormat";
    default: return "computerDecision";
  }
}
