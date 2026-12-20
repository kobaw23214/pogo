<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Check, Refresh, Search } from "@/components/icons/lineIcons";
import { PgButton } from "@/components/base";
import SkillToolsConfiguration from "./SkillToolsConfiguration.vue";
import type { AgentEditor } from "./useAgentEditor";

/**
 * Skills and tools, opened from the editor's options (ui-details 37).
 *
 *   Skills  3 of 7 on              Base tools  4 groups, 18 tools
 *   [on] Office documents  …       ✓  Read files and search  always on
 *   [on] Web development   …       [on] Change files          …
 *   …                              [on] Run commands          …
 *   4 more skills                  See all 18 tools
 *
 * Skills switch one by one. The base tools switch in their four groups
 * (agent/toolGroups.ts); the names stay behind "see all", where a single tool
 * can still be ticked, so nothing an Agent could do before is out of reach.
 */
const props = defineProps<{
  editor: AgentEditor;
  /** The section is open: the skills that are on move to the top, once per opening. */
  active?: boolean;
  loading?: boolean;
  error?: string;
}>();
const emit = defineEmits<{ retry: [] }>();
const { t } = useI18n();

const SHOWN = 4;
const allSkills = ref(false);
const allTools = ref(false);

// What is on comes first, so the four rows showing are the ones that matter.
// The order is taken when the section opens and kept while it is open: a row
// does not jump away from the pointer that just switched it.
const order = ref<string[]>([]);
watch(() => [props.active, props.editor.allSkillRows.length] as const, (now, was) => {
  if (now[0] && (!was?.[0] || !order.value.length)) {
    const rows = props.editor.allSkillRows;
    order.value = [...rows.filter(row => row.selected), ...rows.filter(row => !row.selected)].map(row => row.id);
  }
}, { immediate: true });
const rank = (id: string) => { const at = order.value.indexOf(id); return at < 0 ? order.value.length : at; };
const sorted = <T extends { id: string }>(rows: readonly T[]) => [...rows].sort((a, b) => rank(a.id) - rank(b.id));
const skillRows = computed(() => (allSkills.value ? sorted(props.editor.skillView) : sorted(props.editor.allSkillRows).slice(0, SHOWN)));
const hiddenSkills = computed(() => Math.max(0, props.editor.allSkillRows.length - SHOWN));
const skillsOn = computed(() => props.editor.allSkillRows.filter(row => row.selected).length);
const toolTotal = computed(() => props.editor.toolGroups.groups.reduce((sum, group) => sum + group.tools.length, 0) + props.editor.toolGroups.other.length);
const showInherited = computed(() => props.editor.mode === "edit" && (props.editor.form.skillsInherited || props.editor.form.toolsInherited));

function skillNote(row: AgentEditor["allSkillRows"][number]): string {
  if (row.builtin && row.locked && row.selected) return t("agentEditor.skills.always");
  if (row.disabled) return t("agentEditor.skills.unavailable");
  if (row.mixed) return t("agentEditor.skills.partial");
  return "";
}
</script>

