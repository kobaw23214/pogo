<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from "vue";
import { usePhoneLayout } from "@/agent/phoneLayout";
import { rovingIndex, rovingMove, typeaheadIndex } from "./roving";
import { isMenuItem, menuItemRole, menuItems, openingIndex, placeMenu, triggerMoved, useMenuHost, type MenuPlacement, type PgMenuEntry, type PgMenuItem } from "./menu";
import { Check } from "@/components/icons/lineIcons";

/**
 * The menu (ui-details 22): one look for every list of actions or choices that
 * opens from a button.
 *
 *   <PgMenu :items="items" @select="onSelect">
 *     <template #trigger="{ props }">
 *       <PgIconButton v-bind="props" :label="t('more')">…</PgIconButton>
 *     </template>
 *   </PgMenu>
 *
 * Rows are 36 high, 40 with a note at the right, 56 with a sentence under the
 * label. The current row of a choice carries a dark tick, not the accent. A
 * destructive row is red and sits behind a separator.
 *
 * KEYBOARD. On the trigger: Enter, Space or the down arrow opens it with focus
 * on the current row (the first, if none is ticked); the up arrow opens it on
 * the last. Inside: the arrows move and wrap, Home and End jump, a letter
 * jumps to the next row starting with it, Enter or Space chooses, Escape and
 * Tab close. However it closes from the keyboard, focus goes back to the
 * trigger — a menu that drops focus on the page makes the next Tab start from
 * the top.
 *
 * ON A PHONE, a menu that asks for it (`sheet`) rises from the bottom
 * instead (ui-details 66): over a dimmed page, as wide as the window (560 at
 * most), with what it is about at the top, rows 52 high and a 取消 under them.
 * Pressing the dimmed page cancels it as well. The keys are the same.
 *
 * IN A MODAL <dialog> it is drawn inside the dialog rather than on the page's
 * body (menuHost): the dialog sits above everything else and makes the page
 * under it inert. Esc there closes the menu and leaves the dialog open.
 *
 * WHY NOT el-dropdown. It always opens on its first row, has no tick, note or
 * two-line row, and its keyboard rules cannot be reached to test. This one is
 * small because the rules live in roving.ts and menu.ts as plain functions.
 * The el-dropdowns already in the app are restyled to match
 * (styles/_element.scss) and move over as their pages are redone.
 */
const props = withDefaults(
  defineProps<{
    items: readonly PgMenuEntry[];
    /** The menu's accessible name. Left out, the trigger names it. */
    label?: string;
    placement?: MenuPlacement;
    /** A fixed width in px; otherwise it is as wide as its longest row. */
    width?: number;
    /** Whether ticked rows are one choice (radios) or several (checkboxes). */
    selection?: "single" | "multiple";
    /** Phone-wide, rise from the bottom (ui-details 66) under this heading: what the actions are about. */
    sheet?: string;
    /** The sheet's way out at its foot. */
    cancelLabel?: string;
  }>(),
  { label: undefined, placement: "bottom-start", width: undefined, selection: "single", sheet: undefined, cancelLabel: undefined },
);

const emit = defineEmits<{ select: [key: string, item: PgMenuItem] }>();
const open = defineModel<boolean>("open", { default: false });

const uid = useId();
const triggerId = `${uid}-trigger`;
const menuId = `${uid}-menu`;

const anchor = ref<HTMLElement | null>(null);
const panel = ref<HTMLElement | null>(null);
/** The body, or the open modal dialog the trigger is in (menuHost). */
const host = useMenuHost(open, () => anchor.value);
const position = ref<{ left: number; top: number; origin: string; maxHeight?: number } | null>(null);
/** Where the trigger was when the menu was put against it (triggerMoved). */
let placedAt: { left: number; top: number } | null = null;

