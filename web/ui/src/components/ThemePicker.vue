<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { THEME_FAMILIES, appearance, chooseAppearance, chooseFamily, currentFamily, currentTheme, previewTheme, type Appearance, type Theme, type ThemeFamily } from "@/theme";
import { usePopoverFocus } from "@/a11y/popoverFocus";
import PgSegmented from "@/components/base/PgSegmented.vue";
import { rovingIndex, rovingMove } from "@/components/base/roving";
import { Check } from "@/components/icons/lineIcons";

/**
 * The skin switcher, beside the language control.
 *
 * Next to the locale rather than in the topbar deliberately: both are preferences
 * about the window rather than facts about the session or this run, and a person
 * looking for one of them looks in the same place for the other.
 *
 * Two small decisions instead of one out of eight proper nouns:
 *
 *   1. Appearance: follow the system, or hold to light or to dark. A browser
 *      that never chose follows; before this there was no way back to that
 *      once a skin had been picked.
 *   2. Palette: one of the four families. Each is a skin for the day and its
 *      counterpart for the night (theme/themes.ts), so following the system
 *      wears the pair, each at its hour.
 *
 * A family is a small picture of the page in it — rail, canvas, a request, two
 * lines of an answer, the accent, the solid button — because "Lantern" means
 * nothing until it has been seen. Following the system, the picture is both
 * sides. Under it, the name (a proper noun, never translated) and, in the
 * reader's language, the two colours the skin in use is made of (深蓝 · 金).
 *
 * Resting a pointer or the keyboard's focus on a family shows the whole page
 * in it; leaving puts the chosen one back. Only a click or Enter chooses.
 */
const props = defineProps<{
  /** placement of the popover, so the collapsed rail can open it sideways. */
  placement?: "top-start" | "right-start" | "bottom-start";
  teleported?: boolean;
  /** icon says drop the label and render as a square rail button. */
  icon?: boolean;
}>();

const { t } = useI18n();

const open = ref(false);
// It is a menu, so it is drawn as the other menus are (ui-details 22, 33): no
// arrow, 6 from its button, growing from the corner it was opened from on the
// fast step. It used to be the one menu with an arrow that only faded in.
// Opened from the keyboard, focus goes in and comes back (a11y/popoverFocus.ts).
usePopoverFocus(open, ".theme-pop");

const modes = computed(() => (["system", "light", "dark"] as const).map((value) => ({ value, label: t(`theme.${value}`) })));
const mode = computed<Appearance>({ get: () => appearance.value, set: (next) => chooseAppearance(next) });

/** The side of a family in use now: by the system's hour when following. */
const side = (family: ThemeFamily): Theme => (currentTheme.value.mode === "dark" ? family.dark : family.light);
/** What a family's picture shows: both sides while following, else the side held to. */
const sides = (family: ThemeFamily): Theme[] => (appearance.value === "system" ? [family.light, family.dark] : [side(family)]);
const names = (family: ThemeFamily) => sides(family).map((skin) => skin.name).join(" · ");
const spoken = (family: ThemeFamily) => (appearance.value === "system" ? t("theme.dayNight", { day: family.light.name, night: family.dark.name }) : `${side(family).name}: ${t(`theme.pair.${side(family).id}`)}`);
const pane = (skin: Theme) => ({
  "--p-page": skin.page, "--p-canvas": skin.canvas, "--p-ink": skin.tokens["--el-text-color-primary"], "--p-fill": skin.tokens["--el-fill-color"],
  "--p-line": skin.tokens["--el-border-color"], "--p-accent": skin.accent, "--p-solid": skin.tokens["--pg-solid"],
});

function pick(family: ThemeFamily) {
  open.value = false;
  if (family.id !== currentFamily.value.id) chooseFamily(family.id);
}

