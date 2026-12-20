/**
 * The order the table of models is shown in. Pure: rows and a choice in, rows
 * out.
 *
 * Sorting is a way of looking at the table. The rows themselves keep the order
 * of the file, which means something there — its first model is the default
 * when none is named — and which a save writes back as it is.
 */
import type { ModelRow } from "./modelConfig";

export type ModelColumn = "name" | "provider" | "context" | "output";

export interface ModelSort {
  column: ModelColumn;
  direction: "asc" | "desc";
}

/** What pressing a column's head does: up, down, then the file's order again. */
export function nextSort(current: ModelSort | null, column: ModelColumn): ModelSort | null {
  if (current?.column !== column) return { column, direction: "asc" };
  return current.direction === "asc" ? { column, direction: "desc" } : null;
}

/** What a row is sorted by, or undefined where it has nothing in that column. */
function valueOf(m: ModelRow, column: ModelColumn): string | number | undefined {
  switch (column) {
    case "name":
      return m.id.trim() || undefined;
    case "provider":
      return m.provider.trim() || undefined;
    case "context":
      return m.contextWindow;
    case "output":
      return m.maxTokens;
  }
}

/**
 * The rows in the order to show them. Rows with nothing in the column come
 * last whichever way it is sorted, and equal rows keep the file's order.
 *
 * `held` is a row as it was before its form opened: it is sorted by that while
 * it is being edited, so that it does not move with every letter typed.
 */
export function sortModels(
  models: readonly ModelRow[],
  sort: ModelSort | null,
  compare: (a: string, b: string) => number,
  held: ModelRow | null = null,
): ModelRow[] {
  if (!sort) return [...models];
  const direction = sort.direction === "asc" ? 1 : -1;
  return models
    .map((row, index) => ({ row, index, value: valueOf(held?.uid === row.uid ? held : row, sort.column) }))
    .sort((a, b) => {
      if (a.value === undefined || b.value === undefined) {
        return Number(a.value === undefined) - Number(b.value === undefined) || a.index - b.index;
      }
      const order = typeof a.value === "number" && typeof b.value === "number" ? a.value - b.value : compare(String(a.value), String(b.value));
      return order * direction || a.index - b.index;
    })
    .map((item) => item.row);
}
