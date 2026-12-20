import type { PgMenuItem } from "@/components/base/menu";
import type { GateSummary } from "./gateSummary";

/**
 * What a confirmation card keeps under "更多" (ux-decisions-20261114, #1 and
 * #2): everything but allowing and refusing, which are its two buttons — as
 * Claude Code and Codex ask. In order: change it and run, don't ask again in
 * this conversation, always allow (one row per rule on offer, its scope under
 * it), always deny (the same). A risky call offers nothing that allows for
 * good: changing it, and denying it for good, are all there is.
 * Empty when there is nothing to offer, and then the card shows no "更多".
 */
export type GateMoreKey = "rewrite" | "remember" | `rule:${number}` | `deny:${number}`;

export function gateMoreItems(
  summary: Pick<GateSummary, "rewrite" | "remember" | "rules" | "denies">,
  risky: boolean,
  labels: { rewrite: string; always: string; never?: string },
): PgMenuItem[] {
  const items: PgMenuItem[] = [];
  if (summary.rewrite) items.push({ key: "rewrite", label: labels.rewrite });
  if (!risky) {
    if (summary.remember) items.push({ key: "remember", label: summary.remember.label });
    (summary.rules ?? []).forEach((choice, index) => items.push({ key: `rule:${index}`, label: labels.always, description: choice.label }));
  }
  if (labels.never) (summary.denies ?? []).forEach((choice, index) => items.push({ key: `deny:${index}`, label: labels.never!, description: choice.label }));
  return items;
}
