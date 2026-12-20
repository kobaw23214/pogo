<script setup lang="ts">
import { computed, nextTick, ref } from "vue";
import { useI18n } from "vue-i18n";
import { Check } from "@/components/icons/lineIcons";
import { rovingIndex, rovingMove } from "@/components/base/roving";
import { vTip } from "@/components/base/tip";
import { AGENT_COLOURS, agentColourVar } from "@/theme/agentColors";

/**
 * The colour of an Agent: ten swatches, one row, two rows of five on a phone
 * (theme/agentColors.ts says why this order). A radio group: Tab comes to the
 * chosen swatch, the arrows move to the next one and choose it, Home and End
 * go to the ends. Each swatch is named, on hover and to a screen reader, so a
 * colour is never told only by its colour; the chosen one carries a tick.
 */
const props = defineProps<{ modelValue: string; labelledby: string; disabled?: boolean }>();
const emit = defineEmits<{ "update:modelValue": [value: string] }>();
const { t } = useI18n();

const root = ref<HTMLElement | null>(null);
const chosen = computed(() => AGENT_COLOURS.findIndex((colour) => colour.id === props.modelValue.toLowerCase()));
// The one swatch Tab stops on: the chosen one, or the first while none is.
const resting = computed(() => Math.max(0, chosen.value));
const name = (index: number) => t(`agentEditor.appearance.colors.${AGENT_COLOURS[index]!.name}`);

function choose(index: number, focus = false) {
  emit("update:modelValue", AGENT_COLOURS[index]!.id);
  if (focus) void nextTick(() => root.value?.querySelectorAll<HTMLButtonElement>("button")[index]?.focus());
}
// A radio group answers both pairs of arrows: the swatches are a row on a wide
// screen and a grid on a phone, and either way the next one is the next colour.
function onKey(event: KeyboardEvent, index: number) {
  const move = rovingMove(event.key, "horizontal") ?? rovingMove(event.key, "vertical");
  if (!move) return;
  event.preventDefault();
  choose(rovingIndex(AGENT_COLOURS.length, index, move), true);
}
</script>

<template>
  <span ref="root" class="agent-colors" role="radiogroup" :aria-labelledby="labelledby">
    <button
      v-for="(colour, index) in AGENT_COLOURS"
      :key="colour.id"
      type="button"
      role="radio"
      class="agent-color"
      :class="{ on: index === chosen }"
      :style="{ background: agentColourVar(colour) }"
      :aria-checked="index === chosen"
      v-tip="name(index)"
      :aria-label="name(index)"
      :tabindex="index === resting ? 0 : -1"
      :disabled="disabled"
      :data-color="colour.id"
      @click="choose(index)"
      @keydown="onKey($event, index)"
    >
      <el-icon v-if="index === chosen" aria-hidden="true"><Check /></el-icon>
    </button>
  </span>
</template>

<style scoped>
.agent-colors { display: grid; grid-template-columns: repeat(10, 24px); gap: 8px; }
.agent-color {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-full);
  color: var(--pg-on-solid);
  cursor: pointer;
}
.agent-color:disabled { cursor: default; }
.agent-color.on { box-shadow: 0 0 0 2px var(--el-bg-color), 0 0 0 4px var(--el-text-color-primary); }
/* The app's ring, outside the chosen swatch's own: at the usual 2px it would
   lie on that ring and replace it, and focus always rests on the chosen one. */
.agent-color:focus-visible { outline-offset: 4px; }
/* A phone: two rows of five, with room between the rows for a chosen swatch's ring. */
@media (max-width: 560px) {
  .agent-colors { grid-template-columns: repeat(5, 24px); row-gap: 12px; }
}
</style>
