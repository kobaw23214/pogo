<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from "vue";
import { useEventListener, useResizeObserver } from "@vueuse/core";
import { Wand } from "@/components/icons/lineIcons";
import { createTipScheduler } from "@/components/base/tip";
import RailPreviewCard from "./RailPreviewCard.vue";
import { rovingIndex, rovingMove } from "@/components/base/roving";
import { railTickCap, railTicks } from "@/agent/railTicks";
import { useAgentPageContext } from "@/agent/page/context";

// The turn rail (ui-details 31): a short stack of ticks at the conversation's
// right edge, one per question, the current one longer and darker. Pointing
// at the stack — or pressing Enter on it — opens the list of questions; a row
// scrolls the conversation to that turn.
//
//   ─                 ┌──────────────────────────────────┐
//   ─                 │ Look over this workspace         │
//   ──   →  hover  →  │ Where should the tests go        │
//   ─                 │▌Add run steps to the README     ▐│
//   ─                 │ Fix the login page's error       │
//                     └──────────────────────────────────┘
//
// A conversation with more turns than the stack has room for draws one tick
// per run of turns (agent/railTicks.ts); the list always has them all.
//
// Nothing here follows the scroll position. The rail it replaces drew a dot
// per turn on a track, each a positioned, transformed layer, with a fill for
// the scroll progress: at 200 turns that was two hundred layers for the
// browser to hit-test, lay out and paint on every frame of a scroll, and a
// fill to redraw — most of each frame on a slow machine. Here the only thing
// a scroll changes is which tick is the long one, and only when the reader
// crosses into another turn. The list is built when it opens.
//
// KEYBOARD (ui-details 45). The stack is the rail's one stop in the tab order,
// however long the conversation. Enter, Space, ↑ or ↓ opens the list with
// focus on the question in view, Home and End on the first and the last; in
// the list ↑ ↓ Home End move between the turns and Enter scrolls to the one in
// focus; Esc closes and returns focus to the stack; Tab leaves and closes.
const {
  t, locale, scroller, railVisible, railEntries, railActiveEntry, railQuestionCount, jumpToTurn, railAnswerOf, fmtTime,
} = useAgentPageContext();

type Entry = (typeof railEntries.value)[number];

const root = ref<HTMLElement | null>(null);
const stack = ref<HTMLButtonElement | null>(null);
const list = ref<HTMLElement | null>(null);
const listId = `rail-list-${useId()}`;
const previewId = `rail-preview-${useId()}`;

/** How tall the rail is, for how many ticks fit; and how wide the conversation's own scrollbar is, to stand clear of it. */
const height = ref(0);
const inset = ref(0);
function measure() {
  height.value = root.value?.clientHeight ?? 0;
  const box = scroller.value;
  inset.value = box ? Math.max(0, box.offsetWidth - box.clientWidth) : 0;
}
useResizeObserver(root, measure);
watch(root, measure, { flush: "post" });

const ticks = computed(() => railTicks(railEntries.value.length, railTickCap(height.value), railActiveEntry.value));
const title = computed(() => t("conversationRail.title", { n: railQuestionCount.value }, railQuestionCount.value));

/** The list's rows: worded when the entries or the language change, not per render. */
const rows = computed(() => {
  void locale.value;
  return railEntries.value.map((entry: Entry) => {
    const text = entry.dot.question;
    const time = entry.dot.ts ? fmtTime(entry.dot.ts) : "";
    return {
      id: entry.dot.id, entry, text, time, marker: entry.dot.marker,
      question: text,
    };
  });
});

/* Opening and closing. Pointing opens after a moment and closes a moment
 * after leaving, so crossing the edge on the way to the scrollbar does not
 * flash a list. The keyboard and a tap open and close at once. */
const open = ref(false);
/** Whether pointing opened it: then leaving closes it, wherever focus is. Opened from the keyboard, it stays until Esc or Tab. */
let byPointer = false;
/** The row that takes Tab's place in the list: focus moves among the rows with the arrows. */
const focusIndex = ref(0);
let showTimer: ReturnType<typeof setTimeout> | undefined;
let hideTimer: ReturnType<typeof setTimeout> | undefined;
const clearTimers = () => { clearTimeout(showTimer); clearTimeout(hideTimer); };
onBeforeUnmount(clearTimers);

const currentRow = () => Math.max(0, railActiveEntry.value);
function rowElement(index: number): HTMLElement | null {
  return list.value?.querySelector<HTMLElement>(`[data-rail-row="${index}"]`) ?? null;
}

