import type { StarterCard } from "@/api/types";
import type { ShortcutSnapshot, ShortcutsView } from "@/api/shortcuts";

// Compare wire values independently of object key order and optional empty
// fields. The server owns IDs: they hash the full card (including its label)
// and its duplicate occurrence, not just the title or prompt.
const canonical = (value: unknown) => JSON.stringify(value, (_key, item) => item && typeof item === "object" && !Array.isArray(item)
  ? Object.fromEntries(Object.keys(item).sort().map(key => [key, item[key]])) : item);
const cardValue = (card: StarterCard) => ({ title: card.title, label: card.label || "", icon: card.icon || "", prompt: card.prompt || "", parts: card.parts || [], input_layout: card.input_layout || "", panel: card.panel || "", at: card.at || "" });
const referenceable = (card: StarterCard) => !card.panel && (!!card.prompt?.trim() || !!card.parts?.length);
const projectionValue = (card: StarterCard) => ({ title: [...card.title].slice(0, 120).join(""), content: card.prompt || "", icon: card.icon || "", parts: card.parts || [], input_layout: card.input_layout || "" });

/** Resolve by the server's ordered projection, keeping duplicate occurrences
 * distinct and excluding page actions. Refuse a stale/misaligned projection. */
export function starterShortcutForCard(card: StarterCard, index: number, cards: StarterCard[], view: ShortcutsView): ShortcutSnapshot | null {
  if (!referenceable(card) || !cards[index] || canonical(cardValue(cards[index])) !== canonical(cardValue(card))) return null;
  const prompts = cards.filter(referenceable), entries = view.starter_shortcuts || [];
  if (prompts.length !== entries.length || prompts.some((value, i) => {
    const entry = entries[i];
    return canonical(projectionValue(value)) !== canonical({ title: entry.title, content: entry.content, icon: entry.icon || "", parts: entry.parts || [], input_layout: entry.input_layout || "" });
  })) return null;
  const ordinal = cards.slice(0, index).filter(referenceable).length;
  return { ...JSON.parse(JSON.stringify(entries[ordinal])), source: "starter" };
}
