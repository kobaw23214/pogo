import { describe, expect, it } from "vitest";
import type { TodoItem, TodoStatus } from "@/api/types";
import { todoChanges } from "./todoChanges";

const item = (task: string, status: TodoStatus): TodoItem => ({ task, status });

describe("what a task-list write changed", () => {
  it("says nothing about a write that starts a plan", () => {
    expect(todoChanges(undefined, [item("a", "in_progress")])).toBeUndefined();
    expect(todoChanges([], [item("a", "in_progress")])).toBeUndefined();
  });

  it("names each item whose state moved, and where it was before", () => {
    const diff = todoChanges(
      [item("read", "completed"), item("check", "in_progress"), item("write", "pending")],
      [item("read", "completed"), item("check", "blocked"), item("write", "in_progress")],
    );
    expect(diff).toEqual({ items: [null, { kind: "status", from: "in_progress" }, { kind: "status", from: "pending" }], removed: [] });
  });

  it("tells items added and dropped apart, by their words", () => {
    const diff = todoChanges([item("a", "completed"), item("old", "pending")], [item("a", "completed"), item("new", "pending")]);
    expect(diff?.items).toEqual([null, { kind: "added" }]);
    expect(diff?.removed).toEqual([item("old", "pending")]);
  });

  it("pairs repeated words in order and ignores the spaces around them", () => {
    const diff = todoChanges([item("run the tests", "completed"), item("run the tests ", "pending")], [item(" run the tests", "completed"), item("run the tests", "in_progress")]);
    expect(diff).toEqual({ items: [null, { kind: "status", from: "pending" }], removed: [] });
  });

  it("reads a reworded item as one removed and one added, as the two lists show it", () => {
    const diff = todoChanges([item("Run tests", "in_progress")], [item("Run the tests", "completed")]);
    expect(diff).toEqual({ items: [{ kind: "added" }], removed: [item("Run tests", "in_progress")] });
  });
});