// Share the tooltip's delay and neighbour grace period, but give an answer
// its own surface. Only the card being read asks for the answer's text.
const preview = ref<HTMLElement | null>(null);
const previewIndex = ref<number | null>(null);
const previewRow = computed(() => previewIndex.value === null ? undefined : rows.value[previewIndex.value]);
const previewAnswer = computed(() => {
  const entry = previewRow.value?.entry;
  return entry ? railAnswerOf(entry.dot) : "";
});
const previewPosition = ref<{ left: number; top: number } | null>(null);
function placePreview() {
  const row = previewIndex.value === null ? null : rowElement(previewIndex.value);
  const card = preview.value;
  if (!row || !card) return;
  const rect = row.getBoundingClientRect();
  const viewport = document.documentElement;
  // A phone may not fit a list and card side by side. Keep the card in the
  // window even then; on wider screens its top follows the row on the left.
  previewPosition.value = {
    left: Math.max(8, Math.min(rect.left - card.offsetWidth - 8, viewport.clientWidth - card.offsetWidth - 8)),
    top: Math.max(8, Math.min(rect.top, viewport.clientHeight - card.offsetHeight - 8)),
  };
}
const previewScheduler = createTipScheduler<number>({
  show(index) {
    previewPosition.value = null;
    previewIndex.value = index;
    void nextTick(placePreview);
  },
  hide() { previewIndex.value = null; },
});
function onRowFocus(index: number) {
  focusIndex.value = index;
  previewScheduler.focus(index);
}
function onRowPointer(event: PointerEvent, index: number) {
  if (event.pointerType !== "touch") previewScheduler.hover(index);
}
watch([previewRow, previewAnswer], () => nextTick(placePreview), { flush: "post" });
useResizeObserver(preview, placePreview);
useEventListener(scroller, "scroll", () => previewScheduler.dismiss(), { passive: true });
useEventListener("resize", () => previewScheduler.dismiss());
useEventListener("keydown", (event: KeyboardEvent) => {
  if (event.key !== "Escape") return;
  previewScheduler.dismiss();
  if (open.value && byPointer) hide(false);
});
onBeforeUnmount(() => previewScheduler.dismiss());

/** Shows the list with one question in view — the current one unless told — and, with `focus`, moves the keyboard to it. */
function show(focus: boolean, at = currentRow()) {
  clearTimers();
  byPointer = !focus;
  focusIndex.value = Math.max(0, Math.min(rows.value.length - 1, at));
  open.value = true;
  void nextTick(() => {
    const row = rowElement(focusIndex.value);
    row?.scrollIntoView({ block: "center" });
    if (focus) row?.focus({ preventScroll: true });
  });
}
function hide(returnFocus: boolean) {
  clearTimers();
  previewScheduler.dismiss();
  const inside = !!list.value?.contains(document.activeElement);
  open.value = false;
  if (returnFocus && inside) stack.value?.focus();
}
function onPointerEnter() {
  clearTimers();
  if (!open.value) showTimer = setTimeout(() => show(false), 120);
}
function onPointerLeave() {
  clearTimers();
  previewScheduler.leave();
  if (open.value && byPointer) hideTimer = setTimeout(() => hide(false), 160);
}
function onFocusOut(event: FocusEvent) {
  if (!open.value || root.value?.contains(event.relatedTarget as Node | null)) return;
  // Focus left the rail: close, unless the pointer is holding it open.
  if (!(byPointer && root.value?.matches(":hover"))) hide(false);
}
function onStackKey(event: KeyboardEvent) {
  if (event.key === "Escape" && open.value) { event.stopPropagation(); hide(false); return; }
  // With a modifier these are the browser's or the system's keys, not the rail's.
  if (event.altKey || event.ctrlKey || event.metaKey) return;
  // ↑ ↓ Home End are the keys between turns (ui-details 45). From the one stop
  // they open the list where they would have gone: at the turn in view, or at
  // either end.
  if (event.key === "ArrowDown" || event.key === "ArrowUp") { event.preventDefault(); show(true); }
  else if (event.key === "Home") { event.preventDefault(); show(true, 0); }
  else if (event.key === "End") { event.preventDefault(); show(true, rows.value.length - 1); }
}
function onListKey(event: KeyboardEvent) {
  if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); hide(true); return; }
  if (event.altKey || event.ctrlKey || event.metaKey) return;
  const move = rovingMove(event.key, "vertical");
  if (!move) return;
  event.preventDefault();
  // Not wrapping: in a long list, End and Home say "the other end" better than running off one.
  const count = rows.value.length;
  const at = focusIndex.value;
  focusIndex.value = move === "next" ? Math.min(count - 1, at + 1) : move === "prev" ? Math.max(0, at - 1) : rovingIndex(count, at, move);
  void nextTick(() => { const row = rowElement(focusIndex.value); row?.focus({ preventScroll: true }); row?.scrollIntoView({ block: "nearest" }); });
}
function jump(entry: Entry, index: number) {
  previewScheduler.dismiss();
  focusIndex.value = index;
  jumpToTurn(entry.dot);
}
// A conversation that shrank below the rail's threshold takes the list with it.
watch(railVisible, (visible) => { if (!visible) { clearTimers(); previewScheduler.dismiss(); open.value = false; } });
</script>

