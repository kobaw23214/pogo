import { formatDuration } from "@/agent/timeline";
import { gt } from "@/i18n";
import { briefOf, proposalEnd } from "@/agent/webServiceSteps";
import { reasonOf } from "@/api/webServiceErrors";
import type { UnitOutcome } from "@/api/webUnits";
import type { UnitRequest } from "@/api/webUnits";
import { versionName, versionOf } from "@/components/web-services/versionLabel";

// The line a proposal ends in (ui-details 54): put into use, not put into use,
// started and gone back from, or still waiting. Worked out from what the call
// answered and, where it left the version waiting, from what became of it since.

export type LineMark = "check" | "square" | "warn" | "wait";
export interface SwapLine {
  mark: LineMark;
  tone: "good" | "plain" | "wait" | "bad";
  text: string;
  /** In the secondary ink after it: how long, why, where the version is. */
  aside?: string;
  /** The owner may still put it into use, or not. */
  open?: boolean;
}

const say = (key: string, params: Record<string, unknown> = {}) => gt(`webServiceSteps.after.${key}`, params);
const duration = (seconds: number | undefined) => seconds && seconds >= 1 ? formatDuration(seconds * 1000) : "";
const text = (value: unknown) => typeof value === "string" ? value.trim() : "";
/** The reason the server gives where a later proposal took this one's place (web/web_units_agent.go). */
const SUPERSEDED = "a later version was decided on instead";
const NOT_PUT_INTO_USE = /^it was accepted, but could not be put into use: /;

/** Why it did not start, in the words the page has for the code: the health check says how long it was waited for. */
function startReason(code: string | undefined, waited: number | undefined): string {
  if (code === "HEALTH_CHECK_FAILED" && duration(waited)) return say("unhealthy", { time: duration(waited) });
  return code ? reasonOf(code) : "";
}

/** A version that did not start, by what the service kept of it; `restored` is what the one that runs again is called. */
function outcomeLine(version: string, outcome: UnitOutcome, restored: string): SwapLine {
  if (outcome.state === "rolled-back") {
    const back = outcome.restored ? say("rolledBack", { n: version, back: restored || versionName(undefined, outcome.restored) }) : say("rolledBackPlain", { n: version });
    return { mark: "warn", tone: "wait", text: back, aside: startReason(outcome.error?.code, outcome.waited_seconds) };
  }
  return { mark: "warn", tone: "wait", text: say("notSwapped", { n: version }), aside: startReason(outcome.error?.code, outcome.waited_seconds) || say("goesOn") };
}

export interface SwapLineInput {
  /** The reply of the propose call. */
  reply: Record<string, unknown>;
  /** What became of a version left waiting, where it was looked up. */
  request?: UnitRequest;
  /** How a version that was put into use went, where the service was asked, and what the one it went back to is called. */
  outcome?: UnitOutcome;
  restored?: string;
  /** The service is the viewer's: they may decide. */
  mine: boolean;
}

export function swapLine({ reply, request, outcome, restored = "", mine }: SwapLineInput): SwapLine | undefined {
  // What the version is called (versionLabel.ts): a call from before labels said its number.
  const version = versionOf(reply.service_version);
  const end = proposalEnd(reply);
  if (!version || !end) return undefined;
  const brief = briefOf(reply.build);

  // What was decided later is told as it is now.
  if (end === "pending" || end === "swapping") {
    if (outcome) return outcome.state === "ready"
      ? { mark: "check", tone: "good", text: say(end === "pending" ? "later" : "swapped", { n: version }) }
      : outcomeLine(version, outcome, restored);
    if (request?.state === "declined") return { mark: "square", tone: "plain", text: say("laterDeclined"), aside: request.reason ? say("reason", { reason: request.reason }) : say("kept", { n: version }) };
    if (request?.state === "superseded") return { mark: "square", tone: "plain", text: say("superseded") };
    if (end === "swapping" || request?.state === "accepted") return { mark: "wait", tone: "wait", text: say("swapping", { n: version }) };
    const failed = text(reply.reason).replace(NOT_PUT_INTO_USE, "");
    return {
      mark: "wait", tone: "wait", text: say(mine ? "pending" : "pendingOther", { n: version }),
      ...(failed && NOT_PUT_INTO_USE.test(text(reply.reason)) ? { aside: say("acceptFailed", { reason: failed }) } : {}),
      open: mine && (!request || request.state === "pending"),
    };
  }

  if (end === "declined") {
    const reason = text(reply.reason);
    if (reason === SUPERSEDED) return { mark: "square", tone: "plain", text: say("superseded") };
    return { mark: "square", tone: "plain", text: say("declined"), aside: reason ? say("reason", { reason }) : say("kept", { n: version }) };
  }
  if (end === "swapped") return { mark: "check", tone: "good", text: say("swapped", { n: version }), aside: duration(brief?.seconds) ? say("took", { time: duration(brief?.seconds) }) : "" };

  const back = brief?.rollback, why = startReason(back?.reason?.code ?? brief?.error?.code, back?.waited_seconds);
  if (end === "rolledBack") {
    const to = outcome?.restored ? restored || versionName(undefined, outcome.restored) : "";
    const down = duration(back?.down_seconds);
    return {
      mark: "warn", tone: "wait", text: to ? say("rolledBack", { n: version, back: to }) : say("rolledBackPlain", { n: version }),
      aside: [why, down ? say("down", { time: down }) : ""].filter(Boolean).join(" · "),
    };
  }
  if (end === "notRestored") return { mark: "warn", tone: "bad", text: say("notRestored", { n: version }), aside: why };
  return { mark: "warn", tone: "wait", text: say("notSwapped", { n: version }), aside: why || say("goesOn") };
}
