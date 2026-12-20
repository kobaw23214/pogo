<script setup lang="ts">
import { ref } from "vue";
import { useI18n } from "vue-i18n";
import { Close, More, Plus } from "@/components/icons/lineIcons";
import { PgButton, PgIconButton } from "@/components/base";
import InlineComposer from "@/components/InlineComposer.vue";
import { starterCardComposerParts } from "@/components/starterCardDraft";
import { AGENT_FORM_LIMITS } from "@/agent/studioPresentation";
import StarterIconPicker from "./StarterIconPicker.vue";
import type { AgentEditor } from "./useAgentEditor";

/**
 * Opening suggestions (ui-details 37): what an empty session offers to send.
 * One is one sentence. The icon, heading and corner tag a suggestion can also
 * carry are optional and folded behind each row's "more" button, so the
 * common case is a column of single-line inputs.
 *
 * "Generate from its role" asks the model for three, from the name and what
 * the Agent does, and appends them.
 */
const props = defineProps<{ editor: AgentEditor }>();
const { t } = useI18n();

/** Rows whose icon, heading and tag are showing. */
const expanded = ref(new Set<number>());
function toggleMore(i: number) {
  const next = new Set(expanded.value);
  if (next.has(i)) next.delete(i);
  else next.add(i);
  expanded.value = next;
}
function remove(i: number) {
  props.editor.removeStarter(i);
  expanded.value = new Set();
}
const example = (i: number) => [t("studioManagement.text166"), t("studioManagement.text167"), t("studioManagement.text168")][i] || t("agentEditor.starters.placeholder");
</script>

<template>
  <div class="starters">
    <div class="starters-head">
      <p class="starters-hint">{{ t("agentEditor.starters.hint") }}</p>
      <PgButton v-if="editor.generating" variant="text" @click="editor.cancelGeneration()">{{ t("common.cancel") }}</PgButton>
      <PgButton :loading="editor.generating" :disabled="!editor.canGenerate && !editor.generating" aria-describedby="agent-starters-state" @click="editor.generateStarters">
        {{ editor.generating ? t("agentEditor.starters.generating") : t("agentEditor.starters.generate") }}
      </PgButton>
    </div>
    <p id="agent-starters-state" class="starters-state" :class="{ bad: !!editor.generationError }" :role="editor.generationError ? 'alert' : 'status'">
      {{ editor.generationError || editor.generationMessage || (editor.generating ? "" : editor.generationReason) }}
    </p>

    <ol class="starters-list">
      <li v-for="(s, i) in editor.form.starters" :key="i" class="starter">
        <template v-if="s.parts?.length">
          <div class="starter-line">
            <InlineComposer :model-value="starterCardComposerParts(s)" class="starter-structured" :disabled="true" :aria-label="t('agentEditor.starters.item', { n: i + 1 })" />
            <PgIconButton :size="28" :label="t('agentEditor.starters.remove', { n: i + 1 })" @click="remove(i)"><el-icon><Close /></el-icon></PgIconButton>
          </div>
          <p class="starter-note">{{ t("agentEditor.starters.structured") }}</p>
        </template>
        <template v-else>
          <div class="starter-line plain">
            <input
              v-model="s.prompt"
              class="starter-input"
              type="text"
              :maxlength="AGENT_FORM_LIMITS.starter"
              :placeholder="example(i)"
              :aria-label="t('agentEditor.starters.item', { n: i + 1 })"
            />
            <PgIconButton
              :size="28"
              :label="t('agentEditor.starters.more')"
              :aria-expanded="expanded.has(i)"
              :class="{ marked: !expanded.has(i) && (s.icon || s.title || s.label) }"
              @click="toggleMore(i)"
            >
              <el-icon><More /></el-icon>
            </PgIconButton>
            <PgIconButton
              v-if="editor.form.starters.length > 3 || s.prompt.trim()"
              :size="28"
              :label="t('agentEditor.starters.remove', { n: i + 1 })"
              @click="remove(i)"
            >
              <el-icon><Close /></el-icon>
            </PgIconButton>
            <span v-else class="starter-spacer" aria-hidden="true" />
          </div>
          <div v-if="expanded.has(i)" class="starter-extra" role="group" :aria-label="t('agentEditor.starters.more')">
            <span class="starter-extra-field">
              <span class="starter-extra-label">{{ t("agentEditor.starters.icon") }}</span>
              <StarterIconPicker v-model="s.icon" :label="t('agentEditor.starters.icon')" />
            </span>
            <label class="starter-extra-field grow">
              <span class="starter-extra-label">{{ t("agentEditor.starters.heading") }}</span>
              <input v-model="s.title" class="starter-input" type="text" :maxlength="AGENT_FORM_LIMITS.starterTitle" :placeholder="t('agentEditor.starters.headingPlaceholder')" />
            </label>
            <label class="starter-extra-field grow">
              <span class="starter-extra-label">{{ t("agentEditor.starters.tag") }}</span>
              <input v-model="s.label" class="starter-input" type="text" :maxlength="AGENT_FORM_LIMITS.starterLabel" :placeholder="t('agentEditor.starters.tagPlaceholder')" />
            </label>
          </div>
        </template>
      </li>
    </ol>
    <PgButton variant="text" class="starters-add" @click="editor.addStarter">
      <el-icon aria-hidden="true"><Plus /></el-icon>{{ t("agentEditor.starters.add") }}
    </PgButton>
  </div>