<template>
  <div
    v-if="railVisible"
    ref="root"
    class="turn-rail"
    :class="{ open }"
    :style="{ right: `${inset}px` }"
    @mouseenter="onPointerEnter"
    @mouseleave="onPointerLeave"
    @focusout="onFocusOut"
  >
    <button
      ref="stack"
      type="button"
      class="rail-stack"
      :aria-expanded="open"
      :aria-controls="open ? listId : undefined"
      :aria-label="title"
      data-testid="turn-rail"
      @click="open ? hide(false) : show(true)"
      @keydown="onStackKey"
    >
      <span v-for="i in ticks.count" :key="i" class="rail-tick" :class="{ current: i - 1 === ticks.current }" />
    </button>
    <div v-if="open" :id="listId" class="rail-list" role="group" :aria-label="title" data-testid="turn-rail-list" @keydown="onListKey">
      <div ref="list" class="rail-rows" @scroll.passive="placePreview">
        <button
          v-for="(row, i) in rows"
          :key="row.id"
          v-memo="[row, i === railActiveEntry, i === focusIndex, i === previewIndex]"
          type="button"
          class="rail-row"
          :class="{ current: i === railActiveEntry }"
          :tabindex="i === focusIndex ? 0 : -1"
          :aria-current="i === railActiveEntry ? 'true' : undefined"
          :aria-describedby="i === previewIndex ? previewId : undefined"
          :data-rail-row="i"
          :data-user-id="row.id"
          @click="jump(row.entry, i)"
          @pointerenter="onRowPointer($event, i)"
          @pointerleave="previewScheduler.leave()"
          @focus="onRowFocus(i)"
          @blur="previewScheduler.blur()"
        >
          <!-- Skill invocations keep their glyph because they are also the person's questions. -->
          <el-icon v-if="row.marker === 'skill'" class="rail-kind" aria-hidden="true"><Wand /></el-icon>
          <span class="rail-row-text">{{ row.text }}</span>
        </button>
      </div>
    </div>
  </div>
  <Teleport to="body">
    <Transition name="rail-preview">
      <div
        v-if="previewRow"
        ref="preview"
        class="rail-preview"
        :style="{ left: `${previewPosition?.left ?? 0}px`, top: `${previewPosition?.top ?? 0}px`, visibility: previewPosition ? undefined : 'hidden' }"
      >
        <RailPreviewCard :id="previewId" :question="previewRow.question" :time="previewRow.time" :answer="previewAnswer" />
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped lang="scss">
/* The rail's column: the full height of the conversation at its right edge,
   so the stack can sit at mid-height and the list can centre on it. It takes
   no clicks itself — only the stack and the list do. */
.turn-rail {
  position: absolute;
  top: 0;
  bottom: 0;
  right: 0;
  z-index: 5;
  display: flex;
  align-items: center;
  pointer-events: none;

  &.open { z-index: 30; }
}

/* Board 31: lines 12 wide and 2 thick, 8 apart, 12 from the edge; the
   current one 20 wide in the text colour. The padding is the target. */
.rail-stack {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 8px;
  padding: 12px 12px 12px 10px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: none;
  cursor: pointer;
  pointer-events: auto;
}
.rail-tick {
  width: 12px;
  height: 2px;
  border-radius: 1px;
  background: var(--el-text-color-placeholder);
}
.rail-tick.current { width: 20px; background: var(--el-text-color-primary); }
.rail-stack:hover .rail-tick:not(.current), .open .rail-tick:not(.current) { background: var(--el-text-color-secondary); }

/* The list, over the stack: 250 wide, 10 from the edge, the menu's surface. */
.rail-list {
  position: absolute;
  top: 50%;
  right: 10px;
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  width: 250px;
  max-width: calc(100vw - 32px);
  max-height: min(420px, calc(100% - 24px));
  padding: 6px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--el-box-shadow);
  color: var(--el-text-color-primary);
  transform: translateY(-50%);
  pointer-events: auto;
}
.rail-rows { min-height: 0; overflow-y: auto; overscroll-behavior: contain; scrollbar-width: thin; }
.rail-row {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  height: 32px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: none;
  color: inherit;
  font: inherit;
  font-size: var(--pg-font-aux);
  text-align: left;
  cursor: pointer;

  &:hover { background: var(--pg-chrome-hover); }
  &:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
  &.current { background: var(--pg-chrome-active); font-weight: 500; }
}
.rail-row-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rail-kind { flex: none; width: 14px; height: 14px; color: var(--el-text-color-secondary); font-size: var(--pg-font-ui); }

.rail-preview {
  position: fixed;
  z-index: var(--pg-z-popup);
  pointer-events: none;
}
.rail-preview-enter-active {
  transition: opacity var(--pg-dur-fast) var(--pg-ease), transform var(--pg-dur-fast) var(--pg-ease);
}
.rail-preview-leave-active { transition: opacity var(--pg-dur-fast) var(--pg-ease); }
.rail-preview-enter-from { opacity: 0; transform: translateX(3px); }
.rail-preview-leave-to { opacity: 0; }
@media (prefers-reduced-motion: reduce) {
  .rail-preview-enter-active { transition: opacity var(--pg-dur-fast) var(--pg-ease); }
  .rail-preview-enter-from { transform: none; }
}
</style>
