<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { diffRows, editRows, liveChange, liveFileFromArgs, liveFileFromIncoming, typedLength, typingFileCalls, writeRows, type LiveFile, type LiveFileTool } from "@/agent/liveFileArgs";
import { prefersReducedMotion } from "@/agent/reducedMotion";
import { createReveal, type RevealScheduler } from "@/agent/streamReveal";
import type { IncomingArgs, WritePreview } from "@/api/types";
import LiveFileDiff from "./LiveFileDiff.vue";

/**
 * A write or an edit as it is being produced: the file's lines typing in
 * while the arguments arrive, then the rest of them within a moment once the
 * call starts — drawn as the finished diff, in the same place, through both.
 *
 * The text comes from the arguments still arriving (`incoming`, the page's
 * head and tail of them) or, once the call has started, from its complete
 * `args`; the host keeps this one component across that change, so what is on
 * screen carries on rather than being drawn again. A step that was already
 * done when it was drawn (`live` false) shows at once.
 *
 * A write that replaces a file is not typed out (11-28: a three-line change
 * to a 397-line app.py scrolled 406 green lines past for half a minute, three
 * times). While it arrives the server compares it with the file
 * (incoming.write_preview): the box shows only the rows that differ so far and
 * how far along the file the writing is; once written, the call's own diff.
 */
const props = defineProps<{
  name: LiveFileTool;
  incoming?: IncomingArgs;
  args?: unknown;
  /** A completed edit or overwrite carries the authoritative file diff. */
  result?: { path?: string; diff?: string; created?: boolean; added?: number; removed?: number } | null;
  live: boolean;
  /** The call these lines belong to: folded work keeps it in view while they type. */
  callId?: string;
  /** For tests: the frames to draw in (the page's by default). */
  scheduler?: RevealScheduler | null;
}>();
const emit = defineEmits<{
  /** The +N −M of what is shown, for the row above. */
  stats: [{ added: number; removed: number }];
  /** Everything there is, is shown, and no more is coming. */
  settled: [boolean];
}>();

/** At most this many rows are drawn: the newest ones (the box shows about sixteen). */
const MAX_ROWS = 200;

const read = computed<LiveFile | null>(() => props.incoming ? liveFileFromIncoming(props.incoming) : liveFileFromArgs(props.name, props.args));
// What was last readable stays on screen through a moment of nothing to
// read (the call's arguments between one form and the next), so the lines
// are not taken down and drawn again.
let lastRead: LiveFile | null = null;
const file = computed<LiveFile | null>(() => (lastRead = read.value ?? lastRead));
const complete = computed(() => !props.incoming && !!file.value);
// What has arrived, in characters of text. While the arguments outgrow the
// tail the page keeps, what was let go counts too (by its raw length, close
// enough), so the number only grows and the typing never runs backwards.
const typed = computed(() => {
  const value = file.value;
  if (!value) return 0;
  const clippedBefore = props.incoming && value.clipped ? Math.max(0, props.incoming.bytes - (props.incoming.tail?.length ?? 0)) : 0;
  return clippedBefore + typedLength(value, props.name);
});

const shown = ref(0);
// The engine's own count, mirrored so the view hides new text in the same
// render that brings it, not one frame later.
const target = ref(0);
const reveal = createReveal(value => { shown.value = value; }, {
  ...(props.scheduler !== undefined ? { scheduler: props.scheduler } : {}),
  reducedMotion: prefersReducedMotion,
});
const source = shallowRef<"incoming" | "args" | null>(null);
watch([typed, () => !!props.incoming], ([total, fromIncoming]) => {
  const kind = fromIncoming ? "incoming" : "args";
  // The complete arguments measure the same text exactly: what is still to
  // type stays to type, so nothing jumps when the call starts.
  // Arguments arriving after complete ones are another call's, whose host
  // was kept (the same id in another conversation): it types from the start.
  if (source.value === "args" && kind === "incoming") {
    reveal.setTarget(0);
    reveal.setTarget(total);
    serverCounts.value = null;
  } else if (source.value && source.value !== kind) reveal.rebase(total);
  else reveal.setTarget(total);
  source.value = kind;
  if (complete.value) reveal.finish();
  if (!props.live) reveal.flush();
  target.value = reveal.target;
}, { immediate: true });
onBeforeUnmount(() => reveal.stop());

const hidden = computed(() => Math.max(0, target.value - shown.value));

