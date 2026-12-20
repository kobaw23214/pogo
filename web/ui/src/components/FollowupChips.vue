<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { StarterCard } from "@/api/types";
import { createTipScheduler, placeTip } from "@/components/base/tip";
import { Sparkles } from "@/components/icons/lineIcons";

// Next-step chips at the tail of the conversation. Chips rather than cards on
// purpose: the empty state has the whole screen to introduce the agent, whereas
// this sits under an answer the user is still reading and must not compete with
// it. No icons, no descriptions — the chip shows the short title and leaves the
// full question to the hover preview, because a row that wraps to two lines is
// only readable when each entry stays short.
//
// The hover preview is a small card, not the stock dark tooltip: it previews
// the exact text a click sends, so it borrows the conversation's own surface —
// light, bordered, softly elevated — with an eyebrow label saying what the
// text is and what clicking does.
//
// ONE CARD FOR THE ROW, PLACED BY LEFT AND TOP. It was an el-tooltip per chip.
// Element places a tooltip with an inline transform, and the card's entrance
// (el-zoom-in-top: 96% to 100%) animates transform as well, so each time the
// card was made the browser animated it from where it was created, the
// page's bottom-left corner, to its place: 500px across the page in 150ms. In
// that first frame its arrow stuck out under the window, the page could
// scroll for a frame, and with scroll bars always shown the whole page
// narrowed and widened again. Here the card is placed with left and top before
// it is first drawn, and transform is the entrance's alone (ui-details 33).
//
// It keeps the site's tip timing (components/base/tip.ts): half a second's
// rest before it shows, at once on keyboard focus, at once on a neighbour
// within 300ms of the last one closing, so moving along the row moves the one
// card instead of closing one and opening another; gone on press, Escape and
// scroll. Touch has no hover, so a tap only sends.
const props = defineProps<{ chips: StarterCard[] }>();
const emit = defineEmits<{ pick: [StarterCard] }>();
const { t } = useI18n();

/** Space between the chip and the card, as Element's tooltip left it. */
const GAP = 12;
/** The arrow's size and how close it may come to the card's edge. */
const ARROW = 10;
const ARROW_INSET = 5;

/** A chip whose title is its whole question has nothing to preview. */
const previews = (chip: StarterCard | undefined) => !!chip?.prompt && chip.prompt !== chip.title;

const tipId = `${useId()}-followup-tip`;
const row = ref<HTMLElement | null>(null);
const card = ref<HTMLElement | null>(null);
/** The chip whose question the card shows; null while it is closed. */
const shown = ref<number | null>(null);
/** The question on the card. It stays while the card fades out. */
const prompt = ref("");
/** Opened by keyboard focus rather than by the pointer (see describedBy). */
const fromKeyboard = ref(false);
const spot = ref<{ left: number; top: number; x: number; y: number; placement: "top" | "bottom"; arrow: number }>({ left: 0, top: 0, x: 0, y: 0, placement: "top", arrow: 0 });

/**
 * Where the card was put when it last opened from nothing. While it can still
 * be seen, a move to a neighbour is a translate from there rather than a new
 * left and top: the card keeps its box, so the browser does not count the
 * move as the page's layout shifting, and translate is never animated (only
 * opacity and the entrance's transform are), so the card is over the
 * neighbour in the next frame.
 */
let anchor: { left: number; top: number } | null = null;
let forget: ReturnType<typeof setTimeout> | undefined;

const scheduler = createTipScheduler<number>({
  show: (index) => {
    prompt.value = props.chips[index]?.prompt ?? "";
    shown.value = index;
  },
  hide: () => {
    shown.value = null;
  },
});

/**
 * What a screen reader hears is what it heard before: a hovered chip is
 * described by the card, as Element's tooltip described it; a chip reached
 * from the keyboard is read by its name alone, which is already the whole
 * question. The card showing on focus is for the eyes.
 */
const describedBy = (index: number) => (shown.value === index && !fromKeyboard.value ? tipId : undefined);

