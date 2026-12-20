import type { ComputedRef, InjectionKey } from "vue";
import type { CallStats } from "@/api/types";

/**
 * What the conversation lets a run's own lines do (boards 14 and 17): stop
 * it, or try again on another model. The conversation provides it; a line
 * deep in a turn — the status line under a slow wait — injects it instead of
 * having every component between them pass it along. Absent (a shared page,
 * a side panel's transcript), those lines offer no actions.
 */
export interface RunActions {
  canAct: ComputedRef<boolean>;
  /** Models the conversation can move to; the current one is left out by whoever lists them. */
  models: ComputedRef<{ id: string }[]>;
  currentModel: ComputedRef<string | undefined>;
  stop(): void;
  /** Stop what is running, if anything, switch to `model`, and ask again. */
  retryWith(model: string): void;
  /** Where a keyboard reader's place goes when the line they were on is gone: the composer. */
  focusComposer?(): void;
}

export const runActionsKey: InjectionKey<RunActions> = Symbol("runActions");

/** This conversation's usual wait for the model's first content (usualWait), for the live line to compare with. */
export const usualWaitKey: InjectionKey<ComputedRef<number>> = Symbol("usualWait");

/** The three things a wait for the model is called (board 14), by how long it has lasted. */
export type WaitStage = "connecting" | "waiting" | "slow";

/**
 * A wait is never "slower than usual" before a minute. A reasoning model over
 * a long conversation can take tens of seconds before its first byte as a
 * matter of course: r56 said "slower than usual" after ten, with buttons to
 * stop or switch, on every such call, and people read it as a timeout. Nothing
 * on the server gives up that soon (it waits two minutes for the response to
 * begin and five for a silent stream).
 */
export const slowFloorMs = 60_000;

/**
 * waitStage names a wait for the model's first content. "slow" is past a
 * minute, and past twice this conversation's usual wait (usualWait) where
 * that is longer: "slower than usual" has to mean that.
 */
export function waitStage(waitedMs: number, usualMs = 0): WaitStage {
  if (waitedMs < 1000) return "connecting";
  return waitedMs <= Math.max(slowFloorMs, 2 * usualMs) ? "waiting" : "slow";
}

/** The usual wait before a model call's first content: the median over the calls that recorded one, 0 with none. */
export function usualWait(turns: ReadonlyArray<{ call?: CallStats }>): number {
  const waits = turns.map(turn => turn.call?.ttft_ms).filter((ms): ms is number => typeof ms === "number" && Number.isFinite(ms) && ms > 0)
    .sort((a, b) => a - b);
  if (!waits.length) return 0;
  const mid = Math.floor(waits.length / 2);
  return waits.length % 2 ? waits[mid] : (waits[mid - 1] + waits[mid]) / 2;
}