<template>
  <div class="caps">
    <p v-if="loading" class="caps-state" role="status">{{ t("agentEditor.skills.loading") }}</p>
    <div v-else-if="error" class="caps-state bad" role="alert">
      <span>{{ t("agentEditor.skills.failed", { message: error }) }}</span>
      <PgButton size="sm" @click="emit('retry')">
        <el-icon aria-hidden="true"><Refresh /></el-icon>{{ t("common.retry") }}
      </PgButton>
    </div>

    <template v-else>
      <p v-if="showInherited" class="caps-note" role="note">{{ t("agentEditor.skills.inherited") }}</p>
      <p v-if="editor.hasLegacySkillGrants" class="caps-note" role="note">{{ t("agentEditor.skills.legacy") }}</p>

      <div class="caps-columns">
        <section class="caps-col" aria-labelledby="agent-caps-skills">
          <h4 id="agent-caps-skills" class="caps-head">
            {{ t("agentEditor.skills.heading") }}
            <span class="caps-count">{{ t("agentEditor.skills.count", { on: skillsOn, total: editor.allSkillRows.length }) }}</span>
          </h4>

          <div v-if="editor.skillOptions.unavailable.length" class="caps-note warn" role="note">
            <p>{{ t("agentEditor.skills.unavailableTitle") }}</p>
            <p v-for="skill in editor.skillOptions.unavailable" :key="skill.id" class="caps-gone">
              <span>{{ skill.name }} · {{ skill.reason }}</span>
              <PgButton size="sm" variant="text" :aria-label="t('agentEditor.skills.removeNamed', { name: skill.name })" @click="editor.removeUnavailableSkill(skill.id)">
                {{ t("agentEditor.skills.remove") }}
              </PgButton>
            </p>
          </div>

          <label v-if="allSkills && editor.allSkillRows.length > 8" class="caps-search">
            <el-icon aria-hidden="true"><Search /></el-icon>
            <input v-model="editor.skillQuery" type="search" :placeholder="t('agentEditor.skills.search')" :aria-label="t('agentEditor.skills.search')" />
          </label>

          <p v-if="!editor.allSkillRows.length" class="caps-empty">{{ t("agentEditor.skills.empty") }}</p>
          <p v-else-if="!skillRows.length" class="caps-empty">{{ t("agentEditor.skills.noMatch") }}</p>
          <ul v-else class="caps-list">
            <li v-for="row in skillRows" :key="row.id" class="caps-row" :class="{ off: row.disabled }">
              <span v-if="row.builtin && row.locked && row.selected" class="caps-fixed" aria-hidden="true"><el-icon><Check /></el-icon></span>
              <el-switch
                v-else
                :model-value="row.selected"
                :disabled="row.locked"
                :aria-label="row.name"
                @change="editor.toggleSkill(row.id)"
              />
              <span class="caps-text">
                <span class="caps-name">{{ row.name }}</span>
                <span class="caps-desc">{{ skillNote(row) || row.desc }}</span>
              </span>
            </li>
          </ul>
          <PgButton v-if="hiddenSkills" variant="text" size="sm" class="caps-more" :aria-expanded="allSkills" @click="allSkills = !allSkills; editor.skillQuery = ''">
            {{ allSkills ? t("agentEditor.skills.fewer") : t("agentEditor.skills.more", { count: hiddenSkills }, hiddenSkills) }}
          </PgButton>
        </section>

        <section class="caps-col" aria-labelledby="agent-caps-tools">
          <h4 id="agent-caps-tools" class="caps-head">
            {{ t("agentEditor.tools.heading") }}
            <span class="caps-count">{{ t("agentEditor.tools.count", { groups: editor.toolGroups.groups.length, tools: toolTotal }) }}</span>
          </h4>
          <ul class="caps-list">
            <li v-for="group in editor.toolGroups.groups" :key="group.id" class="caps-row">
              <span v-if="group.alwaysOn" class="caps-fixed" aria-hidden="true"><el-icon><Check /></el-icon></span>
              <el-switch
                v-else
                :model-value="group.state !== 'off'"
                :aria-label="t(`agentEditor.tools.groups.${group.id}.name`)"
                @change="editor.toggleToolGroup(group.id)"
              />
              <span class="caps-text">
                <span class="caps-name">{{ t(`agentEditor.tools.groups.${group.id}.name`) }}</span>
                <span class="caps-desc">{{ group.alwaysOn ? t("agentEditor.tools.always") : group.state === "partial" ? t("agentEditor.skills.partial") : t(`agentEditor.tools.groups.${group.id}.desc`) }}</span>
              </span>
            </li>
          </ul>
          <PgButton variant="text" size="sm" class="caps-more" :aria-expanded="allTools" aria-controls="agent-caps-all-tools" @click="allTools = !allTools">
            {{ allTools ? t("agentEditor.tools.hideAll") : t("agentEditor.tools.seeAll", { count: toolTotal }) }}
          </PgButton>
        </section>
      </div>

      <div v-if="allTools" id="agent-caps-all-tools" class="caps-all" role="group" :aria-label="t('agentEditor.tools.listLabel')">
        <label v-for="row in editor.generalToolRows" :key="row.id" class="caps-tool">
          <input type="checkbox" :checked="row.selected" :disabled="row.locked" @change="editor.toggleTool(row.id)" />
          <code class="caps-tool-name">{{ row.name }}</code>
          <span class="caps-tool-desc">{{ row.locked ? t("agentEditor.tools.always") : row.desc }}</span>
        </label>
        <template v-if="editor.linkedToolRows.length">
          <p class="caps-all-head">{{ t("agentEditor.tools.withSkillHeading") }}</p>
          <label v-for="row in editor.linkedToolRows" :key="row.id" class="caps-tool">
            <input type="checkbox" :checked="row.selected" disabled />
            <code class="caps-tool-name">{{ row.name }}</code>
            <span class="caps-tool-desc">{{ t("agentEditor.tools.withSkill", { skill: row.associatedSkill }) }}</span>
          </label>
        </template>
      </div>

      <p v-if="editor.toolWarning" class="caps-note warn" role="note">{{ editor.toolWarning }}</p>
      <p v-if="editor.runtimeSkillMode" class="caps-note">{{ t("agentEditor.skills.runtimeHint") }}</p>
      <SkillToolsConfiguration
        v-if="editor.agentCapabilities"
        :selection="editor.skillSelection"
        :catalog="editor.agentCapabilities"
        @validation="editor.runtimeSkillValidation = $event"
      />
    </template>
  </div>