// A glance: the page in the family a pointer or the focus rests on.
const glanced = ref<string | null>(null);
function glance(family: ThemeFamily | null) {
  const id = family && family.id !== currentFamily.value.id ? side(family).id : null;
  if (id === glanced.value) return;
  glanced.value = id;
  previewTheme(id);
}
// Closing without choosing puts the chosen skin back; so does choosing, which paints its own.
watch(open, (shown) => { if (!shown && glanced.value) { glanced.value = null; previewTheme(null); } });

// The families are one stop for the keyboard: the arrows move among them, as in any radio group.
const grid = ref<HTMLElement | null>(null);
function onKey(event: KeyboardEvent) {
  const move = rovingMove(event.key, "horizontal") ?? rovingMove(event.key, "vertical");
  if (!move) return;
  event.preventDefault();
  const buttons = Array.from(grid.value?.querySelectorAll<HTMLElement>("[role='radio']") ?? []);
  const current = buttons.indexOf(document.activeElement as HTMLElement);
  const at = current >= 0 ? current : THEME_FAMILIES.findIndex((family) => family.id === currentFamily.value.id);
  buttons[rovingIndex(buttons.length, at, move, () => true)]?.focus();
}
</script>

<template>
  <el-popover
    v-model:visible="open"
    :placement="props.placement ?? 'top-start'"
    trigger="click"
    :width="328"
    :offset="6"
    :teleported="props.teleported"
    :show-arrow="false"
    transition="el-zoom-in-top"
    :gpu-acceleration="false"
    popper-class="theme-pop"
  >
    <template #reference>
      <button type="button" class="theme-btn" :class="{ iconic: props.icon }" :aria-label="t('theme.label') + ': ' + currentTheme.name" v-tip="t('theme.label')">
        <!-- A live swatch as the trigger: the button shows the skin it would let
             you change, which is more use than a paint-roller glyph. -->
        <span class="swatch" aria-hidden="true">
          <i :style="{ background: currentTheme.page }" />
          <i :style="{ background: currentTheme.canvas }" />
          <i :style="{ background: currentTheme.accent }" />
        </span>
        <span v-if="!props.icon" class="btn-name">{{ currentTheme.name }}</span>
      </button>
    </template>

    <div class="sheet" data-testid="theme-sheet">
      <div class="group">{{ t("theme.appearance") }}</div>
      <PgSegmented v-model="mode" class="modes" size="sm" :options="modes" :label="t('theme.appearance')" data-testid="theme-appearance" />

      <div class="group">{{ t("theme.palette") }}</div>
      <div ref="grid" class="families" role="radiogroup" :aria-label="t('theme.palette')" @keydown="onKey">
        <button
          v-for="family in THEME_FAMILIES"
          :key="family.id"
          type="button"
          role="radio"
          class="family"
          :class="{ on: family.id === currentFamily.id }"
          :aria-checked="family.id === currentFamily.id"
          :aria-label="spoken(family)"
          :tabindex="family.id === currentFamily.id ? 0 : -1"
          :data-family="family.id"
          @click="pick(family)"
          @pointerenter="glance(family)"
          @pointerleave="glance(null)"
          @focus="glance(family)"
          @blur="glance(null)"
        >
          <span class="preview" aria-hidden="true">
            <span v-for="skin in sides(family)" :key="skin.id" class="pane" :style="pane(skin)">
              <i class="pane-rail" />
              <span class="pane-body">
                <i class="pane-ask" />
                <i class="pane-line" />
                <i class="pane-line short" />
                <span class="pane-foot"><i class="pane-live" /><i class="pane-go" /></span>
              </span>
            </span>
          </span>
          <span class="text">
            <span class="name">{{ names(family) }}</span>
            <span class="pair">{{ t(`theme.pair.${side(family).id}`) }}</span>
          </span>
          <Check v-if="family.id === currentFamily.id" class="tick" />
        </button>
      </div>
    </div>
  </el-popover>
</template>

<style scoped lang="scss">
.theme-btn {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  font-size: 0.75rem;
  cursor: pointer;
  transition: background var(--pg-transition);

  &:hover {
    background: var(--el-fill-color-light);
  }

  &.iconic {
    justify-content: center;
    width: 36px;
    height: 36px;
    padding: 0;
    border-radius: 50%;
  }
}

