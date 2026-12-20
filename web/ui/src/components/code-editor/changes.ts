import { Prec, RangeSetBuilder, StateEffect, StateField, type Extension, type RangeSet } from "@codemirror/state";
import { EditorView, GutterMarker, ViewPlugin, gutter, type ViewUpdate } from "@codemirror/view";
import { changedLines } from "./lineDiff";

/**
 * The lines changed since the version a working copy was made from (ui-details 57): a bar left of the
 * line number, the accent colour where a line was changed and green where it is new. Worked out again a
 * moment after typing stops; a text too different to compare line by line is left unmarked.
 */
class ChangeMark extends GutterMarker {
  constructor(readonly kind: "added" | "modified") { super(); }
  eq(other: GutterMarker) { return other instanceof ChangeMark && other.kind === this.kind; }
  toDOM() {
    const mark = document.createElement("span");
    mark.className = `cm-change-mark cm-change-${this.kind}`;
    return mark;
  }
}
const ADDED = new ChangeMark("added"), MODIFIED = new ChangeMark("modified");
const setMarks = StateEffect.define<RangeSet<GutterMarker>>();
const marks = StateField.define<RangeSet<GutterMarker>>({
  create: () => new RangeSetBuilder<GutterMarker>().finish(),
  update(value, tr) {
    let next = value.map(tr.changes);
    for (const effect of tr.effects) if (effect.is(setMarks)) next = effect.value;
    return next;
  },
});

const look = EditorView.baseTheme({
  ".cm-change-gutter": { width: "3px", minWidth: "3px" },
  ".cm-change-gutter .cm-gutterElement": { padding: "0" },
  ".cm-change-mark": { display: "block", width: "3px", height: "100%" },
  ".cm-change-modified": { backgroundColor: "var(--el-color-primary)" },
  ".cm-change-added": { backgroundColor: "var(--el-color-success)" },
});

/** Marks what changed against `base`, the text of the file in that version ("" for a file it did not have). */
export function changeMarks(base: string): Extension {
  const plugin = ViewPlugin.fromClass(class {
    timer: ReturnType<typeof setTimeout> | undefined;
    constructor(readonly view: EditorView) { this.schedule(0); }
    update(update: ViewUpdate) { if (update.docChanged) this.schedule(200); }
    schedule(ms: number) { clearTimeout(this.timer); this.timer = setTimeout(() => this.mark(), ms); }
    mark() {
      const doc = this.view.state.doc, found = changedLines(base, doc.toString());
      const builder = new RangeSetBuilder<GutterMarker>();
      if (found) {
        const kinds = new Map<number, GutterMarker>();
        for (const n of found.added) kinds.set(n, ADDED);
        for (const n of found.modified) kinds.set(n, MODIFIED);
        for (const n of [...kinds.keys()].sort((a, b) => a - b)) if (n <= doc.lines) { const from = doc.line(n).from; builder.add(from, from, kinds.get(n)!); }
      }
      this.view.dispatch({ effects: setMarks.of(builder.finish()) });
    }
    destroy() { clearTimeout(this.timer); }
  });
  // Left of the line numbers: a gutter of the highest precedence comes first.
  return [marks, plugin, look, Prec.highest(gutter({ class: "cm-change-gutter", markers: view => view.state.field(marks) }))];
}
