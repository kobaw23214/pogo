<script setup lang="ts">
import { computed, h, ref, watch, type FunctionalComponent } from "vue";
import { ChevronDown, Lock, PlanFirst, Shield, Warning } from "@/components/icons/lineIcons";
import { useI18n } from "vue-i18n";
import type { ConversationPolicyMode } from "@/api/types";
import { PgMenu, vTip, type PgMenuEntry, type PgMenuItem } from "@/components/base";
import { allowRulesMounted, openAllowRules } from "@/agent/allowRules";

const RULES = "rules";

// "什么时候问我": how much of the Agent's work stops for a confirmation, in the
// composer bar. Three choices — every step, commands only, never — each with a
// line saying when it asks (boards 05 and 22).
//
// It is the base menu (PgMenu), so it behaves like every other menu: opening
// it puts focus on the current choice, the arrow keys move, Enter or Space
// chooses, Esc closes and gives focus back to the button. The rows used to be
// plain divs that no key could reach.
//
// Switching to "never" turns the command confirmation off with no dialog in
// between, so the warning colour on that row — its icon, and the button once
// it is chosen — is the whole warning. It sits behind a rule of its own.
const props = withDefaults(defineProps<{
  mode: ConversationPolicyMode;
  /** remaining turns of a turn-limited auto run, when there is one. */
  remaining?: number;
  disabled?: boolean;
  /** The full conversation owns the Agent-wide saved rules dialog. */
  rules?: boolean;
}>(), { rules: true });

const emit = defineEmits<{ change: [ConversationPolicyMode] }>();

const { t } = useI18n();

const open = ref(false);
watch(() => props.disabled, disabled => { if (disabled) open.value = false; });

/** The warning sign in the warning colour whether or not its row is current. */
const NeverAsk: FunctionalComponent = (_, { attrs }) => h(Warning, { ...attrs, style: { color: "var(--pg-warning-text)" } });
// As boards 05 and 22 draw them: a lock, a shield, the warning sign.
const ICONS = { plan: PlanFirst, strict: Lock, standard: Shield, auto: NeverAsk } as const;

const label = (mode: ConversationPolicyMode) => t(`policyPicker.modes.${mode}.label`);
const row = (mode: ConversationPolicyMode): PgMenuItem => ({
  key: mode,
  label: label(mode),
  description: t(`policyPicker.modes.${mode}.desc`),
  icon: ICONS[mode],
  checked: mode === props.mode,
});
const items = computed<PgMenuEntry[]>(() => [
  { heading: t("policyPicker.menuTitle") },
  // Plan first and apart: it is not an answer to when to ask but a way of
  // working — look, propose, change nothing until the plan is approved.
  row("plan"),
  { separator: true },
  row("strict"),
  row("standard"),
  { separator: true },
  row("auto"),
  // The saved rules — always allow, ask, deny — where the conversation has
  // an Agent's list to open (core-permissions).
  ...(props.rules && allowRulesMounted.value > 0 ? [{ separator: true } as const, { key: RULES, label: t("allowRules.manage") }] : []),
]);
const tip = computed(() => t("policyPicker.tip", { mode: label(props.mode) }));

function pick(key: string) {
  if (props.disabled) return;
  if (key === RULES) openAllowRules();
  else if (key !== props.mode) emit("change", key as ConversationPolicyMode);
}
</script>

<template>
  <PgMenu v-model:open="open" :items="items" placement="top-start" :width="320" @select="pick">
    <template #trigger="{ props: menu }">
      <!-- The tip keeps quiet while the menu it would describe is open. -->
      <button v-bind="menu" v-tip="open ? null : tip" type="button" class="policy-btn" :class="mode" :aria-label="tip" :disabled="disabled" data-testid="policy-picker">
        <!-- The button in "never ask" is in the warning colour whole, so its sign takes the text's. -->
        <component :is="mode === 'auto' ? Warning : ICONS[mode]" class="lead" />
        <span class="name">{{ label(mode) }}{{ remaining ? ` ·${remaining}` : "" }}</span>
        <ChevronDown class="caret" :class="{ open }" />
      </button>
    </template>
  </PgMenu>
</template>

<style scoped lang="scss">
/* Board 05, the same button as the model's beside it: 28 high, eight in, a
   14px icon six from the name, 13/20 regular, a 12px caret. */
.policy-btn {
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
  cursor: pointer;
  white-space: nowrap;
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

  /* Only "never ask" shouts. */
  &.auto {
    color: var(--pg-warning-text);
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
</style>
