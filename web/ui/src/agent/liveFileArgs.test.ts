import { describe, expect, it } from "vitest";
import { editRows, liveChange, liveFileFromArgs, liveFileFromIncoming, typedLength, writeRows } from "./liveFileArgs";

const incoming = (name: string, raw: string, bytes = raw.length) => ({ name, head: raw.slice(0, 4096), tail: raw.slice(-8192), bytes });

describe("reading a write or an edit while its arguments arrive", () => {
  it("reads a write's text as far as it has come, closed or not", () => {
    const open = liveFileFromIncoming(incoming("write", '{"path":"notes/a.md","content":"# 标题\\n第一行\\n第二'));
    expect(open).toMatchObject({ path: "notes/a.md", content: "# 标题\n第一行\n第二", clipped: false, done: false });
    const closed = liveFileFromIncoming(incoming("write", '{"path":"notes/a.md","content":"a\\n\\"b\\"\\\\n"}'));
    expect(closed).toMatchObject({ content: 'a\n"b"\\n', done: true });
  });

  it("finds the path after the text, for a model that writes content first", () => {
    expect(liveFileFromIncoming(incoming("write", '{"content":"x\\ny","path":"b.md"}'))).toMatchObject({ path: "b.md", content: "x\ny", done: true });
  });

  it("reads a tail that starts part way into a long text as that text, and says so", () => {
    const file = liveFileFromIncoming({ name: "write", head: '{"path":"big.txt","content":"line 1\\n', tail: "ne 41\\nline 42\\nline 4", bytes: 9000 });
    expect(file).toMatchObject({ path: "big.txt", content: "ne 41\nline 42\nline 4", clipped: true, done: false });
  });

  it("pairs each replacement's old and new text, the last one as far as it has come", () => {
    const file = liveFileFromIncoming(incoming("edit", '{"path":"a.go","edits":[{"oldText":"a\\nb","newText":"A\\nB"},{"oldText":"c","newText":"C'));
    expect(file.edits).toEqual([
      { old: "a\nb", oldDone: true, next: "A\nB", nextDone: true },
      { old: "c", oldDone: true, next: "C", nextDone: false },
    ]);
    expect(typedLength(file, "edit")).toBe(4);
    expect(liveFileFromIncoming(incoming("edit", '{"path":"a.go","edits":[{"oldText":"still com')).edits).toEqual([{ old: "still com", oldDone: false, next: "", nextDone: false }]);
  });

  it("reads a long replacement's clipped tail as its new text", () => {
    const file = liveFileFromIncoming({ name: "edit", head: '{"path":"a.go","edits":[{"oldText":"x","newText":"', tail: "func main() {\\n\\tprintln(1)", bytes: 20000 });
    expect(file.edits).toEqual([{ old: "", oldDone: true, next: "func main() {\n\tprintln(1)", nextDone: false }]);
  });

  it("reads the complete arguments of a started call, the flat edit too", () => {
    expect(liveFileFromArgs("write", { path: "a.md", content: "x" })).toMatchObject({ path: "a.md", content: "x", done: true });
    expect(liveFileFromArgs("write", { path: "a.md" })).toBeNull();
    expect(liveFileFromArgs("edit", { path: "a.md", oldText: "a", newText: "b" })?.edits).toEqual([{ old: "a", oldDone: true, next: "b", nextDone: true }]);
    expect(liveFileFromArgs("edit", { path: "a.md", edits: [{ oldText: "1", newText: "2" }, { oldText: "3", newText: "4" }] })?.edits).toHaveLength(2);
    expect(liveFileFromArgs("edit", "not parsed")).toBeNull();
  });
});

