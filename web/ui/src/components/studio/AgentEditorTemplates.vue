<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { templateText } from "@/agent/builtinTemplates";
import { useI18n } from "vue-i18n";
import { ChevronDown, Close } from "@/components/icons/lineIcons";
import { PgButton, PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import type { AgentTemplate } from "@/agent/platformTypes";

/**
 * Where a new Agent starts from (ui-details 37): one row of buttons — Blank
 * first, then the workspace's templates. Choosing one fills in what the Agent
 * does and its opening suggestions; everything stays editable.
 *
 * Five fit in the row. The rest are in "More", which is also where an
 * operator saves the current draft as a template or removes one — things
 * done once in a while, kept out of the row everyone reads.
 */
const props = defineProps<{
  templates: AgentTemplate[];
  /** The template the draft was filled from; null is the blank start. */
  selected: string | null;
  /** An ordinary account starts from templates but does not curate them. */
  readOnly?: boolean;
  saving: boolean;
  /** Whether the draft can become a template right now (its text is within limits). */
  canSave: boolean;
  /** Offered as the new template's name. */
  draftName: string;
}>();
const emit = defineEmits<{
  apply: [template: AgentTemplate | null];
  create: [name: string];
  remove: [id: string];
}>();
const { t } = useI18n();

const IN_ROW = 4;
/** The templates in the row: the first four, with the chosen one swapped in if it is further down. */
const inRow = computed(() => {
  const row = props.templates.slice(0, IN_ROW);
  const chosen = props.templates.find(template => template.id === props.selected);
  if (chosen && !row.includes(chosen)) row[row.length - 1] = chosen;
  return row;
});
const overflow = computed(() => props.templates.filter(template => !inRow.value.includes(template)));

const panel = ref<"save" | "manage" | null>(null);
const name = ref("");
const nameMissing = ref(false);
const nameInput = ref<HTMLInputElement | null>(null);
const confirming = ref<string | null>(null);

const menu = computed<PgMenuEntry[]>(() => {
  const entries: PgMenuEntry[] = overflow.value.map(template => ({ key: `use:${template.id}`, label: templateText(template).name }));
  if (!props.readOnly) {
    if (entries.length) entries.push({ separator: true });
    entries.push({ key: "save", label: t("agentEditor.templates.saveCurrent") });
    if (props.templates.length) entries.push({ key: "manage", label: t("agentEditor.templates.manage") });
  }
  return entries;
});

function choose(key: string) {
  if (key === "save") {
    name.value = props.draftName.trim();
    nameMissing.value = false;
    panel.value = "save";
    void nextTick(() => nameInput.value?.focus());
  } else if (key === "manage") {
    confirming.value = null;
    panel.value = "manage";
  } else {
    const template = props.templates.find(candidate => `use:${candidate.id}` === key);
    if (template) emit("apply", template);
  }
}

function save() {
  const value = name.value.trim();
  nameMissing.value = !value;
  if (!value || !props.canSave || props.saving) return;
  emit("create", value);
}

// A list that grew is a template that was saved: fold the form away.
watch(() => props.templates.length, (now, was) => {
  if (now > was && panel.value === "save") panel.value = null;
  if (!now && panel.value === "manage") panel.value = null;
  confirming.value = null;
});
</script>

<template>
  <section class="templates" :aria-label="t('agentEditor.templates.label')">
    <p class="templates-label">{{ t("agentEditor.templates.label") }}</p>
    <div class="templates-row">
      <button type="button" class="chip" :class="{ on: selected === null }" :aria-pressed="selected === null" @click="emit('apply', null)">
        {{ t("agentEditor.templates.blank") }}
      </button>
      <button
        v-for="template in inRow"
        :key="template.id"
        type="button"
        class="chip"
        :class="{ on: selected === template.id }"
        :aria-pressed="selected === template.id"
        @click="emit('apply', template)"
      >
        {{ templateText(template).name }}
      </button>
      <PgMenu v-if="menu.length" :items="menu" :label="t('agentEditor.templates.more')" @select="choose">
        <template #trigger="{ props: trigger }">
          <PgButton v-bind="trigger" variant="text" class="templates-more">
            {{ t("agentEditor.templates.more") }}
            <el-icon aria-hidden="true"><ChevronDown /></el-icon>
          </PgButton>
        </template>
      </PgMenu>
    </div>

    <form v-if="panel === 'save'" class="templates-panel" @submit.prevent="save">
      <label class="panel-label" for="agent-template-name">{{ t("agentEditor.templates.name") }}</label>
      <div class="panel-line">
        <input
          id="agent-template-name"
          ref="nameInput"
          v-model="name"
          class="panel-input"
          type="text"
          maxlength="60"
          :aria-invalid="nameMissing"
          :aria-describedby="nameMissing ? 'agent-template-name-error' : undefined"
          @keydown.esc.stop.prevent="panel = null"
        />
        <PgButton type="submit" :loading="saving" :disabled="!canSave">
          {{ saving ? t("agentEditor.templates.saving") : t("agentEditor.templates.save") }}
        </PgButton>
        <PgButton variant="text" :disabled="saving" @click="panel = null">{{ t("common.cancel") }}</PgButton>
      </div>
      <p v-if="nameMissing" id="agent-template-name-error" class="panel-error" role="alert">{{ t("agentEditor.templates.nameRequired") }}</p>
    </form>

    <div v-else-if="panel === 'manage'" class="templates-panel">
      <ul class="manage-list">
        <li v-for="template in templates" :key="template.id" class="manage-item">
          <template v-if="confirming === template.id">
            <span class="manage-question" role="alert">{{ t("agentEditor.templates.removeConfirm", { name: templateText(template).name }) }}</span>
            <PgButton size="sm" variant="text" @click="confirming = null">{{ t("common.cancel") }}</PgButton>
            <PgButton size="sm" danger :disabled="saving" @click="emit('remove', template.id)">{{ t("common.delete") }}</PgButton>
          </template>
          <template v-else>
            <span class="manage-name">{{ templateText(template).name }}</span>
            <PgIconButton :size="28" :label="t('agentEditor.templates.remove', { name: templateText(template).name })" @click="confirming = template.id">
              <el-icon><Close /></el-icon>
            </PgIconButton>
          </template>
        </li>
      </ul>
      <div class="panel-end"><PgButton size="sm" @click="panel = null">{{ t("agentEditor.templates.done") }}</PgButton></div>
    </div>
  </section>
</template>

<style scoped>
.templates-label { margin: 0 0 8px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.templates-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.chip {
  flex: none;
  max-width: 180px;
  height: 2rem; /* in rem, like its words (ui-details 46) */
  padding: 0 12px;
  overflow: hidden;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
  transition: border-color var(--pg-dur-fast) var(--pg-ease), background-color var(--pg-dur-fast) var(--pg-ease);
}
.chip:hover { border-color: var(--el-text-color-secondary); transition-duration: 0s; }
/* Chosen is the ink colour, not the accent: it says which one, not that anything is live. */
.chip.on { border-color: var(--el-text-color-primary); font-weight: 500; }
/* The row's own size for "more" (board 37): 13 with the chips, 8 either side. */
.templates-row .templates-more { gap: 4px; padding: 0 7px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.templates-more .el-icon { font-size: 0.875rem; }
.templates-panel {
  margin-top: 10px;
  padding: 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-lighter);
}
.panel-label { display: block; margin-bottom: 6px; font-size: var(--pg-font-aux); font-weight: 600; }
.panel-line { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.panel-input {
  flex: 1;
  min-width: 160px;
  height: 2rem;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
}
.panel-input[aria-invalid="true"] { border-color: var(--el-color-danger); }
.panel-error { margin: 6px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); }
.manage-list { margin: 0; padding: 0; list-style: none; }
.manage-item { display: flex; align-items: center; gap: 8px; min-height: 36px; }
.manage-item + .manage-item { border-top: 1px solid var(--el-border-color-lighter); }
.manage-name, .manage-question { flex: 1; min-width: 0; font-size: var(--pg-font-ui); }
.manage-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.panel-end { display: flex; justify-content: flex-end; margin-top: 8px; }
</style>