function chipAt(index: number): HTMLElement | null {
  return row.value?.querySelectorAll<HTMLElement>("button.chip")[index] ?? null;
}

/**
 * Where the card goes, measured before it is drawn: centred over its chip
 * (under it when there is no room above), kept 8px inside the window, the
 * arrow pointing at the chip's middle.
 */
function place() {
  const index = shown.value;
  const node = card.value;
  const chip = index === null ? null : chipAt(index);
  if (!node || !chip) return;
  const rect = chip.getBoundingClientRect();
  const width = node.offsetWidth;
  const at = placeTip(
    { left: rect.left, top: rect.top, width: rect.width, height: rect.height },
    { width, height: node.offsetHeight },
    { width: document.documentElement.clientWidth, height: document.documentElement.clientHeight },
    "top",
    GAP,
  );
  const arrow = Math.round(Math.max(ARROW_INSET, Math.min(rect.left + rect.width / 2 - at.left - ARROW / 2, width - ARROW - ARROW_INSET)));
  if (!anchor) anchor = { left: at.left, top: at.top };
  spot.value = { left: anchor.left, top: anchor.top, x: at.left - anchor.left, y: at.top - anchor.top, placement: at.placement === "bottom" ? "bottom" : "top", arrow };
}

// Once it has faded out, the next opening places it afresh.
watch(shown, (now) => {
  clearTimeout(forget);
  if (now === null) forget = setTimeout(() => { anchor = null; }, 400);
});

// After the card has its new question and before the frame is drawn.
watch([shown, prompt], () => {
  if (shown.value !== null) place();
}, { flush: "post" });

function onEnter(event: PointerEvent, index: number) {
  if (event.pointerType === "touch" || !previews(props.chips[index])) return;
  fromKeyboard.value = false;
  scheduler.hover(index);
}

function keyboardFocused(element: Element): boolean {
  try {
    return element.matches(":focus-visible");
  } catch {
    return true;
  }
}

function onFocus(event: FocusEvent, index: number) {
  if (!previews(props.chips[index]) || !(event.target instanceof Element) || !keyboardFocused(event.target)) return;
  fromKeyboard.value = true;
  scheduler.focus(index);
}

const dismiss = () => scheduler.dismiss();
const onKey = (event: KeyboardEvent) => {
  if (event.key === "Escape") dismiss();
};

// While the card is up: a press anywhere, Escape, a scroll or a resize puts it
// away, as they put away every tip.
function listen(on: boolean) {
  if (typeof document === "undefined") return;
  const change = on ? "addEventListener" : "removeEventListener";
  document[change]("pointerdown", dismiss, true);
  document[change]("keydown", onKey as EventListener);
  document[change]("scroll", dismiss, true);
  window[change]("resize", dismiss);
}
watch(() => shown.value !== null, listen);

// New chips are a new row: whatever the card said belongs to the old one.
// Compared by what they say: the page hands over a fresh array whenever the
// conversation's timeline is rebuilt, chips unchanged.
watch(() => props.chips.map((chip) => `${chip.title}\u0000${chip.prompt ?? ""}`).join("\u0001"), dismiss);

onBeforeUnmount(() => {
  dismiss();
  listen(false);
  clearTimeout(forget);
});

const open = computed(() => shown.value !== null);
</script>

<template>
  <div ref="row" class="followups">
    <button
      v-for="(c, i) in chips"
      :key="`${c.title}-${i}`"
      class="chip"
      type="button"
      :aria-label="c.prompt ?? c.title"
      :aria-describedby="describedBy(i)"
      @pointerenter="onEnter($event, i)"
      @pointerleave="scheduler.leave()"
      @focus="onFocus($event, i)"
      @blur="scheduler.blur()"
      @click="emit('pick', c)"
    >
      {{ c.title }}
    </button>
    <!-- Out of the conversation's scroller, whose overflow would clip it.
         Element's popper classes give it the light tooltip's surface and
         arrow, the same as before. -->
    <Teleport to="body">
      <div
        :id="tipId"
        ref="card"
        class="el-popper is-light followup-tip"
        :class="{ 'is-open': open }"
        role="tooltip"
        :data-popper-placement="spot.placement"
        :style="{ left: `${spot.left}px`, top: `${spot.top}px`, translate: `${spot.x}px ${spot.y}px` }"
      >
        <div class="tip-eyebrow">
          <Sparkles />
          <span>{{ t("followupChips.tipLabel") }}</span>
        </div>
        <p class="tip-prompt">{{ prompt }}</p>
        <span class="el-popper__arrow" :style="{ left: `${spot.arrow}px` }" />
      </div>
    </Teleport>
  </div>
