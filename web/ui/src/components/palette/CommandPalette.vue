<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { paletteGroups, narrow, type PaletteGroup, type PaletteItem, type PaletteSubmenu } from "@/agent/commandPalette";
import PaletteRow from "./PaletteRow.vue";
import KeyCaps from "./KeyCaps.vue";
import { ChevronRight, Search } from "@/components/icons/lineIcons";

/**
 * The command palette (⌘K, ui-details 24): one box that finds a session or
 * does something. 640 wide, high on the page; a search field, then sessions
 * with their state and actions with their keys. Focus stays in the field; the
 * arrows move the highlight, Enter opens, Esc closes. Typing narrows both
 * groups at once. An action with a list of its own (the skins) opens that list
 * in the same box, and Esc comes back from it.
 */
const props = defineProps<{
  open: boolean;
  sessions: PaletteGroup;
  actions: PaletteGroup;
  /** Sessions found by what was said in them, for what is typed now (the owner searches). */
  found?: PaletteGroup;
  /** That search is under way: "nothing matched" waits for it. */
  searching?: boolean;
  /** Drawn where it stands rather than over the page (tests). */
  inline?: boolean;
}>();
const emit = defineEmits<{
  "update:open": [open: boolean];
  /** What is typed in the main list, for the owner to search what was said. */
  query: [text: string];
  /** `parent` is the action whose own list the item came from. */
  pick: [group: string, id: string, parent?: string];
}>();
const { t } = useI18n();

const query = ref("");
const sub = ref<{ parent: PaletteItem; menu: PaletteSubmenu } | null>(null);
const scrim = ref<HTMLElement>();
const input = ref<HTMLInputElement>();
const list = ref<HTMLElement>();
const active = ref(0);
let returnFocus: HTMLElement | null = null;

const groups = computed<PaletteGroup[]>(() => {
  if (sub.value) {
    const items = narrow(query.value, sub.value.menu.items, Infinity, Infinity);
    return items.length ? [{ id: "sub", heading: sub.value.menu.heading, items }] : [];
  }
  return paletteGroups(query.value, props.sessions, props.actions, props.found);
});
// A list of its own (the skins) is not a search of sessions.
watch([query, sub], () => emit("query", sub.value ? "" : query.value));
const rows = computed(() => groups.value.flatMap((group) => group.items.map((item) => ({ group: group.id, item }))));
const optionId = (group: string, item: PaletteItem) => `palette-${group}-${item.id}`;
const activeRow = computed(() => rows.value[active.value]);
const placeholder = computed(() => sub.value?.menu.placeholder ?? t("commandPalette.placeholder"));
const hint = computed(() => sub.value?.menu.hint ?? t("commandPalette.hint"));

// The highlight starts on the one in use (a skin), else on the first row; it
// moves only when what is typed or which list changes, not when the sessions
// refresh underneath it.
watch([query, sub], () => {
  const current = query.value ? -1 : rows.value.findIndex((row) => row.item.current);
  active.value = Math.max(current, 0);
});
watch(() => rows.value.length, (count) => {
  if (active.value >= count) active.value = Math.max(count - 1, 0);
});
watch(active, async () => {
  await nextTick();
  const row = activeRow.value;
  if (row) list.value?.querySelector(`#${CSS.escape(optionId(row.group, row.item))}`)?.scrollIntoView({ block: "nearest" });
});

watch(() => props.open, async (open) => {
  if (typeof document === "undefined") return;
  if (open) {
    returnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    query.value = "";
    sub.value = null;
    active.value = 0;
    await nextTick();
    input.value?.focus();
    return;
  }
  // Back to where typing was, unless what was picked has put focus somewhere on
  // purpose. The box is still on the page while it fades out, so focus left in
  // its field counts as focus nowhere.
  await nextTick();
  const now = document.activeElement;
  if ((!now || now === document.body || !now.isConnected || scrim.value?.contains(now)) && returnFocus?.isConnected) returnFocus.focus();
  returnFocus = null;
}, { immediate: true });

function close() {
  emit("update:open", false);
}

function choose(group: string, item: PaletteItem) {
  if (item.submenu) {
    sub.value = { parent: item, menu: item.submenu };
    query.value = "";
    void nextTick(() => input.value?.focus());
    return;
  }
  if (sub.value) emit("pick", "sub", item.id, sub.value.parent.id);
  else emit("pick", group, item.id);
}

function leaveSub() {
  sub.value = null;
  query.value = "";
}

function onKeydown(event: KeyboardEvent) {
  // A box that is fading out takes no more keys: Enter must not act twice.
  if (!props.open) return;
  if (event.isComposing || event.keyCode === 229) return;
  const count = rows.value.length;
  switch (event.key) {
    case "ArrowDown":
      event.preventDefault();
      if (count) active.value = (active.value + 1) % count;
      break;
    case "ArrowUp":
      event.preventDefault();
      if (count) active.value = (active.value - 1 + count) % count;
      break;
    case "Enter":
      event.preventDefault();
      if (activeRow.value) choose(activeRow.value.group, activeRow.value.item);
      break;
    case "Escape":
      event.preventDefault();
      event.stopPropagation();
      if (sub.value) leaveSub();
      else close();
      break;
    case "Backspace":
      if (sub.value && !query.value) { event.preventDefault(); leaveSub(); }
      break;
    case "Tab":
      // The field is the box's one stop: focus does not wander out under it.
      event.preventDefault();
      break;
  }
}
</script>

