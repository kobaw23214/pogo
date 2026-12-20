<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Icon } from "@iconify/vue/offline";
import { Lightning } from "@/components/icons/lineIcons";
import type { MessageInputPart } from "@/api/types";
import { starterIconFor } from "@/components/starterIcons";
import ShortcutDetails from "./ShortcutDetails.vue";
import { shortcutSearchSegments } from "./shortcutPresentation";

const props = defineProps<{ title: string; content: string; icon?: string; language?: string; parts?: MessageInputPart[]; detailsOnly?: boolean; highlight?: string }>();
const { t } = useI18n();
const trigger = ref<HTMLButtonElement>();
const panel = ref<HTMLDivElement>();
const popover = ref<{ popperRef?: { popperInstanceRef?: { update: () => unknown } } }>();
const visible = ref(false);
const pinned = ref(false);
const iconName = computed(() => starterIconFor(props.icon));
const titleSegments = computed(() => shortcutSearchSegments(props.title, props.highlight || ""));
let closeTimer: ReturnType<typeof setTimeout> | undefined;
let openTimer: ReturnType<typeof setTimeout> | undefined;
// ui-details 47: the card opens after the pointer rests on the reference for
// half a second (33: the same wait as a tip), or on a click; Tab passing over
// a reference no longer opens it.
const REST = 500;
function enter() { clearTimeout(closeTimer); clearTimeout(openTimer); visible.value = true; }
function rest() { clearTimeout(closeTimer); if (visible.value) return; clearTimeout(openTimer); openTimer = setTimeout(() => { visible.value = true; }, REST); }
function leave() { clearTimeout(openTimer); clearTimeout(closeTimer); if (!pinned.value) closeTimer = setTimeout(() => { visible.value = false; }, 180); }
function close(restoreFocus = false) { clearTimeout(closeTimer); clearTimeout(openTimer); visible.value = false; pinned.value = false; if (restoreFocus && trigger.value && document.activeElement !== trigger.value) trigger.value.focus(); }
/** A click pins the card open; Enter or Space (a click with no pointer) also takes focus into it. */
function toggle(event?: MouseEvent) {
  clearTimeout(openTimer);
  pinned.value = !pinned.value; visible.value = true;
  if (!pinned.value) { leave(); return; }
  // Only while it is still open: an Esc pressed before this runs has closed it,
  // and focus landing in the leaving card would open it again (focusin).
  if (event && event.detail === 0) void nextTick(() => setTimeout(() => { if (visible.value && pinned.value) panel.value?.querySelector<HTMLElement>(".shortcut-details-body")?.focus(); }, 0));
}
function outside(event: PointerEvent) { const target = event.target as Node; if (!trigger.value?.contains(target) && !panel.value?.contains(target)) close(); }
function escape(event: KeyboardEvent) { if (event.key === "Escape" && visible.value) { event.preventDefault(); event.stopPropagation(); close(true); } }
watch(visible, open => { if (open) document.addEventListener("pointerdown", outside, true); else document.removeEventListener("pointerdown", outside, true); });
// With lazy popover mounting the positioning layer may first see visible=true.
// Observe our mounted panel as well so expanding a nested snapshot or changing
// syntax repositions the larger surface instead of leaving its footer offscreen.
watch(panel, (element, _previous, cleanup) => {
  if (!element || typeof ResizeObserver === "undefined") return;
  const observer = new ResizeObserver(() => { popover.value?.popperRef?.popperInstanceRef?.update(); });
  observer.observe(element);
  cleanup(() => observer.disconnect());
}, { flush: "post" });
onBeforeUnmount(() => { clearTimeout(closeTimer); clearTimeout(openTimer); document.removeEventListener("pointerdown", outside, true); });
</script>

<template>
  <ShortcutDetails v-if="detailsOnly" :title="title" :content="content" :icon="icon" :language="language" :parts="parts" />
  <span v-else class="shortcut-reference" data-testid="shortcut-reference" @keydown="escape">
    <el-popover ref="popover" :visible="visible" :width="'min(520px, calc(100vw - 24px))'" placement="top-start" popper-class="shortcut-reference-popover" :show-arrow="true" :persistent="false" :popper-options="{ strategy: 'fixed', modifiers: [{ name: 'preventOverflow', options: { padding: 12, altAxis: true, tether: false } }, { name: 'flip', options: { padding: 12 } }] }">
      <template #reference><button ref="trigger" type="button" class="shortcut-reference-trigger" :class="{ active: visible }" :aria-label="t('shortcuts.preview', { title })" aria-haspopup="dialog" :aria-expanded="visible" data-reference-kind="shortcut" @mouseenter="rest" @mouseleave="leave" @click.stop="toggle"><Icon v-if="iconName" :icon="iconName" aria-hidden="true" /><Lightning v-else class="shortcut-reference-mark" /><span><template v-for="(segment, index) in titleSegments" :key="index"><mark v-if="segment.match">{{ segment.text }}</mark><template v-else>{{ segment.text }}</template></template></span></button></template>
      <div ref="panel" class="shortcut-reference-preview" role="dialog" :aria-label="title" @mouseenter="enter" @mouseleave="leave" @focusin="enter" @focusout="leave" @keydown="escape">
        <ShortcutDetails :title="title" :content="content" :icon="icon" :language="language" :parts="parts" closable @close="close(true)" />
      </div>
    </el-popover>
  </span>
</template>

<style scoped>
.shortcut-reference { display:inline; min-width:0; max-width:100%; font:inherit; vertical-align:baseline; }
.shortcut-reference-trigger { display:inline-flex; align-items:center; vertical-align:baseline; gap:5px; min-width:0; max-width:min(100%,300px); margin:1px 3px; padding:1px 7px; border:1px solid color-mix(in srgb,var(--el-color-primary) 28%,transparent); border-radius:var(--pg-radius-control); background:color-mix(in srgb,var(--el-color-primary) 8%,transparent); color:var(--pg-accent-text); font:inherit; font-size:.9em; line-height:1.65; white-space:nowrap; cursor:pointer; }
.shortcut-reference-trigger span { overflow:hidden; text-overflow:ellipsis; }.shortcut-reference-trigger svg { width:14px; height:14px; flex:none; }.shortcut-reference-trigger:hover,.shortcut-reference-trigger.active { border-color:var(--el-color-primary); background:var(--el-color-primary-light-9); }
.shortcut-reference-preview { display:flex; flex-direction:column; color:var(--el-text-color-primary); min-width:0; min-height:0; max-width:100%; white-space:normal; }
.shortcut-reference-trigger:focus-visible { outline:2px solid var(--el-color-primary); outline-offset:2px; }
mark { padding:0 1px; border-radius:2px; background:color-mix(in srgb,var(--el-color-primary) 22%,transparent); color:inherit; }
</style>

<style>
/* A card, as 47 draws it: 520 wide, at most 420 high, the head, body and foot
   inside it drawing their own spacing. */
.shortcut-reference-popover.el-popover { --shortcut-details-max-height:min(420px,calc(100dvh - 64px)); box-sizing:border-box; max-width:calc(100vw - 24px); padding:0; overflow:hidden; border-radius:var(--pg-radius-card); white-space:normal; }
</style>