</template>

<style scoped>
.starters-head { display: flex; align-items: center; gap: 8px; }
.starters-hint { flex: 1; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.starters-state { min-height: 0; margin: 4px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.starters-state:empty { display: none; }
.starters-state.bad { color: var(--pg-danger-text); }
.starters-list { display: flex; flex-direction: column; gap: 8px; margin: 12px 0 10px; padding: 0; list-style: none; }
.starter-line { display: flex; align-items: center; gap: 4px; }
/* Board 37: a suggestion is one box, 36 high, its words at 12 from the edge
   and its buttons inside at the right. The box takes the field's edge and
   states; the input in it has none of its own. */
.starter-line.plain {
  gap: 2px;
  height: 36px;
  padding: 0 6px 0 12px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.starter-line.plain:hover { border-color: var(--el-text-color-secondary); }
.starter-line.plain:has(.starter-input:focus) { border-color: var(--el-text-color-primary); }
.starter-line.plain > .starter-input { height: 34px; margin-right: 6px; padding: 0; border: 0; background: transparent; }
.starter-line.plain :deep(.el-icon) { font-size: 0.875rem; }
.starters-add { height: 28px; padding: 0; }
.starters-add .el-icon { font-size: 1rem; }
.starter-input {
  flex: 1;
  min-width: 0;
  height: 36px;
  padding: 0 12px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.starter-input:hover { border-color: var(--el-text-color-secondary); }
.starter-input:focus { border-color: var(--el-text-color-primary); outline: 0; }
.starter-input::placeholder { color: var(--el-text-color-placeholder); }
.starter-structured { flex: 1; min-width: 0; }
.starter-note { margin: 4px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.starter-spacer { flex: none; width: 28px; }
/* A row whose folded part holds something: the button says so with a dot. */
.marked { position: relative; }
.marked::after { content: ""; position: absolute; top: 5px; right: 5px; width: 5px; height: 5px; border-radius: var(--pg-radius-full); background: var(--el-text-color-secondary); }
.starter-extra { display: flex; flex-wrap: wrap; align-items: flex-end; gap: 8px; margin: 8px 0 4px; }
.starter-extra-field { display: flex; flex-direction: column; gap: 4px; }
.starter-extra-field.grow { flex: 1; min-width: 140px; }
.starter-extra-label { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
</style>