// ── a write replacing a file ────────────────────────────────────────────────
// The comparison stays through the moment the arguments are complete and the
// call has not yet answered: the box does not go back to typed lines.
const preview = shallowRef<WritePreview | null>(null);
watch(() => props.incoming?.write_preview, value => { if (value) preview.value = value; }, { immediate: true });
// An empty final diff is also final: no-op and oversized receipts must not
// resurrect the last preview or colour all of the replacement text.
const finishedDiff = computed(() => !!props.result && (props.name === "edit" || props.result.created === false));
const rewriting = computed(() => props.name === "write" && props.result?.created !== true && (!!preview.value || finishedDiff.value));
// While it arrives: how far along the file it has come (the page counts the lines as they come, the server
// only every so often) and whether it is too far from the file to compare.
const rewrite = computed(() => {
  const value = preview.value;
  if (!value || finishedDiff.value || !props.incoming) return undefined;
  return { reached: Math.max(value.reached, props.incoming.lines ?? 0), base: value.base, over: !!value.over };
});

const view = computed(() => {
  if (finishedDiff.value) return { rows: diffRows(props.result?.diff ?? ""), earlier: 0 };
  if (rewriting.value) {
    return { rows: diffRows(preview.value?.diff ?? ""), earlier: preview.value?.earlier ?? 0 };
  }
  const value = file.value;
  if (!value) return { rows: [], earlier: 0, added: 0, removed: 0 };
  if (props.name === "write") {
    const visible = value.content.slice(0, Math.max(0, value.content.length - hidden.value));
    // Line numbers count every break the file has up to what is shown: the
    // page counted them as they came (incoming.lines), less those still hidden.
    let newlines: number | undefined;
    if (props.incoming && props.incoming.lines !== undefined) {
      const hiddenText = value.content.slice(visible.length);
      newlines = Math.max(0, props.incoming.lines - (hiddenText.match(/\n/g)?.length ?? 0));
    }
    const { rows, earlier } = writeRows(visible, { clipped: value.clipped, newlines, maxRows: MAX_ROWS });
    return { rows, earlier };
  }
  const total = typedLength(value, "edit");
  return editRows(value.edits, Math.max(0, total - hidden.value), MAX_ROWS);
});

// A sampled count can cover text missing from a clipped argument tail. Never
// let it override complete edit arguments or an actual execution receipt.
const serverCounts = shallowRef<{ added: number; removed: number } | null>(null);
watch(() => props.incoming && [props.incoming.preview_added, props.incoming.preview_removed, props.incoming.lines] as const, value => {
  if (!value) return;
  const [added, removed, lines] = value;
  if (added !== undefined || removed !== undefined) serverCounts.value = { added: added ?? 0, removed: removed ?? 0 };
  else if (props.name === "write" && lines !== undefined) serverCounts.value = { added: lines, removed: 0 };
}, { immediate: true });
// A server count of nothing at all (it could not tell yet) says less than the text does — except for a
// rewrite, where nothing is what it has changed so far.
const counts = computed(() => {
  if (finishedDiff.value || props.result?.added !== undefined || props.result?.removed !== undefined) {
    return { added: props.result?.added ?? 0, removed: props.result?.removed ?? 0 };
  }
  if (props.name === "edit") {
    if (file.value?.clipped && serverCounts.value) return serverCounts.value;
    const value = view.value;
    return "added" in value ? { added: value.added, removed: value.removed } : { added: 0, removed: 0 };
  }
  if (rewriting.value) return serverCounts.value ?? { added: 0, removed: 0 };
  return serverCounts.value && serverCounts.value.added + serverCounts.value.removed > 0
    ? serverCounts.value : file.value ? liveChange(file.value, props.name) : { added: 0, removed: 0 };
});
watch(() => [counts.value.added, counts.value.removed], ([added, removed]) => emit("stats", { added, removed }), { immediate: true });
// Nothing to draw counts as settled too: the host need not wait for it. A rewrite types nothing out.
const settled = computed(() => !props.incoming && (finishedDiff.value || rewriting.value || !file.value || hidden.value === 0));
watch(settled, value => emit("settled", value), { immediate: true });
// Still typing: folded work keeps this step in view until it is not.
watch(() => [props.callId, props.live && !settled.value && !!file.value] as const, ([id, typing], previous) => {
  if (previous?.[0] && previous[0] !== id) typingFileCalls.delete(previous[0]);
  if (!id) return;
  if (typing) typingFileCalls.add(id);
  else typingFileCalls.delete(id);
}, { immediate: true });
onBeforeUnmount(() => { if (props.callId) typingFileCalls.delete(props.callId); });
</script>

<template>
  <LiveFileDiff v-if="file || finishedDiff" class="live-file" :path="result?.path || file?.path || null" :added="counts.added" :removed="counts.removed" :show-removed="name === 'edit' || rewriting || counts.removed > 0" :rows="view.rows" :earlier="view.earlier"
    :rewrite="rewrite" :top="finishedDiff" :data-rewrite="rewriting || undefined" :data-settled="settled || undefined" />
</template>

<style scoped>
.live-file { margin: 6px 0 4px; }
</style>