<template>
  <Teleport to="body" :disabled="inline">
    <Transition name="palette">
    <div v-if="open" ref="scrim" class="palette-scrim" data-testid="command-palette" @mousedown.self="close">
      <div class="palette" role="dialog" aria-modal="true" :aria-label="t('commandPalette.label')">
        <div class="pal-search">
          <Search class="pal-search-icon" />
          <input
            ref="input"
            v-model="query"
            class="pal-input"
            role="combobox"
            aria-expanded="true"
            aria-autocomplete="list"
            aria-controls="palette-list"
            :aria-activedescendant="activeRow ? optionId(activeRow.group, activeRow.item) : undefined"
            :aria-label="placeholder"
            :placeholder="placeholder"
            spellcheck="false"
            autocomplete="off"
            @keydown="onKeydown"
          />
          <kbd class="pal-esc" aria-hidden="true">Esc</kbd>
        </div>
        <div id="palette-list" ref="list" class="pal-list" role="listbox" :aria-label="t('commandPalette.label')">
          <div v-for="group in groups" :key="group.id" class="pal-group" role="group" :aria-labelledby="`palette-${group.id}-heading`">
            <div :id="`palette-${group.id}-heading`" class="pal-heading">{{ group.heading }}</div>
            <!-- A row is drawn as a session is drawn wherever one is listed (PaletteRow). -->
            <PaletteRow
              v-for="item in group.items"
              :id="optionId(group.id, item)"
              :key="item.id"
              :active="activeRow?.item === item"
              :label="item.label"
              :query="query"
              :quote="item.quote"
              :status="item.status"
              :detail="item.detail"
              role="option"
              :aria-selected="activeRow?.item === item"
              :data-palette-row="`${group.id}:${item.id}`"
              @mousemove="active = rows.findIndex((row) => row.item === item)"
              @mousedown.prevent
              @click="choose(group.id, item)"
            >
              <template #icon>
                <span v-if="item.swatch" class="pal-swatch" aria-hidden="true"><i v-for="(colour, i) in item.swatch" :key="i" :style="{ background: colour }" /></span>
                <span v-else class="pal-icon" aria-hidden="true"><component :is="item.icon" v-if="item.icon" /></span>
              </template>
              <template #end>
                <KeyCaps v-if="item.keys" :keys="item.keys" />
                <ChevronRight v-if="item.submenu" class="pal-more" />
              </template>
            </PaletteRow>
          </div>
          <div v-if="!groups.length" class="pal-empty" role="status">{{ searching ? t("commandPalette.searching") : t("commandPalette.empty") }}</div>
        </div>
        <div class="pal-hint" aria-hidden="true">{{ hint }}</div>
      </div>
    </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.palette-scrim {
  position: fixed;
  inset: 0;
  z-index: var(--pg-z-popup);
  background: var(--el-overlay-color-lighter);
}
/* It arrives as a dialog does (ui-details 33): the scrim and the box together
   over the mid step, the box from 98%; it leaves a step faster, by fading
   only. The box is centred with a transform, so it grows with `scale`, which
   does not take the transform's place. With "reduce motion" the scale is
   dropped by the one global rule and the fade stays. */
.palette-enter-active { transition: opacity var(--pg-dur-mid) var(--pg-ease); }
.palette-enter-active .palette { transition: scale var(--pg-dur-mid) var(--pg-ease); }
.palette-leave-active { pointer-events: none; transition: opacity var(--pg-dur-fast) var(--pg-ease); }
.palette-enter-from,
.palette-leave-to { opacity: 0; }
.palette-enter-from .palette { scale: 0.98; }
/* 640 wide, centred, a little above the middle: where the eye already is. */
.palette {
  position: absolute;
  top: 12vh;
  left: 50%;
  display: flex;
  flex-direction: column;
  width: min(640px, calc(100vw - 32px));
  max-height: min(560px, 76vh);
  overflow: hidden;
  transform: translateX(-50%);
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  color: var(--el-text-color-primary);
  box-shadow: var(--el-box-shadow-dark);
}
.pal-search { display: flex; flex: none; align-items: center; gap: 10px; padding: 0 16px; border-bottom: 1px solid var(--el-border-color-lighter); }
.pal-search-icon { flex: none; width: 18px; height: 18px; color: var(--el-text-color-secondary); }
.pal-input {
  flex: 1;
  min-width: 0;
  height: 52px;
  padding: 0;
  border: 0;
  outline: none;
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-body);
}
.pal-input::placeholder { color: var(--el-text-color-placeholder); }
.pal-esc, .pal-row :deep(kbd) { flex: none; }
.pal-esc {
  padding: 0 5px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 4px;
  color: var(--el-text-color-secondary);
  font-family: inherit;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
}
.pal-list { flex: 1; min-height: 0; padding: 6px; overflow-y: auto; overscroll-behavior: contain; }
.pal-group + .pal-group { margin-top: 6px; }
.pal-heading { padding: 6px 10px 4px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-weight: 600; line-height: 1.125rem; }
/* A row's own look is PaletteRow's: what is drawn in it, here. */
.pal-icon { display: flex; flex: none; align-items: center; justify-content: center; width: 20px; height: 20px; color: var(--el-text-color-regular); }
.pal-icon :deep(svg) { width: 16px; height: 16px; }
.pal-swatch { display: inline-flex; flex: none; overflow: hidden; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-tag); }
.pal-swatch i { display: block; width: 10px; height: 18px; }
.pal-more { flex: none; width: 14px; height: 14px; color: var(--el-text-color-secondary); }
.pal-empty { padding: 18px 10px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); text-align: center; }
.pal-hint { flex: none; padding: 8px 16px 10px; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.125rem; }
@media (max-width: 480px) {
  .palette { top: 16px; max-height: calc(100dvh - 32px); }
  .pal-hint { display: none; }
}
</style>