describe("drawing them as the finished diff draws its lines", () => {
  it("numbers a write's lines as the server does, the number as wide as the widest", () => {
    const { rows, earlier } = writeRows("a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\n", { clipped: false, maxRows: 200 });
    expect(rows.map(row => row.text)).toEqual(["+ 1 a", "+ 2 b", "+ 3 c", "+ 4 d", "+ 5 e", "+ 6 f", "+ 7 g", "+ 8 h", "+ 9 i", "+10 j", "+11 k"]);
    expect(rows.every(row => row.kind === "add")).toBe(true);
    expect(earlier).toBe(0);
  });

  it("leaves out half a first line and the empty line after a final break, and keeps the newest rows", () => {
    const clipped = writeRows("ne 41\nline 42\nline 4", { clipped: true, newlines: 42, maxRows: 200 });
    expect(clipped.rows.map(row => row.text)).toEqual(["+42 line 42", "+43 line 4"]);
    expect(clipped.earlier).toBe(41);
    const last = writeRows(Array.from({ length: 300 }, (_, i) => `l${i + 1}`).join("\n"), { clipped: false, maxRows: 5 });
    expect(last.rows.map(row => row.text)).toEqual(["+296 l296", "+297 l297", "+298 l298", "+299 l299", "+300 l300"]);
    expect(last.earlier).toBe(295);
    expect(writeRows("", { clipped: false, maxRows: 5 }).rows).toEqual([]);
  });

  it("shows an edit's old lines once they are all there, then its new lines as they type, one replacement at a time", () => {
    const edits = [
      { old: "a\nb", oldDone: true, next: "A\nB", nextDone: true },
      { old: "c", oldDone: true, next: "C!", nextDone: false },
    ];
    expect(editRows(edits, 0, 200).rows.map(row => row.text)).toEqual(["- a", "- b"]);
    // "A" and the break after it: the line is there, the empty one after it is not drawn yet.
    expect(editRows(edits, 2, 200).rows.map(row => row.text)).toEqual(["- a", "- b", "+ A"]);
    expect(editRows(edits, 3, 200).rows.map(row => row.text)).toEqual(["- a", "- b", "+ A", "+ B", "⋯", "- c"]);
    expect(editRows(edits, 5, 200).rows.map(row => `${row.kind}:${row.text}`)).toEqual(["del:- a", "del:- b", "add:+ A", "add:+ B", "meta:⋯", "del:- c", "add:+ C!"]);
    expect(editRows([{ old: "x", oldDone: false, next: "", nextDone: false }], 0, 200).rows).toEqual([]);
    // A final break leaves no empty row behind, old or new.
    expect(editRows([{ old: "a\nb\n", oldDone: true, next: "c\n", nextDone: true }], 2, 200).rows.map(row => row.text)).toEqual(["- a", "- b", "+ c"]);
  });

  it("counts +N −M from the text when nothing better is known", () => {
    expect(liveChange({ path: null, content: "a\nb\n", clipped: false, done: true, edits: [] }, "write")).toEqual({ added: 2, removed: 0 });
    expect(liveChange({ path: null, content: "", clipped: false, done: true, edits: [{ old: "a\nb", oldDone: true, next: "c", nextDone: true }] }, "edit")).toEqual({ added: 1, removed: 2 });
  });
});

describe("multi-block edit previews", () => {
  it("counts only changed lines, including blank lines and matches in the middle, before clipping", () => {
    const file = liveFileFromArgs("edit", { path: "a", edits: [
      { oldText: "head\r\na\r\n", newText: "head\r\na\r\n\r\nadded\r\n" },
      { oldText: "b\nkeep\nc\n", newText: "B\nkeep\nC\n" },
    ] })!;
    const full = editRows(file.edits, typedLength(file, "edit"), 200);
    expect(full.rows.map(row => row.text)).toEqual(["  head", "  a", "+ ", "+ added", "⋯", "- b", "+ B", "  keep", "- c", "+ C"]);
    expect(liveChange(file, "edit")).toEqual({ added: 4, removed: 2 });
    const clipped = editRows(file.edits, typedLength(file, "edit"), 3);
    expect(clipped).toMatchObject({ earlier: 7, added: 4, removed: 2 });
    expect(clipped.rows).toHaveLength(3);
  });

  it("preserves an unchanged flat replacement without painting additions or removals", () => {
    const file = liveFileFromArgs("edit", { path: "a", oldText: "keep\n\n", newText: "keep\n\n" })!;
    expect(liveChange(file, "edit")).toEqual({ added: 0, removed: 0 });
    expect(editRows(file.edits, typedLength(file, "edit"), 200).rows.every(row => row.kind === "ctx")).toBe(true);
  });
});
