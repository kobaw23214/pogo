<script setup lang="ts">
import { nextTick, onMounted, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import { Warning } from "@/components/icons/lineIcons";
import { platformApi } from "@/api/platform";
import type { RuleGroup } from "@/api/types";
import { problemOf, problemText } from "@/agent/allowRules";
import RuleEffectPill from "./RuleEffectPill.vue";

/**
 * A new rule group (board 67 ③): a name, and what the group does with a
 * matching command — ask (the default), deny or allow, each with what it
 * means. The effect is not changed later. Rules are added on the group's own
 * page, which this opens on once the group exists. The dialog's footer holds
 * the buttons and calls submit.
 */
const props = defineProps<{ agentId: string; allowAll: boolean }>();
const emit = defineEmits<{ created: [group: RuleGroup] }>();
const { t } = useI18n();
const uid = useId();

const EFFECTS = ["ask", "deny", "allow"] as const;
const name = ref("");
const effect = ref<(typeof EFFECTS)[number]>("ask");
const creating = ref(false);
const problem = ref("");
const nameEl = ref<HTMLInputElement | null>(null);

async function submit() {
  if (creating.value) return;
  if (!name.value.trim()) {
    problem.value = problemText({ code: "group_name" });
    nameEl.value?.focus();
    return;
  }
  creating.value = true;
  problem.value = "";
  try {
    emit("created", await platformApi.assistant.createRuleGroup(props.agentId, name.value, effect.value));
  } catch (error) {
    problem.value = problemText(problemOf(error));
    await nextTick();
    nameEl.value?.focus();
  } finally {
    creating.value = false;
  }
}
defineExpose({ submit, creating });
onMounted(() => nameEl.value?.focus());
</script>

<template>
  <form class="create" novalidate data-testid="rule-group-create" @submit.prevent="submit">
    <div class="field">
      <label :for="`${uid}-name`">{{ t("allowRules.create.name") }}</label>
      <p :id="`${uid}-name-hint`" class="hint">{{ t("allowRules.create.nameHint") }}</p>
      <input :id="`${uid}-name`" ref="nameEl" v-model="name" class="input" type="text" maxlength="40" autocomplete="off"
        :placeholder="t('allowRules.create.namePlaceholder')" :aria-describedby="problem ? `${uid}-problem ${uid}-name-hint` : `${uid}-name-hint`"
        :aria-invalid="problem ? true : undefined" data-testid="rule-group-name" @input="problem = ''" />
      <p v-if="problem" :id="`${uid}-problem`" class="problem" role="alert"><Warning class="icon" aria-hidden="true" /><span>{{ problem }}</span></p>
    </div>
    <fieldset class="field">
      <legend>{{ t("allowRules.create.effect") }}</legend>
      <p class="hint">{{ t("allowRules.create.effectHint") }}</p>
      <p v-if="allowAll" class="hint">{{ t("allowRules.allCommands.verdict") }}</p>
      <div class="choices">
        <label v-for="e in EFFECTS" :key="e" class="choice" :class="{ on: effect === e }" :data-testid="`rule-group-effect-${e}`">
          <input v-model="effect" class="radio" type="radio" :name="`${uid}-effect`" :value="e" />
          <span class="body"><RuleEffectPill :effect="e" /><span v-if="!allowAll" class="text">{{ t(`allowRules.create.choices.${e}`) }}</span></span>
        </label>
      </div>
    </fieldset>
    <p class="note">{{ t("allowRules.create.next") }}</p>
    <button type="submit" hidden />
  </form>
</template>

<style scoped>
.create { display: grid; gap: 16px; min-width: 0; }
.field { display: grid; gap: 4px; min-width: 0; margin: 0; padding: 0; border: 0; }
.field > label, legend { padding: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.hint, .note { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.field > .hint { margin-bottom: 2px; }
.input {
  box-sizing: border-box;
  width: 100%;
  height: 36px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.input::placeholder { color: var(--el-text-color-placeholder); }
.input:hover { border-color: var(--el-text-color-secondary); }
.input:focus-visible { outline: none; border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.input[aria-invalid="true"] { border-color: var(--pg-danger-text); }
.problem { display: flex; gap: 6px; align-items: flex-start; margin: 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.problem .icon { width: 14px; height: 14px; flex: none; margin-top: 2px; }
.choices { display: grid; gap: 8px; }
.choice {
  display: grid;
  grid-template-columns: 18px minmax(0, 1fr);
  gap: 10px;
  align-items: start;
  padding: 10px 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  cursor: pointer;
  transition: border-color var(--pg-dur-fast) var(--pg-ease), background-color var(--pg-dur-fast) var(--pg-ease);
}
.choice:hover { border-color: var(--el-border-color); }
.choice.on { border-color: var(--pg-accent-line); background: var(--pg-accent-wash); }
.choice:has(.radio:focus-visible) { box-shadow: var(--pg-ring); }
.radio { width: 16px; height: 16px; margin: 3px 0 0; accent-color: var(--el-color-primary); cursor: pointer; }
.radio:focus-visible { outline: none; }
.body { display: grid; gap: 4px; justify-items: start; }
.text { color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
@media (prefers-reduced-motion: reduce) { .choice, .input { transition: none; } }
</style>
