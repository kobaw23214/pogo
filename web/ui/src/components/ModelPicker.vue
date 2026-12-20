<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, nextTick, ref, watch } from "vue";
import { ChevronDown, Model } from "@/components/icons/lineIcons";
import { useI18n } from "vue-i18n";
import type { ModelInfo } from "@/api/types";
import { PgMenu, type PgMenuEntry, type PgMenuItem } from "@/components/base";
import { formatTokens } from "./settings/modelConfig";

// Button + menu sitting in the composer bar: the button names only the
// current model; provider and context window are on the rows, where they help
// choose instead of cluttering the bar.
//
// It is the base menu (ui-details 22), so it reads and works like every other
// menu: rows of 40 with the note at the right, the current one ticked in the
// ink colour rather than the accent, focus on the current model when it
// opens, the arrow keys and a typed letter to move, Esc to close. It used to
// be a popover of buttons no arrow key moved through.
const props = defineProps<{
  models: ModelInfo[];
  current?: string;
  /** disabled while a run is in flight — switching models mid-run returns 409. */
  disabled?: boolean;
  disabledTip?: string;
}>();

const emit = defineEmits<{ change: [string] }>();

const { t } = useI18n();

const open = ref(false);

// Choosing a model turns the button off while the choice is saved, and a
// disabled button cannot hold focus: someone who chose from the keyboard was
// left on the page body. Focus comes back to the button when it is on again,
// unless it has gone somewhere else meanwhile.
const button = ref<HTMLButtonElement | null>(null);
let heldFocus = false;
watch(() => props.disabled, (off) => {
  if (off) { heldFocus = !!button.value && document.activeElement === button.value; return; }
  if (!heldFocus) return;
  heldFocus = false;
  void nextTick(() => {
    const at = document.activeElement;
    if (!at || at === document.body) button.value?.focus({ preventScroll: true });
  });
});

// A model whose context is not set has none to show: "0K" read as though it
// could hold nothing (it runs with agent.FallbackWorkingWindow). The size is
// written as on the Models page.
const ctx = (m: ModelInfo) => {
  const size = formatTokens(m.context_window);
  return size ? t("modelPicker.context", { n: size }) : t("modelPicker.contextUnset");
};

// A model whose key is missing is listed but cannot be chosen: hiding it would
// leave you wondering where it went, and naming the variable says what to do.
// The installation's placeholder is listed as what it is: nothing is behind it.
const hint = (m: ModelInfo) =>
  m.configured ? `${m.provider} · ${ctx(m)}` : m.placeholder ? t("modelPicker.placeholder") : t("modelPicker.needsKey", { key: m.key_env ?? "key" });
const items = computed<PgMenuEntry[]>(() => props.models.map((m): PgMenuItem => ({
  key: m.id,
  label: m.id,
  hint: hint(m),
  checked: m.id === props.current,
  disabled: !m.configured,
})));

function pick(id: string) {
  if (props.disabled) return;
  if (id !== props.current) emit("change", id);
}

const tip = computed(() => open.value ? null : props.disabled ? (props.disabledTip || t("modelPicker.tipDisabled")) : t("modelPicker.tip"));

// Shown beside the button rather than on every row, because it is a property of
// what is in effect rather than a reason to choose one entry over another.
const subagentModel = computed(
  () => props.models.find((m) => m.id === props.current)?.subagent_model,
);
</script>

<template>
  <PgMenu v-model:open="open" :items="items" placement="top-start" :label="t('modelPicker.menuLabel')" @select="pick">
    <template #trigger="{ props: menu }">
      <button ref="button" v-bind="menu" v-tip="tip" type="button" class="picker-btn" :disabled="disabled" data-testid="model-picker">
        <Model class="lead" />
        <span class="name">{{ current || t("modelPicker.selectModel") }}</span>
        <ChevronDown class="caret" :class="{ open }" />
      </button>
    </template>
  </PgMenu>
  <!-- A sibling rather than part of the menu, so the bar is unchanged for
       anyone with no mapping configured. -->
  <span
    v-if="subagentModel"
    class="sub"
    v-tip="t('modelPicker.subagentTip', { model: subagentModel, current })"
    >{{ t("modelPicker.subagentLabel", { model: subagentModel }) }}</span
  >
</template>

<style scoped lang="scss">
/* Board 05: 28 high, eight in from each side, a 14px icon six from its name,
   13/20 in the regular ink and the regular weight, a 12px caret. The same
   rule is in PolicyPicker — the two read as one kind of button. */
.picker-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  font: inherit;
  font-size: 0.8125rem;
  line-height: 1.25rem;
  font-weight: 400;
  color: var(--el-text-color-regular);
  white-space: nowrap;
  cursor: pointer;
  transition: background var(--pg-dur-fast) var(--pg-ease);

  .lead {
    flex: none;
    width: 14px;
    height: 14px;
  }

  &:hover:not(:disabled) {
    background: var(--el-fill-color-light);
  }

  &:disabled {
    opacity: 0.6;
    cursor: default;
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }
}

.caret {
  flex: none;
  width: 12px;
  height: 12px;
  /* It turns with the menu it opens, on the menu's own step. */
  transition: transform var(--pg-dur-fast) var(--pg-ease);

  &.open {
    transform: rotate(180deg);
  }
}

/* Quiet on purpose: it is a fact about the configuration, not a control and not
   a warning. */
.sub {
  font: var(--pg-font-note) ui-monospace, SFMono-Regular, Menlo, monospace;
  color: var(--el-text-color-secondary);
  white-space: nowrap;
  cursor: help;
}
</style>