const phone = usePhoneLayout();
/** Rising from the bottom of a phone (ui-details 66): not put against its trigger. */
const asSheet = computed(() => props.sheet !== undefined && phone.value);
const rows = computed(() => menuItems(props.items));
const hasTicks = computed(() => rows.value.some((item) => item.checked !== undefined));
const enabled = (index: number) => !rows.value[index]?.disabled;
/** The position of an entry among the focusable rows. */
const rowIndex = (entry: PgMenuEntry) => (isMenuItem(entry) ? rows.value.indexOf(entry) : -1);

/** Which row takes focus once the menu is on screen. */
let openFrom: "first" | "last" = "first";
let typed = "";
let typedAt = 0;

function rowElements(): HTMLElement[] {
  return Array.from(panel.value?.querySelectorAll<HTMLElement>("[data-pg-menu-row]") ?? []);
}

function focusRow(index: number) {
  rowElements()[index]?.focus({ preventScroll: false });
}

function focusedRow(): number {
  return rowElements().indexOf(document.activeElement as HTMLElement);
}

function trigger(): HTMLElement | null {
  return anchor.value?.querySelector<HTMLElement>(`[id="${triggerId}"]`) ?? null;
}

function show(from: "first" | "last" = "first") {
  openFrom = from;
  open.value = true;
}

function close(returnFocus: boolean, byPointer = false) {
  if (!open.value) return;
  // Focus in the menu goes back to the trigger when the menu goes away under
  // it, from a scroll or a resize as from the keyboard: left on a row that is
  // fading out, it fell to the page once the row was gone. A pointer pressed
  // elsewhere takes focus where it went.
  const holding = !byPointer && typeof document !== "undefined" && !!panel.value?.contains(document.activeElement);
  open.value = false;
  placedAt = null;
  if (returnFocus) trigger()?.focus();
  else if (holding) trigger()?.focus({ preventScroll: true });
}

function place() {
  if (!anchor.value || !panel.value) return;
  if (asSheet.value) {
    // The sheet has its own place, the bottom; a scroll under it carries nothing away.
    placedAt = null;
    position.value = { left: 0, top: 0, origin: "50% 100%" };
    return;
  }
  const rect = anchor.value.getBoundingClientRect();
  placedAt = { left: rect.left, top: rect.top };
  const spot = placeMenu(
    { left: rect.left, top: rect.top, width: rect.width, height: rect.height },
    { width: panel.value.offsetWidth, height: panel.value.offsetHeight },
    { width: document.documentElement.clientWidth, height: document.documentElement.clientHeight },
    props.placement,
  );
  position.value = { left: spot.left, top: spot.top, origin: spot.origin, maxHeight: spot.maxHeight };
}

function onOutsidePointer(event: PointerEvent) {
  const target = event.target as Node | null;
  if (target && (panel.value?.contains(target) || anchor.value?.contains(target))) return;
  // The dimmed page under a sheet is its 取消: focus goes back to what opened it.
  if (asSheet.value) {
    close(true);
    return;
  }
  // The click is going somewhere else; focus follows it there, not back here.
  close(false, true);
}

function onOutsideScroll(event: Event) {
  if (event.target instanceof Node && panel.value?.contains(event.target)) return;
  // Only a scroll that carries the trigger away closes the menu (triggerMoved).
  // Any scroll at all used to: a keyboard user who opened a sidebar row's
  // menu just after the archive view cut the list short lost it a frame
  // later, to the list's own scroll reported late, with focus left on a row
  // that was fading out (e2e keys-archive, 11-16).
  if (asSheet.value) return;
  const rect = anchor.value?.getBoundingClientRect();
  if (rect && placedAt && !triggerMoved(placedAt, rect)) return;
  close(false);
}

const onResize = () => close(false);

function listen(on: boolean) {
  if (typeof document === "undefined") return;
  const change = on ? "addEventListener" : "removeEventListener";
  document[change]("pointerdown", onOutsidePointer as EventListener, true);
  document[change]("scroll", onOutsideScroll, true);
  window[change]("resize", onResize);
}