</template>

<style scoped lang="scss">
.followups {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding: 2px 0 10px;
  // Two rows are the ceiling: more than that and the row stops being a hint and
  // starts being a menu competing with the answer above it.
  max-height: 64px;
  overflow: hidden;
}

.chip {
  padding: 4px 10px;
  font-size: 0.75rem;
  color: var(--el-text-color-regular);
  background: var(--el-fill-color-lighter);
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-full);
  cursor: pointer;
  transition: border-color var(--pg-dur-fast) var(--pg-ease), color var(--pg-dur-fast) var(--pg-ease);

  // A long title may not elbow its row-mates onto a third line; the hover
  // preview carries everything the ellipsis drops.
  max-width: 320px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;

  &:hover {
    color: var(--pg-accent-text);
    border-color: var(--el-color-primary);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }
}
</style>

<!-- Unscoped because the card is teleported to <body>, out of the scoped
     style's reach. -->
<style lang="scss">
// The preview card: the conversation surface's own grammar (light, hairline
// border, soft elevation) rather than the stock dark bubble — it previews a
// message, so it is dressed like one.
.el-popper.is-light.followup-tip {
  // Fixed, so it is never part of the page's scrollable area, and as wide as
  // its question up to its limit wherever it stands, so it can be measured
  // before it is moved.
  position: fixed;
  z-index: var(--pg-z-tip);
  width: max-content;
  max-width: min(400px, calc(100vw - 16px));
  padding: 9px 12px 10px;
  border-color: var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  box-shadow: var(--el-box-shadow-light);
  pointer-events: none;

  // Closed: faded out first, then hidden; it goes back to 96% only once it
  // cannot be seen, so it leaves by fading alone (ui-details 33).
  opacity: 0;
  visibility: hidden;
  transform: scale(0.96);
  transition:
    opacity var(--pg-dur-fast) var(--pg-ease),
    transform 0s linear var(--pg-dur-fast),
    visibility 0s linear var(--pg-dur-fast);

  // Open: it grows from the side that touches its chip, 96% to 100%, as it
  // fades in. Moving to a neighbour while open only moves it: translate (see
  // the script) is in no transition, here or anywhere.
  &.is-open {
    opacity: 1;
    visibility: visible;
    transform: none;
    transition:
      opacity var(--pg-dur-fast) var(--pg-ease),
      transform var(--pg-dur-fast) var(--pg-ease),
      visibility 0s;
  }

  .tip-eyebrow {
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: var(--pg-font-note);
    letter-spacing: 0.04em;
    color: var(--el-text-color-secondary);

    svg {
      width: 11px;
      height: 11px;
      color: var(--pg-accent-text);
    }
  }

  .tip-prompt {
    margin: 5px 0 0;
    font-size: var(--pg-font-aux);
    line-height: 1.6;
    color: var(--el-text-color-regular);
    white-space: normal;
    word-break: break-word;
    // Long questions clamp with an ellipsis instead of a scroll region — a
    // tooltip you must scroll has stopped being a preview.
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 6;
    overflow: hidden;
  }
}

// Reduced motion keeps the fade and nothing that moves: the card is at full
// size whether it is coming or going (styles/_motion.scss drops transform
// from every transition, which would otherwise shrink it at once on leaving).
@media (prefers-reduced-motion: reduce) {
  .el-popper.is-light.followup-tip {
    transform: none;
  }
}
</style>
