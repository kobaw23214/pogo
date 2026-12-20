import { shallowRef } from "vue";
import type { CiteSource } from "@/api/types";

/**
 * The citation marker the reader is pointing at, so the source list at the end
 * of the same answer can light the row it stands for (ui-details 19).
 *
 * Keyed by the answer's own sources array, which the marker's MarkdownView and
 * the list's SourcesPanel are both handed: two answers that cite the same
 * stamp do not light each other's lists.
 */
export const hoveredCite = shallowRef<{ sources: readonly CiteSource[]; label: string } | null>(null);

export function pointAtCite(sources: readonly CiteSource[] | undefined, label: string): void {
  hoveredCite.value = sources ? { sources, label } : null;
}

/** Let go of the marker, if it is still this answer's. */
export function leaveCite(sources: readonly CiteSource[] | undefined): void {
  if (hoveredCite.value && (!sources || hoveredCite.value.sources === sources)) hoveredCite.value = null;
}

export function isPointedAt(sources: readonly CiteSource[] | undefined, label: string): boolean {
  const current = hoveredCite.value;
  return !!current && !!sources && current.sources === sources && current.label === label;
}
