<script setup lang="ts">
import { computed, nextTick, onBeforeUpdate, onMounted, onUpdated, ref, watch } from "vue";
import LinkButton from "@/components/LinkButton.vue";
import LogLines from "./LogLines.vue";
import { findIn, useLog } from "./logHighlight";
import type { OutputHead } from "./useBuildOutput";
import { useServiceWords } from "./useServiceWords";

/**
 * Output as the panel draws it, 12/20 in the type of code and coloured as a
 * console colours it (logHighlight.ts): the newest lines at the bottom and
 * followed there, unless the reader has scrolled up. Of an output read from
 * its end (useBuildOutput.ts), `head` says what is above the first line read,
 * `above` counts the lines put there, and coming up near the top asks for
 * earlier ones (`earlier`); what is on show stays where it was as they come.
 * The `head` slot is drawn above the lines.
 */
const props = withDefaults(defineProps<{ text: string; label: string; follow?: boolean; query?: string; at?: number; head?: OutputHead; above?: number }>(), { follow: false, query: "", at: -1, head: "", above: 0 });
const emit = defineEmits<{ left: []; found: [count: number]; earlier: [] }>();
const { say } = useServiceWords();
/** How many lines are drawn; the ones before them on request. Lines put above are drawn as well. */
const STEP = 1500;
/** How near the top, at least, earlier lines are asked for: half the box where that is more. */
const NEAR_TOP = 240;
const extra = ref(0), box = ref<HTMLElement | null>(null);
/** Read as it grows: a page that adds lines reads only those, and only the lines drawn are coloured. */
const log = useLog(() => props.text);
const from = computed(() => Math.max(0, log.value.count - STEP - extra.value - props.above));
const shown = computed(() => log.value.lines(from.value));
/** The ids of the lines that hold what is looked for, in the text as shown (no colour codes). */
const found = computed(() => findIn(log.value, props.query));
const foundSet = computed(() => new Set(found.value));
watch(() => found.value.length, count => emit("found", count), { immediate: true });
const marked = computed(() => props.at >= 0 ? found.value[props.at] ?? -1 : -1);
watch(marked, async id => {
  if (id < 0) return;
  const index = id - log.value.firstId;
  if (index < from.value) extra.value = log.value.count - STEP - props.above - index + 50;
  await nextTick();
  box.value?.querySelector(`[data-line="${id}"]`)?.scrollIntoView({ block: "center" });
});
const toEnd = () => { if (box.value) box.value.scrollTop = box.value.scrollHeight; };
watch([() => props.text, () => props.follow], async () => { if (!props.follow) return; await nextTick(); toEnd(); }, { immediate: true, flush: "post" });

// ── lines that come above ───────────────────────────────────────────────────
// What the reader looks at stays where it was: as far from the bottom as it was before they were drawn. (The box does not
// leave this to the browser, which some do not do and others would do twice.)
let keep: number | null = null, seenAbove = props.above;
function keepPlace() { const el = box.value; if (el && !props.follow) keep = el.scrollHeight - el.scrollTop; }
onBeforeUpdate(() => { if (props.above > seenAbove) keepPlace(); seenAbove = props.above; });
function nearTop() {
  const el = box.value;
  if (!el || props.head !== "more" || from.value > 0 || !el.clientHeight) return;
  // While the newest lines are followed the box is at its end, or about to be: only one they do not fill asks for more.
  if (props.follow ? el.scrollHeight > el.clientHeight + 1 : el.scrollTop > Math.max(NEAR_TOP, el.clientHeight / 2)) return;
  emit("earlier");
}
// Once the reader has left the end, where they are counts.
watch(() => props.follow, async () => { await nextTick(); nearTop(); });
onUpdated(() => {
  const el = box.value;
  if (el && keep !== null) el.scrollTop = el.scrollHeight - keep;
  keep = null;
  nearTop();
});
onMounted(nearTop);
function showEarlier() { keepPlace(); extra.value += STEP; }
function onScroll() {
  const el = box.value;
  if (el && props.follow && el.scrollHeight - el.scrollTop - el.clientHeight > 40) emit("left");
  nearTop();
}
/** What is copied: what is selected, else the lines on show, as plain text. */
defineExpose({ toEnd, selectionText: () => { const picked = typeof window === "undefined" ? "" : window.getSelection()?.toString() ?? ""; return picked || log.value.text(from.value); } });
</script>

<template>
  <div ref="box" class="output" tabindex="0" role="group" :aria-label="label" @scroll.passive="onScroll">
    <p v-if="from > 0" class="earlier">{{ say('logs.earlier', { n: from }, from) }}<LinkButton @click="showEarlier">{{ say('logs.showEarlier') }}</LinkButton></p>
    <slot v-else name="head" />
    <LogLines :lines="shown" :found="foundSet" :at="marked" :masked="say('logs.masked')" />
    <slot />
  </div>
</template>

<style scoped>
.output { overflow: auto; overflow-anchor: none; overscroll-behavior: contain; padding: 10px 12px; color: var(--el-text-color-regular); font: var(--pg-font-note)/1.25rem var(--pg-mono); }
.output:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.earlier { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; margin: 0 0 4px; color: var(--el-text-color-secondary); font-family: var(--el-font-family, inherit); }
</style>