</template>

<style scoped>
.caps-state { display: flex; align-items: center; gap: 12px; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.caps-state.bad { justify-content: space-between; color: var(--pg-danger-text); }
.caps-note { margin: 0 0 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.caps-note.warn { padding: 8px 12px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--el-text-color-regular); }
.caps-note.warn p { margin: 0; }
.caps-gone { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.caps-columns { display: grid; grid-template-columns: 1fr 1fr; gap: 16px; }
.caps-col { min-width: 0; }
.caps-head {
  display: flex;
  align-items: baseline;
  gap: 8px;
  margin: 0;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  font-weight: 600;
}
.caps-count { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 400; }
.caps-list { margin: 0; padding: 0; list-style: none; }
.caps-row { display: flex; align-items: center; gap: 10px; min-height: 44px; }
.caps-row + .caps-row { border-top: 1px solid var(--el-border-color-extra-light); }
.caps-row.off .caps-name { color: var(--el-text-color-secondary); }
.caps-row .el-switch { flex: none; }
/* As wide as a switch, so the names line up down the column. */
.caps-fixed { display: inline-flex; flex: none; justify-content: center; width: 36px; color: var(--el-text-color-secondary); font-size: 1rem; }
.caps-text { display: flex; flex: 1; align-items: baseline; gap: 8px; min-width: 0; }
.caps-name { flex: none; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 500; }
.caps-desc { min-width: 0; overflow: hidden; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-overflow: ellipsis; white-space: nowrap; }
/* A link under the list (board 37): flush with the rows, underlined. */
.caps-col .caps-more { height: 24px; margin-top: 6px; padding: 0; text-decoration: underline; text-underline-offset: 3px; }
.caps-empty { margin: 10px 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); }
.caps-search {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  margin: 8px 0 4px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  color: var(--el-text-color-secondary);
}
.caps-search input { flex: 1; min-width: 0; border: 0; outline: 0; background: transparent; color: var(--el-text-color-primary); font: inherit; font-size: var(--pg-font-aux); }
.caps-search:focus-within { border-color: var(--el-text-color-secondary); }
.caps-all {
  margin: 12px 0;
  padding: 8px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-lighter);
}
.caps-all-head { margin: 10px 0 4px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-weight: 600; }
.caps-tool { display: flex; align-items: center; gap: 10px; min-height: 32px; cursor: pointer; }
.caps-tool input { flex: none; width: 16px; height: 16px; margin: 0; accent-color: var(--el-text-color-primary); }
.caps-tool-name { flex: none; min-width: 120px; font-family: var(--pg-mono); font-size: var(--pg-font-note); }
.caps-tool-desc { min-width: 0; overflow: hidden; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); text-overflow: ellipsis; white-space: nowrap; }
@media (max-width: 640px) {
  .caps-columns { grid-template-columns: 1fr; }
}
</style>
