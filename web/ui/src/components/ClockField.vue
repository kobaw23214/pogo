<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from "vue";
import { CLOCK_CHOICES, nearestChoice, parseClock } from "@/agent/clockTime";
import { ChevronDown } from "@/components/icons/lineIcons";

/**
 * A time of day, 24-hour (ui-details 40): a box to type in, and a list of the
 * half hours under it. It replaces the browser's own time input, which writes
 * "09:00 AM" in an English browser whatever language the page is in.
 *
 * A combobox to a keyboard and a screen reader: typing edits the value, the
 * down arrow opens the list, the arrows move through it, Enter takes one, Esc
 * closes it. What is typed is read when the box is left or Enter is pressed;
 * something that is not a time puts the value back and says so.
 */
const props = withDefaults(defineProps<{
  modelValue: string;
  id?: string;
  /** What the box is called, when no label points at it. */
  label?: string;
  disabled?: boolean;
  /** Said under the box when what was typed is not a time. */
  invalidText?: string;
  describedby?: string;
}>(), { id: undefined, label: "", disabled: false, invalidText: "", describedby: undefined });
const emit = defineEmits<{ "update:modelValue": [string] }>();

const uid = `clock-${useId()}`;
const inputId = computed(() => props.id ?? `${uid}-input`);
const listId = `${uid}-list`;
const text = ref(props.modelValue);
const open = ref(false);
const active = ref(nearestChoice(props.modelValue));
const invalid = ref(false);
const list = ref<HTMLElement | null>(null);

watch(() => props.modelValue, (value) => { if (parseClock(text.value) !== value) text.value = value; });

function commit(): boolean {
  const parsed = parseClock(text.value);
  if (!parsed) { invalid.value = true; text.value = props.modelValue; return false; }
  invalid.value = false;
  text.value = parsed;
  if (parsed !== props.modelValue) emit("update:modelValue", parsed);
  return true;
}

async function show() {
  if (props.disabled) return;
  active.value = nearestChoice(text.value);
  open.value = true;
  await nextTick();
  list.value?.querySelector<HTMLElement>(`[data-index="${active.value}"]`)?.scrollIntoView({ block: "center" });
}

function pick(index: number) {
  const value = CLOCK_CHOICES[index];
  if (!value) return;
  text.value = value;
  invalid.value = false;
  open.value = false;
  if (value !== props.modelValue) emit("update:modelValue", value);
}

function move(by: number) {
  active.value = (active.value + by + CLOCK_CHOICES.length) % CLOCK_CHOICES.length;
  void nextTick(() => list.value?.querySelector<HTMLElement>(`[data-index="${active.value}"]`)?.scrollIntoView({ block: "nearest" }));
}

function onKey(event: KeyboardEvent) {
  if (event.key === "ArrowDown" || event.key === "ArrowUp") {
    event.preventDefault();
    if (!open.value) { void show(); return; }
    move(event.key === "ArrowDown" ? 1 : -1);
  } else if (event.key === "Enter") {
    if (open.value) { event.preventDefault(); pick(active.value); }
    else if (!commit()) event.preventDefault();
  } else if (event.key === "Escape" && open.value) {
    event.preventDefault();
    event.stopPropagation();
    open.value = false;
  } else if (event.key === "Home" && open.value) { event.preventDefault(); active.value = 0; move(0); }
  else if (event.key === "End" && open.value) { event.preventDefault(); active.value = CLOCK_CHOICES.length - 1; move(0); }
}

function onBlur(event: FocusEvent) {
  // A click on the list moves focus out of the box first; the list handles it.
  if (event.relatedTarget instanceof Node && list.value?.contains(event.relatedTarget)) return;
  open.value = false;
  commit();
}

const describedby = computed(() => [props.describedby, invalid.value ? `${uid}-invalid` : ""].filter(Boolean).join(" ") || undefined);
</script>

<template>
  <div class="clock" :class="{ 'is-open': open, 'is-invalid': invalid, 'is-disabled': disabled }">
    <div class="clock-box">
      <input
        :id="inputId"
        v-model="text"
        class="clock-input"
        type="text"
        inputmode="numeric"
        role="combobox"
        autocomplete="off"
        :aria-label="label || undefined"
        :aria-expanded="open"
        :aria-controls="listId"
        :aria-activedescendant="open ? `${uid}-opt-${active}` : undefined"
        :aria-invalid="invalid ? 'true' : undefined"
        :aria-describedby="describedby"
        :disabled="disabled"
        @keydown="onKey"
        @blur="onBlur"
        @input="invalid = false"
      />
      <button type="button" class="clock-toggle" tabindex="-1" aria-hidden="true" :disabled="disabled" @mousedown.prevent @click="open ? (open = false) : show()">
        <ChevronDown width="14" height="14" />
      </button>
    </div>
    <ul v-show="open" :id="listId" ref="list" class="clock-list" role="listbox" :aria-label="label || undefined" tabindex="-1">
      <li
        v-for="(choice, index) in CLOCK_CHOICES"
        :id="`${uid}-opt-${index}`"
        :key="choice"
        role="option"
        class="clock-option"
        :class="{ 'is-active': index === active, 'is-chosen': choice === modelValue }"
        :aria-selected="choice === modelValue"
        :data-index="index"
        @mousedown.prevent
        @mousemove="active = index"
        @click="pick(index)"
      >{{ choice }}</li>
    </ul>
    <span v-if="invalid && invalidText" :id="`${uid}-invalid`" class="clock-invalid" role="alert">{{ invalidText }}</span>
  </div>
</template>

<style scoped>
.clock {
  position: relative;
  display: inline-flex;
  flex-direction: column;
  width: 112px;
}
.clock-box {
  display: flex;
  align-items: center;
  height: 36px;
  padding: 0 4px 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  transition: border-color var(--pg-dur-fast) var(--pg-ease), box-shadow var(--pg-dur-fast) var(--pg-ease);
}
.clock-box:focus-within {
  border-color: var(--el-border-color-hover);
  box-shadow: var(--pg-ring);
}
.clock.is-invalid .clock-box {
  border-color: var(--el-color-danger);
}
.clock.is-disabled .clock-box {
  border-color: var(--el-border-color-lighter);
  background: var(--el-fill-color-light);
}
.clock-input {
  flex: 1 1 auto;
  min-width: 0;
  padding: 0;
  border: 0;
  outline: none;
  background: none;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  font-variant-numeric: tabular-nums;
}
.clock-toggle {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: none;
  color: var(--el-text-color-secondary);
  cursor: pointer;
}
.clock-toggle:hover {
  background: var(--el-fill-color-light);
}
.clock-list {
  position: absolute;
  top: 40px;
  left: 0;
  z-index: 20;
  width: 100%;
  max-height: 232px;
  margin: 0;
  padding: 4px;
  overflow: auto;
  box-sizing: border-box;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--el-box-shadow);
  list-style: none;
  transform-origin: top left;
  animation: clock-in var(--pg-dur-fast) var(--pg-ease);
}
@keyframes clock-in {
  from { opacity: 0; transform: scale(0.96); }
}
.clock-option {
  height: 32px;
  padding: 0 8px;
  border-radius: var(--pg-radius-tag);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: 2rem;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
}
.clock-option.is-active {
  background: var(--el-fill-color-light);
}
.clock-option.is-chosen {
  font-weight: 500;
}
.clock-invalid {
  margin-top: 4px;
  width: max-content;
  max-width: 240px;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
@media (max-width: 600px) {
  .clock-box { height: 44px; }
  .clock-option { height: 44px; line-height: 2.75rem; }
}
</style>
