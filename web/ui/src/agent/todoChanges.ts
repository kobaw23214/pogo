import type { TodoItem, TodoStatus } from "@/api/types";

/** What one task-list write did to one of its items. */
export type TodoChange = { kind: "added" } | { kind: "status"; from: TodoStatus };

export interface TodoDiff {
  /** One entry per item of the new list, in its order: what the write did to it, or null when nothing. */
  items: (TodoChange | null)[];
  /** The old list's items the new one no longer has, in their old order. */
  removed: TodoItem[];
}

/**
 * What a task-list write changed, item by item (the row's opened list, TodoResult).
 *
 * Items are matched by their words. The tool replaces the whole list and gives
 * its items no ids, and the words are what the person reads; two items with the
 * same words pair up in order. A reworded item therefore reads as one removed
 * and one added, which is also what the two lists show side by side.
 *
 * No previous list means the write started a plan rather than changed one, and
 * there is nothing to say about any item: undefined, not a list of "added".
 */
export function todoChanges(previous: readonly TodoItem[] | undefined, todos: readonly TodoItem[]): TodoDiff | undefined {
  if (!previous?.length) return undefined;
  const unmatched = new Map<string, number[]>();
  previous.forEach((item, index) => {
    const key = item.task.trim();
    unmatched.set(key, [...(unmatched.get(key) ?? []), index]);
  });
  const matched = new Set<number>();
  const items = todos.map((item): TodoChange | null => {
    const index = unmatched.get(item.task.trim())?.shift();
    if (index === undefined) return { kind: "added" };
    matched.add(index);
    const from = previous[index].status;
    return from === item.status ? null : { kind: "status", from };
  });
  return { items, removed: previous.filter((_, index) => !matched.has(index)) };
}
