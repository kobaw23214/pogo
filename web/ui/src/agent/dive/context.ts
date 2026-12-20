import { authHeaders } from "@/api/client";
import type { DiveContextEntry, DiveGrounding } from "@/api/types";
import type { ComputerChoice } from "../page/useComputer";

type Kind = DiveContextEntry["kind"];
type TaskState = "idle" | "active" | "paused";
const intents = ["chat", "inspect", "act", "append", "replace", "clarify"] as const;
type Interpretation = { intent: typeof intents[number]; focus?: string };

function clip(raw: string, limit: number) {
  return Array.from(raw.replace(/[\p{Cc}\p{Zl}\p{Zp}]+/gu, " ").trim()).slice(0, limit).join("");
}

// One volatile thread per open Dive. The key is the user bubble, never
// the order in which overlapping desktop and conversation replies arrive.
// Keep the latest desktop goal across a long aside, even after it ends.
export function createDiveContext() {
  const turns = new Map<number, DiveContextEntry>();
  // Inspections and asides must not evict the goal they refer to. A
  // replacement followed by an addition still needs the replacement.
  let goal: number | undefined, replacement: number | undefined, addition: number | undefined;
  let observation: number | undefined;
  function record(id: number, kind: Kind, question: string, answer = "", operation?: DiveContextEntry["operation"]) {
    if (kind === "desktop" && operation !== "inspect") {
      goal = id;
      replacement = addition = undefined;
    } else if (kind === "edit") {
      if (operation === "append") addition = id;
      else { replacement = id; addition = undefined; }
    }
    if ((kind === "desktop" || kind === "view") && answer) observation = id;
    turns.set(id, { kind, question: clip(question, 512), answer: clip(answer, 500), ...(operation && { operation }) });
    if (turns.size > 10) {
      for (const key of turns.keys()) {
        if (key !== goal && key !== replacement && key !== addition && key !== observation) { turns.delete(key); break; }
      }
    }
  }
  function finish(id: number, answer: string, failed = false) {
    const entry = turns.get(id);
    if (!entry) return;
    entry.answer = clip(answer, 500);
    // Failure bubbles are the page's bounded local notices, never raw
    // provider errors. Keep the last useful readback when a step fails.
    if (failed) entry.failed = true;
    else if (entry.kind === "desktop" && entry.answer) observation = id;
  }
  function receipt(id: number, value: DiveContextEntry["receipt"]) {
    const entry = turns.get(id);
    if (entry?.kind === "desktop" && entry.operation === "act" && value) entry.receipt = value;
  }
  function clear() {
    turns.clear();
    goal = replacement = addition = observation = undefined;
  }
  function snapshot(device: ComputerChoice, toVision: boolean, exclude?: number): DiveContextEntry[] {
    // A different model may be selected to receive images. Share the
    // user's words, not another recipient's desktop or chat responses.
    const same = !device.vision_model || device.vision_model === device.model;
    return [...turns].filter(([id]) => id !== exclude).map(([, entry]) => {
      const visual = entry.kind === "desktop" || entry.kind === "view";
      const answer = same || entry.kind === "local" || visual === toVision ? entry.answer : "";
      return { ...entry, answer };
    });
  }
  function grounding(device: ComputerChoice, focus?: string, exclude?: number): DiveGrounding | undefined {
    const entries = snapshot(device, true, exclude);
    if (!entries.length) return;
    // A short label can disambiguate a pronoun. It can't rewrite the
    // instruction, add unseen content or be used as a control reference.
    const known = focus && Array.from(focus).length <= 64 &&
      entries.some(e => e.question.includes(focus) || e.answer.includes(focus));
    return { dive_context: entries, ...(known ? { dive_focus: focus } : {}) };
  }
  return { record, finish, receipt, clear, snapshot, grounding, hasTarget: () => turns.size > 0 };
}

export type DiveContext = ReturnType<typeof createDiveContext>;

// This call has no access to a computer ticket. Only the latest user
// utterance can be submitted after its page and task are revalidated.
export async function resolveDive(sid: string, question: string, taskState: TaskState,
  context: DiveContextEntry[], signal: AbortSignal): Promise<Interpretation | undefined> {
  const request = new AbortController();
  const cancel = () => request.abort();
  if (signal.aborted) return;
  signal.addEventListener("abort", cancel, { once: true });
  const timeout = setTimeout(cancel, 5500);
  try {
    const send = () => fetch(`/api/sessions/${encodeURIComponent(sid)}/side-question`, {
      method: "POST", redirect: "error", cache: "no-store", signal: request.signal,
      headers: { ...authHeaders(), "Content-Type": "application/json" },
      body: JSON.stringify({ dive: true, resolve_dive: true, task_state: taskState, question, dive_context: context }),
    });
    let response = await send();
    // Barge-in cancels the previous model call. Allow a moment for its
    // server-side lock to clear. No desktop submission is ever retried.
    if (response.status === 409 && (await response.json()).code === "busy") {
      await new Promise(resolve => setTimeout(resolve, 120));
      if (request.signal.aborted) return;
      response = await send();
    }
    if (!response.ok) return;
    const body = await response.json();
    if (request.signal.aborted || !intents.includes(body?.intent) ||
        (body.focus !== undefined && typeof body.focus !== "string")) return;
    return { intent: body.intent, focus: body.focus };
  } catch {
    // An unavailable classifier cannot broaden access or trigger a retry.
    return;
  } finally {
    clearTimeout(timeout);
    signal.removeEventListener("abort", cancel);
  }
}
