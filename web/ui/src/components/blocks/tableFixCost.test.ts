import { describe, expect, it, vi } from "vitest";
vi.mock("@/i18n", () => ({ gt: (key: string) => key }));
import { parseDataTable } from "../dataTable";
import { firstAccepted, mendable, withinRepairCaps, type BlockCheck } from "./blockRepair";
import { tolerantJSON } from "./tolerantJSON";

// A JSON table may be four times the size of any other drawn block: the page
// reads up to 256 KiB of one (dataTable.ts), where a chart or a diagram stops
// at 64 KiB. Its local fix is the chart's (tolerantJSON), run on the page's
// own thread every time the table is drawn — so the gate that keeps a fix off
// a block past the fixes' limits (blockRepair.ts, mendable) must keep it off
// a table that size too, and a table that size must still be decided fast.
const KIB = 1024;
const TABLE_CAP = 256 * KIB;
const BOUND_MS = 1_000;

/** head, filler repeated, tail: as close to size bytes as filler allows. */
function fill(size: number, head: string, filler: string, tail = ""): string {
  const room = size - new TextEncoder().encode(head + tail).byteLength;
  return head + filler.repeat(Math.floor(room / new TextEncoder().encode(filler).byteLength)) + tail;
}
function elapsed(work: () => unknown): number {
  const start = performance.now();
  work();
  return performance.now() - start;
}

// As DataTable.vue checks a JSON table, and mends one.
function checkTable(text: string): BlockCheck<unknown> {
  const parsed = parseDataTable(text, "json");
  if (parsed.ok) return { ok: true, value: parsed.table };
  return { ok: false, error: parsed.reason, final: parsed.reason !== "invalid" };
}
const rows = (text: string) => {
  const json = tolerantJSON(text, "rows");
  return json === null ? [] : [json];
};

/** Tables that are not JSON, written to make a reader slow, at the size given. */
function hostile(size: number): [string, string][] {
  return [
    ["backticks, then a letter", fill(size, "", "`", "x")],
    ["an opening fence and backticks", fill(size, "```", "`", "[")],
    ["an unclosed comment, then rows", fill(size, "[/*", '{"a": 1}, ')],
    ["rows with a missing bracket", fill(size, "[", '{"名称": "A", "值": 1}, ', '{"名称": "B", "值": 2}')],
    ["rows written as JavaScript, one comma too many at the end", fill(size, "[", "{name: 'A', value: 1,}, ", ",,]")],
    ["an unclosed string", fill(size, '[{"a": "', "x")],
    ["blank lines after the call that follows an option", fill(size, "rows = [];\nshow(rows)", "  \n", "y")],
    ["nested arrays past the reader's depth", fill(size, "", "[")],
  ];
}

describe("a JSON table at the table's own cap", () => {
  it("is within what the page reads, past what the local fixes and a model take", () => {
    for (const [, source] of hostile(TABLE_CAP)) {
      expect(new TextEncoder().encode(source).byteLength).toBeLessThanOrEqual(TABLE_CAP);
      expect(parseDataTable(source, "json")).toMatchObject({ ok: false, reason: "invalid" });
      expect(mendable(source)).toBe(false);
      expect(withinRepairCaps(source)).toBe(false);
    }
  });

  it.each([17 * KIB, 64 * KIB, 128 * KIB, TABLE_CAP])("is decided fast at %i bytes, and never given to tolerantJSON", (size) => {
    const fixes = vi.fn(rows);
    for (const [, source] of hostile(size)) {
      expect(elapsed(() => {
        const verdict = firstAccepted(source, fixes, checkTable);
        expect(verdict).toMatchObject({ ok: false, error: "invalid" });
      })).toBeLessThan(BOUND_MS);
    }
    expect(fixes).not.toHaveBeenCalled();
  });

  it("is still given to tolerantJSON within the fixes' limits, and mended", () => {
    const fixes = vi.fn(rows);
    const source = fill(16 * KIB - 64, "[", "{name: 'A', value: 1,},\n", "]");
    expect(mendable(source)).toBe(true);
    const verdict = firstAccepted(source, fixes, checkTable);
    expect(fixes).toHaveBeenCalledOnce();
    expect(verdict).toMatchObject({ ok: true });
  });

  // Were the gate ever lifted, tolerantJSON itself stays a single pass: each
  // hostile table at 256 KiB is read in well under a second.
  it.each(hostile(TABLE_CAP))("tolerantJSON reads %s at 256 KiB in a single pass", (_, source) => {
    expect(elapsed(() => tolerantJSON(source, "rows"))).toBeLessThan(BOUND_MS);
  });
});
