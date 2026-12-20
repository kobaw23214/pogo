import type { Exchange } from "./exchanges";

/**
 * The step a run was on when someone stopped it — "已停止，停在第 4 步"
 * (board 14). Steps are the calls the Agent made, counted the way the running
 * line counts them: the ones that finished are behind it, and whatever it was
 * doing next — a call in flight, or the answer it had started writing — is
 * the step it stopped on. A run that never took a step has no number to give.
 */
export function stoppedAtStep(exchange: Pick<Exchange, "turns">): number | undefined {
  const calls = exchange.turns.flatMap(turn => turn.calls);
  if (!calls.length) return undefined;
  return calls.filter(call => !!call.result && !call.running && !call.gate).length + 1;
}