.btn-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Three chips in the order the interface stacks them: chrome, content, accent.
   The ring keeps a white canvas chip visible on a light skin, where it would
   otherwise disappear into the row. */
.swatch {
  flex: 0 0 auto;
  display: inline-flex;
  border-radius: var(--pg-radius-full);
  overflow: hidden;
  box-shadow: inset 0 0 0 1px var(--el-border-color);

  i {
    display: block;
    width: 6px;
    height: 14px;
  }

  &.big i {
    width: 8px;
    height: 20px;
  }
}

:global(.el-popper.theme-pop) {
  padding: 12px !important;
  border-radius: var(--pg-radius-card) !important;
}

.sheet {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.group {
  font-size: var(--pg-font-note);
  font-weight: 600;
  color: var(--el-text-color-secondary);

  &:not(:first-child) {
    margin-top: 4px;
  }
}

.modes {
  align-self: flex-start;
}

/* Four families, two to a row. */
.families {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
}

.family {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  padding: 6px 6px 8px;
  border: 1px solid transparent;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
  transition: background var(--pg-transition), border-color var(--pg-transition);

  &:hover {
    background: var(--el-fill-color-light);
  }

  &.on {
    border-color: var(--el-border-color);
    background: var(--el-fill-color-light);
  }
}

/* The page in this family, small: a rail, the canvas, a request, two lines of
   an answer, the accent (something in progress) and the solid button. While
   following the system it is both sides, day then night. Its colours are the
   skin's own, set on each pane; nothing here follows the skin in use. */
.preview {
  display: flex;
  height: 56px;
  border-radius: var(--pg-radius-tag);
  overflow: hidden;
  box-shadow: inset 0 0 0 1px var(--el-border-color);
}

.pane {
  flex: 1 1 0;
  min-width: 0;
  display: flex;
  background: var(--p-canvas);

  & + & {
    border-left: 1px solid var(--p-line);
  }
}

.pane-rail {
  flex: 0 0 24%;
  background: var(--p-page);
  border-right: 1px solid var(--p-line);
}

.pane-body {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 6px 5px;
}

.pane-ask {
  align-self: flex-end;
  width: 46%;
  height: 8px;
  border-radius: 4px;
  background: var(--p-fill);
}

.pane-line {
  width: 86%;
  height: 3px;
  border-radius: 2px;
  background: var(--p-ink);
  opacity: 0.62;

  &.short {
    width: 58%;
    opacity: 0.34;
  }
}

.pane-foot {
  margin-top: auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.pane-live {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--p-accent);
}

.pane-go {
  width: 14px;
  height: 8px;
  border-radius: 4px;
  background: var(--p-solid);
}

.text {
  min-width: 0;
  display: flex;
  flex-direction: column;
  padding: 0 2px;
}

.name {
  font-size: var(--pg-font-aux);
  font-weight: 550;
  color: var(--el-text-color-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* What the skin in use is made of — its surface, then its accent. The name
   above it is a proper noun and is not translated; this line is. */
.pair {
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  color: var(--el-text-color-secondary);
  /* Two colours in the reader's language: in some ("Blanco cálido · arcilla",
     "ライラック · エメラルド") that is longer than the card is wide, and it
     takes a second line rather than losing its end. */
  overflow-wrap: anywhere;
}

/* The tick of the family in use sits at this line's end. */
.family.on .pair {
  padding-right: 20px;
}

/* The tick every menu draws for the one in use (base/PgMenu.vue), not the
   character "✓", which each font draws its own way. */
.tick {
  position: absolute;
  right: 6px;
  bottom: 9px;
  width: 16px;
  height: 16px;
  fill: none;
  stroke: var(--el-text-color-primary);
  stroke-width: 1.5px;
  stroke-linecap: round;
  stroke-linejoin: round;
}
</style>