watch(
  open,
  async (now) => {
    listen(now);
    if (!now) {
      position.value = null;
      return;
    }
    await nextTick();
    place();
    // The panel is hidden until it has a position, and a hidden element
    // cannot take focus: wait for the placed frame before moving focus in.
    await nextTick();
    if (!open.value) return;
    const index = openingIndex(rows.value, openFrom);
    openFrom = "first";
    if (index >= 0) focusRow(index);
    else panel.value?.focus();
  },
  { flush: "post" },
);

onBeforeUnmount(() => listen(false));

function choose(item: PgMenuItem) {
  // A menu already going (its fade-out) does nothing: Enter on a row that is
  // fading out used to carry out whatever that row was.
  if (item.disabled || !open.value) return;
  emit("select", item.key, item);
  close(true);
}

function onTriggerKey(event: KeyboardEvent) {
  if (event.key === "ArrowDown" || event.key === "ArrowUp") {
    event.preventDefault();
    show(event.key === "ArrowUp" ? "last" : "first");
  } else if (event.key === "Escape" && open.value) {
    event.preventDefault();
    close(true);
  }
}

function onMenuKey(event: KeyboardEvent) {
  if (event.key === "Escape") {
    event.preventDefault();
    event.stopPropagation();
    close(true);
    return;
  }
  if (event.key === "Tab") {
    // Not prevented: with focus back on the trigger, the browser's own Tab
    // carries on to the control after it.
    close(true);
    return;
  }
  const move = rovingMove(event.key, "vertical");
  if (move) {
    event.preventDefault();
    focusRow(rovingIndex(rows.value.length, focusedRow(), move, enabled));
    return;
  }
  if (event.key.length === 1 && event.key !== " " && !event.ctrlKey && !event.metaKey && !event.altKey) {
    // Letters typed within half a second of each other build one prefix.
    const now = Date.now();
    typed = now - typedAt > 500 ? event.key : typed + event.key;
    typedAt = now;
    const match = typeaheadIndex(
      rows.value.map((item) => item.label),
      typed.length > 1 ? focusedRow() - 1 : focusedRow(),
      typed,
      enabled,
    );
    if (match >= 0) focusRow(match);
  }
}

const triggerProps = computed(() => ({
  id: triggerId,
  "aria-haspopup": "menu" as const,
  "aria-expanded": open.value,
  "aria-controls": open.value ? menuId : undefined,
  onClick: () => (open.value ? close(false) : show()),
  onKeydown: onTriggerKey,
}));

defineExpose({ show, close });
</script>

<template>
  <span ref="anchor" class="pg-menu-anchor">
    <slot name="trigger" :props="triggerProps" :open="open" />
  </span>
  <Teleport :to="host">
    <Transition name="pg-menu-mask">
      <div v-if="open && asSheet" class="pg-menu-mask" aria-hidden="true" data-testid="pg-menu-mask" />
    </Transition>
    <Transition :name="asSheet ? 'pg-menu-sheet' : 'pg-menu'">
      <div
        v-if="open"
        :id="menuId"
        ref="panel"
        class="pg-menu"
        :class="{ 'is-sheet': asSheet }"
        role="menu"
        tabindex="-1"
        :aria-label="label"
        :aria-labelledby="label ? undefined : triggerId"
        :style="asSheet ? { visibility: position ? undefined : 'hidden' } : {
          left: `${position?.left ?? 0}px`,
          top: `${position?.top ?? 0}px`,
          width: width ? `${width}px` : undefined,
          maxHeight: position?.maxHeight === undefined ? undefined : `${position.maxHeight}px`,
          transformOrigin: position?.origin,
          visibility: position ? undefined : 'hidden',
        }"
        @keydown="onMenuKey"
      >
        <template v-if="asSheet">
          <span class="pg-menu__grip" aria-hidden="true" />
          <div v-if="sheet" class="pg-menu__title" role="presentation">{{ sheet }}</div>
        </template>
        <template v-for="(entry, index) in items" :key="isMenuItem(entry) ? entry.key : `-${index}`">
          <div v-if="'separator' in entry" class="pg-menu__sep" role="separator" />
          <div v-else-if="'heading' in entry" class="pg-menu__heading" role="presentation">{{ entry.heading }}</div>
          <button
            v-else
            type="button"
            class="pg-menu__row"
            :class="{ 'is-danger': entry.danger, 'is-current': entry.checked, 'has-hint': entry.hint, 'has-desc': entry.description }"
            :role="menuItemRole(entry, selection)"
            :aria-checked="entry.checked === undefined ? undefined : entry.checked"
            :aria-disabled="entry.disabled ? 'true' : undefined"
            tabindex="-1"
            data-pg-menu-row
            :data-pg-menu-key="entry.key"
            @click="choose(entry)"
            @pointermove="!entry.disabled && focusRow(rowIndex(entry))"
          >
            <component :is="entry.icon" v-if="entry.icon" class="pg-menu__icon" aria-hidden="true" />
            <span class="pg-menu__text">
              <span class="pg-menu__label">{{ entry.label }}</span>
              <span v-if="entry.description" class="pg-menu__desc">{{ entry.description }}</span>
            </span>
            <span v-if="entry.hint" class="pg-menu__hint">{{ entry.hint }}</span>
            <Check v-if="entry.checked" class="pg-menu__tick" />
            <span v-else-if="hasTicks" class="pg-menu__tick" aria-hidden="true" />
          </button>
        </template>
        <!-- Not one of the rows the arrows go through: Esc and the dimmed page say the same. -->
        <button v-if="asSheet && cancelLabel" type="button" class="pg-menu__cancel" role="menuitem" tabindex="-1" data-testid="pg-menu-cancel" @click="close(true)">{{ cancelLabel }}</button>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.pg-menu-anchor {
  display: inline-flex;
}

