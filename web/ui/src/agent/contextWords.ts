// Context usage in words (ui-details 26). The tool row shows a ring and a
// percentage; past 70% the entry says what the number is ("上下文 76%"), and
// near the top that it is nearly full ("快满了 93%") — colour is never the
// only signal. The panel says first how much is used, then what is using it,
// in one sentence made from the actual shares.
import { gt } from "@/i18n";
import type { ContextLevel } from "./contextEstimate";

/** What the entry in the tool row says beside its ring. */
export function entryLabel(level: ContextLevel, percent: number | null): string {
  if (percent === null) return "—";
  const pct = Math.round(percent);
  if (level === "high") return gt("contextUsage.entryHigh", { pct });
  if (level === "mid") return gt("contextUsage.entryMid", { pct });
  return `${pct}%`;
}

export type Occupant = "overhead" | "conversation" | "tools";

/** What takes the largest share of the context in use; null when nothing is measured. */
export function mainOccupant(parts: Record<Occupant, number>): Occupant | null {
  const order: Occupant[] = ["overhead", "conversation", "tools"];
  let best: Occupant | null = null;
  for (const key of order) if (parts[key] > 0 && (best === null || parts[key] > parts[best])) best = key;
  return best;
}

/** How much room is left, in four steps of the percentage used. */
export function roomKey(percent: number): "roomPlenty" | "roomEnough" | "roomTight" | "roomFull" {
  if (percent >= 90) return "roomFull";
  if (percent >= 70) return "roomTight";
  if (percent >= 50) return "roomEnough";
  return "roomPlenty";
}

/** "现在主要是系统与工具说明在占用，空间还很宽裕。" — from what is actually there. */
export function occupancySentence(parts: Record<Occupant, number>, percent: number | null): string {
  if (percent === null) return "";
  const main = mainOccupant(parts);
  const room = gt(`contextUsage.${roomKey(percent)}`);
  if (!main) return room;
  const what = gt(main === "overhead" ? "contextUsage.whatOverhead" : main === "conversation" ? "contextUsage.whatConversation" : "contextUsage.whatTools");
  return gt("contextUsage.mostly", { what }) + room;
}

/** How far round the ring goes, as the dash of a circle of this circumference. */
export function ringDash(percent: number | null, circumference: number): string {
  const share = percent === null ? 0 : Math.max(0, Math.min(100, percent)) / 100;
  // A sliver that is there at all should be seen.
  const drawn = share > 0 ? Math.max(share * circumference, 1.5) : 0;
  return `${drawn.toFixed(2)} ${circumference.toFixed(2)}`;
}
