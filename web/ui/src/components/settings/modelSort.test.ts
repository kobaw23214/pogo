import { describe, expect, it } from "vitest";
import { blankModelRow, modelRowFromEntry, type ModelRow } from "./modelConfig";
import { nextSort, sortModels, type ModelColumn } from "./modelSort";

const compare = new Intl.Collator("zh-CN", { numeric: true, sensitivity: "base" }).compare;
const model = (id: string, provider: string, context?: number, output?: number) =>
  modelRowFromEntry({ id, provider, ...(context ? { context_window: context } : {}), ...(output ? { max_tokens: output } : {}) });

// The table of the user's screenshot, in the file's order.
const table = () => [
  model("gemma4:12b", "ollama", 128_000, 4_096),
  model("qwen-max", "bailian", 32_768, 8_192),
  model("glm-5.3", "zhipu", 1_048_576, 65_536),
  model("kimi-k3.1-pro", "kimi", 1_048_576, 131_072),
  model("deepseek-flash", "deepseek", 1_048_576, 16_384),
  model("glm-5.3-flash", "zhipu", 1_048_576, 65_536),
  model("glm-5.4", "zhipu", 1_048_576, 65_536),
];
const ids = (rows: readonly ModelRow[]) => rows.map((m) => m.id);
const sorted = (rows: readonly ModelRow[], column: ModelColumn, direction: "asc" | "desc" = "asc") => ids(sortModels(rows, { column, direction }, compare));

describe("pressing a column's head", () => {
  it("sorts up, then down, then goes back to the file's order", () => {
    const up = nextSort(null, "name");
    expect(up).toEqual({ column: "name", direction: "asc" });
    const down = nextSort(up, "name");
    expect(down).toEqual({ column: "name", direction: "desc" });
    expect(nextSort(down, "name")).toBeNull();
  });

  it("starts over on another column", () => {
    expect(nextSort({ column: "name", direction: "desc" }, "output")).toEqual({ column: "output", direction: "asc" });
  });
});

describe("the table's order", () => {
  it("is the file's until a column is chosen", () => {
    const rows = table();
    expect(ids(sortModels(rows, null, compare))).toEqual(ids(rows));
  });

  it("goes by name, with the numbers in names read as numbers", () => {
    expect(sorted(table(), "name")).toEqual(["deepseek-flash", "gemma4:12b", "glm-5.3", "glm-5.3-flash", "glm-5.4", "kimi-k3.1-pro", "qwen-max"]);
    expect(sorted([model("glm-5.10", "z"), model("glm-5.9", "z"), model("GLM-5.2", "z")], "name")).toEqual(["GLM-5.2", "glm-5.9", "glm-5.10"]);
  });

  it("goes by provider, and one provider's models keep the file's order", () => {
    expect(sorted(table(), "provider")).toEqual(["qwen-max", "deepseek-flash", "kimi-k3.1-pro", "gemma4:12b", "glm-5.3", "glm-5.3-flash", "glm-5.4"]);
    expect(sorted(table(), "provider", "desc").slice(0, 3)).toEqual(["glm-5.3", "glm-5.3-flash", "glm-5.4"]);
  });

  it("goes by the context and by the output as amounts, not as the text 1M and 128K", () => {
    expect(sorted(table(), "context").slice(0, 2)).toEqual(["qwen-max", "gemma4:12b"]);
    expect(sorted(table(), "context", "desc").slice(-2)).toEqual(["gemma4:12b", "qwen-max"]);
    expect(sorted(table(), "output")).toEqual(["gemma4:12b", "qwen-max", "deepseek-flash", "glm-5.3", "glm-5.3-flash", "glm-5.4", "kimi-k3.1-pro"]);
  });

  it("puts what has nothing in the column last, whichever way", () => {
    const rows = [model("a", "p"), model("b", "p", 1000), model("c", "p", 2000), blankModelRow("")];
    expect(sorted(rows, "context")).toEqual(["b", "c", "a", ""]);
    expect(sorted(rows, "context", "desc")).toEqual(["c", "b", "a", ""]);
    expect(sorted(rows, "name", "desc")).toEqual(["c", "b", "a", ""]);
    expect(sorted(rows, "provider", "desc")).toEqual(["a", "b", "c", ""]);
  });

  it("leaves the rows themselves in the file's order", () => {
    const rows = table();
    const before = ids(rows);
    sortModels(rows, { column: "name", direction: "desc" }, compare);
    expect(ids(rows)).toEqual(before);
  });

  it("holds a row where it was while it is being edited", () => {
    const rows = table();
    const row = rows[0];
    const held = { ...row };
    row.id = "zzz";
    row.contextWindow = undefined;
    const by = (column: ModelColumn) => sortModels(rows, { column, direction: "asc" }, compare, held);
    expect(by("name").indexOf(row)).toBe(1); // still where "gemma4:12b" belongs
    expect(by("context").indexOf(row)).toBe(1);
    expect(sortModels(rows, { column: "name", direction: "asc" }, compare).indexOf(row)).toBe(6); // the form closed
  });
});