.pg-menu {
  position: fixed;
  z-index: var(--pg-z-popup);
  box-sizing: border-box;
  min-width: 176px;
  max-width: min(360px, calc(100vw - 16px));
  max-height: min(420px, calc(100vh - 16px));
  padding: 6px;
  overflow-y: auto;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--el-box-shadow);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  outline: none;
}

.pg-menu__heading {
  padding: 6px 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

.pg-menu__sep {
  height: 1px;
  margin: 6px 8px;
  background: var(--el-border-color-extra-light);
}

.pg-menu__row {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-height: 36px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.pg-menu__row.has-hint {
  min-height: 40px;
}

/* Eight above and below what it says: with one line under the label that is
   the 56 of the board, and a sentence that wraps to two or three lines keeps
   the same air instead of touching the rows beside it (the 添加 menu at 300
   wide: "…它一轮一轮做到为止" ran into the next row's label). */
.pg-menu__row.has-desc {
  min-height: 56px;
  padding-block: 8px;
}

/* The pointer and the arrows move the same thing — focus — so there is one
   highlighted row, never a hovered one and a focused one. Its ground is
   mixed from the menu's own surface: on a dark skin the menu is a step
   lighter than the page, and the page's pale fill sat darker than the menu,
   so the row under the pointer barely showed (ux walkthrough #10). */
.pg-menu__row:focus,
.pg-menu__row.is-current {
  background: var(--pg-float-fill);
}

.pg-menu__row:focus {
  outline: none;
}

/* From the keyboard the row also takes the app's ring, pulled inside because
   the menu clips. */
.pg-menu__row:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: -2px;
}

.pg-menu__row.is-danger {
  color: var(--pg-danger-text);
}

.pg-menu__row[aria-disabled="true"] {
  color: var(--el-text-color-disabled);
  cursor: default;
}

.pg-menu__icon {
  flex: none;
  width: 16px;
  height: 16px;
  color: var(--el-text-color-regular);
}

.pg-menu__row.is-danger .pg-menu__icon,
.pg-menu__row[aria-disabled="true"] .pg-menu__icon {
  color: inherit;
}

.pg-menu__text {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.pg-menu__label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pg-menu__row.has-hint .pg-menu__label,
.pg-menu__row.has-desc .pg-menu__label {
  font-weight: 500;
}

.pg-menu__desc,
.pg-menu__hint {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.pg-menu__hint {
  flex: none;
}

.pg-menu__tick {
  flex: none;
  width: 16px;
  height: 16px;
  fill: none;
  stroke: var(--el-text-color-primary);
  stroke-width: 1.5px;
  stroke-linecap: round;
  stroke-linejoin: round;
}

/* Phone-wide, a sheet from the bottom (ui-details 66): rows 52 high at 16,
   groups apart as in 22, and a 取消 of 48 under them. As wide as the window,
   560 at most when it is held sideways. */
.pg-menu-mask {
  position: fixed;
  inset: 0;
  z-index: var(--pg-z-popup);
  background: var(--el-mask-color);
}

.pg-menu.is-sheet {
  left: 0;
  right: 0;
  top: auto;
  bottom: 0;
  width: auto;
  max-width: 560px;
  max-height: calc(100dvh - 48px);
  margin: 0 auto;
  padding: 8px 12px calc(16px + env(safe-area-inset-bottom, 0px));
  border: 0;
  border-radius: var(--pg-radius-bubble) var(--pg-radius-bubble) 0 0;
  box-shadow: var(--pg-shadow-sheet), var(--el-box-shadow);
  font-size: var(--pg-font-body);
  line-height: 1.5rem;
}

.pg-menu__grip {
  display: block;
  width: 36px;
  height: 4px;
  margin: 0 auto;
  border-radius: 2px;
  background: var(--el-border-color);
}

.pg-menu__title {
  margin: 10px 8px 4px;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.is-sheet .pg-menu__row {
  gap: 12px;
  min-height: 52px;
}

/* Opened by a finger, the first row takes focus without looking pressed. */
.is-sheet .pg-menu__row:focus:not(:focus-visible):not(.is-current) {
  background: transparent;
}

.is-sheet .pg-menu__row.has-desc {
  min-height: 64px;
}

.is-sheet .pg-menu__icon {
  width: 20px;
  height: 20px;
}

.is-sheet .pg-menu__sep {
  margin: 4px 8px;
}

.is-sheet .pg-menu__desc,
.is-sheet .pg-menu__hint {
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.pg-menu__cancel {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 48px;
  margin-top: 8px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: 0.9375rem;
  line-height: var(--pg-line-ui);
  cursor: pointer;
}

.pg-menu__cancel:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: -2px;
}

.pg-menu-mask-enter-active,
.pg-menu-mask-leave-active {
  transition: opacity var(--pg-dur-mid) var(--pg-ease);
}

.pg-menu-mask-enter-from,
.pg-menu-mask-leave-to {
  opacity: 0;
}

.pg-menu-sheet-enter-active {
  transition: transform var(--pg-dur-mid) var(--pg-ease);
}

.pg-menu-sheet-leave-active {
  transition:
    transform var(--pg-dur-fast) var(--pg-ease),
    opacity var(--pg-dur-fast) var(--pg-ease);
}

.pg-menu-sheet-enter-from,
.pg-menu-sheet-leave-to {
  transform: translateY(100%);
}

.pg-menu-sheet-leave-to {
  opacity: 0;
}

@media (prefers-reduced-motion: reduce) {
  .pg-menu-sheet-enter-active,
  .pg-menu-sheet-leave-active {
    transition: opacity var(--pg-dur-fast) var(--pg-ease);
  }

  .pg-menu-sheet-enter-from,
  .pg-menu-sheet-leave-to {
    transform: none;
    opacity: 0;
  }
}

/* It grows from the corner that touches its trigger, 96% to 100% with a fade,
   and leaves by fading only (ui-details 33). */
.pg-menu-enter-active {
  transition:
    opacity var(--pg-dur-fast) var(--pg-ease),
    transform var(--pg-dur-fast) var(--pg-ease);
}

.pg-menu-leave-active {
  transition: opacity var(--pg-dur-fast) var(--pg-ease);
}

.pg-menu-enter-from {
  opacity: 0;
  transform: scale(0.96);
}

.pg-menu-leave-to {
  opacity: 0;
}
</style>
