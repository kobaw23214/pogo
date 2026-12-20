<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { Plus } from "@/components/icons/lineIcons";
import { PgButton } from "@/components/base";
import { skillAbout, skillDisplayName, skillOrigin, skillWhenUsed } from "@/agent/skillDisplay";
import type { SkillToolLine } from "@/agent/skillTools";
import type { PlatformAgent, PlatformSkill } from "@/agent/platformTypes";
import SkillAddMenu from "./SkillAddMenu.vue";
import SkillIcon from "./SkillIcon.vue";

/**
 * The top of a skill's detail (ui-details 39): what it can do and when it is
 * used, first; then its tools, each as the thing it does with a mark for
 * whether it only reads; then the Agents it is in. The internal name and the
 * parameters are there for whoever asks ("show parameters"); the full
 * instructions follow below this, in the page that holds it.
 */
const props = defineProps<{
  skill: PlatformSkill;
  tools: SkillToolLine[];
  usedBy: readonly PlatformAgent[];
  /** The Agents it could still be added to; absent when it cannot be added. */
  candidates?: readonly PlatformAgent[];
  canRemove?: boolean;
}>();
const emit = defineEmits<{ create: []; addTo: [agent: PlatformAgent]; openAgent: [agent: PlatformAgent]; remove: [] }>();
const { t } = useI18n();

const SHOWN = 4;
const allTools = ref(false);
const params = ref(false);
const name = computed(() => skillDisplayName(props.skill));
const whenUsed = computed(() => skillWhenUsed(props.skill));
const shown = computed(() => (allTools.value || params.value ? props.tools : props.tools.slice(0, SHOWN)));
</script>

<template>
  <div class="sd">
    <header class="sd-head">
      <SkillIcon :name="skill.name" :builtin="!!skill.builtin" :size="36" />
      <div class="sd-title">
        <h2>{{ name }}</h2>
        <span class="sd-meta">
          {{ t(`skillLibrary.origin.${skillOrigin(skill)}`) }}
          <template v-if="skill.package"> · {{ t("skillLibrary.detail.version", { version: skill.package.version }) }}</template>
        </span>
      </div>
      <div class="sd-actions">
        <SkillAddMenu v-if="candidates" :skill-name="name" :agents="candidates" @create="emit('create')" @add-to="emit('addTo', $event)">
          <template #default="{ trigger }"><PgButton v-bind="trigger" variant="solid">{{ t("skillLibrary.add.button") }}</PgButton></template>
        </SkillAddMenu>
        <PgButton v-if="canRemove" danger @click="emit('remove')">{{ t("skillLibrary.detail.remove") }}</PgButton>
      </div>
    </header>

    <section class="sd-part" :aria-label="t('skillLibrary.detail.about')">
      <p class="sd-about">{{ skillAbout(skill) }}</p>
      <p v-if="whenUsed" class="sd-when"><span class="sd-label">{{ t("skillLibrary.detail.whenUsed") }}</span>{{ whenUsed }}</p>
    </section>

    <slot name="notice" />

    <section class="sd-part" aria-labelledby="sd-tools-title">
      <div class="sd-tools-head">
        <h3 id="sd-tools-title">{{ t("skillLibrary.detail.tools", { count: tools.length }, tools.length) }}</h3>
        <PgButton variant="text" size="sm" class="sd-link" :aria-expanded="params" @click="params = !params">
          {{ params ? t("skillLibrary.detail.hideParams") : t("skillLibrary.detail.showParams") }}
        </PgButton>
      </div>
      <p v-if="params" class="sd-internal"><code>{{ skill.name }}</code></p>
      <p v-if="!tools.length" class="sd-none">{{ t("skillLibrary.detail.noTools") }}</p>
      <ul v-else class="sd-tools">
        <li v-for="tool in shown" :key="tool.name" class="sd-tool">
          <div class="sd-tool-line">
            <span class="sd-does">{{ tool.does }}</span>
            <span class="sd-tag" :class="tool.kind">{{ t(`skillLibrary.tags.${tool.kind}`) }}</span>
          </div>
          <div v-if="params" class="sd-params">
            <code class="sd-tool-name">{{ tool.name }}</code>
            <table v-if="tool.params.length">
              <thead><tr><th>{{ t("skillLibrary.detail.paramName") }}</th><th>{{ t("skillLibrary.detail.paramType") }}</th><th /></tr></thead>
              <tbody>
                <tr v-for="param in tool.params" :key="param.name">
                  <td><code>{{ param.name }}</code><span v-if="param.required" class="sd-required">{{ t("skillLibrary.detail.paramRequired") }}</span></td>
                  <td><code>{{ param.type }}</code></td>
                  <td>{{ param.description }}</td>
                </tr>
              </tbody>
            </table>
            <p v-else class="sd-none">{{ t("skillLibrary.detail.noParams") }}</p>
          </div>
        </li>
      </ul>
      <PgButton v-if="!params && tools.length > SHOWN" variant="text" size="sm" class="sd-link" :aria-expanded="allTools" @click="allTools = !allTools">
        {{ allTools ? t("skillLibrary.detail.fewerTools") : t("skillLibrary.detail.moreTools", { count: tools.length - SHOWN }, tools.length - SHOWN) }}
      </PgButton>
    </section>

    <section class="sd-used" :aria-label="t('skillLibrary.detail.usedIn')">
      <span class="sd-label">{{ t("skillLibrary.detail.usedIn") }}</span>
      <span v-if="!usedBy.length" class="sd-none">{{ t("skillLibrary.detail.usedNone") }}</span>
      <button v-for="agent in usedBy" :key="agent.id" type="button" class="sd-chip" @click="emit('openAgent', agent)">{{ agent.name }}</button>
      <SkillAddMenu v-if="candidates?.length" :skill-name="name" :agents="candidates" @create="emit('create')" @add-to="emit('addTo', $event)">
        <template #default="{ trigger }">
          <PgButton v-bind="trigger" variant="text" size="sm"><el-icon aria-hidden="true"><Plus /></el-icon>{{ t("skillLibrary.detail.addAgent") }}</PgButton>
        </template>
      </SkillAddMenu>
    </section>
  </div>
</template>

<style scoped>
.sd { max-width: 760px; color: var(--el-text-color-primary); font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); }
/* Board 39: a 36 tile, the name at 16/24 and where it comes from beside it. */
.sd-head { display: flex; align-items: center; gap: 12px; }
.sd-title { display: flex; flex: 1; flex-wrap: wrap; align-items: center; gap: 0 12px; min-width: 0; }
.sd-title h2 { margin: 0; font-size: var(--pg-font-body); line-height: 1.5rem; font-weight: 600; overflow-wrap: anywhere; }
.sd-meta { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sd-internal { margin: 8px 0 0; color: var(--el-text-color-secondary); font-family: var(--pg-mono); font-size: var(--pg-font-note); }
.sd-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
.sd-part { margin-top: 12px; }
.sd-part[aria-labelledby] { margin-top: 16px; }
.sd-about { margin: 0; color: var(--el-text-color-regular); }
.sd-when { display: flex; gap: 12px; margin: 12px 0 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.sd-label { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.sd-tools-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.sd-tools-head h3 { margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
/* Links, not buttons: no padding, so they sit flush with the text they belong to. */
.sd-part .sd-link { height: 28px; padding: 0; border: 0; text-decoration: underline; text-underline-offset: 3px; }
.sd-tools-head .sd-link { height: 22px; }
/* A tool is one 36 row under a hairline. */
.sd-tools { margin: 6px 0 0; padding: 0; list-style: none; }
.sd-tool { border-top: 1px solid var(--el-border-color-extra-light); }
.sd-tool-line { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 35px; }
.sd-does { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sd-tag { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sd-tag.changes, .sd-tag.runsCode { background: var(--el-color-warning-light-9); color: var(--pg-warning-text); }
.sd-params { margin: 0 0 8px; }
.sd-tool-name { font-family: var(--pg-mono); font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.sd-params table { width: 100%; margin-top: 4px; border-collapse: collapse; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sd-params th { padding: 4px 8px 4px 0; color: var(--el-text-color-secondary); font-weight: 500; text-align: left; }
.sd-params td { padding: 4px 8px 4px 0; vertical-align: top; color: var(--el-text-color-regular); }
.sd-params td code { font-family: var(--pg-mono); }
.sd-required { margin-left: 6px; color: var(--pg-warning-text); }
.sd-none { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); }
.sd-used { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 12px; padding-top: 8px; border-top: 1px solid var(--el-border-color-lighter); }
.sd-used :deep(.pg-btn--text) { gap: 4px; padding: 0 7px; }
.sd-used :deep(.pg-btn--text .el-icon) { font-size: 0.875rem; }
.sd-used .sd-none { margin: 0; }
.sd-chip {
  height: 28px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  cursor: pointer;
}
.sd-chip:hover { background: var(--el-fill-color); }
@media (max-width: 600px) {
  .sd-head { flex-wrap: wrap; }
  .sd-actions { width: 100%; justify-content: flex-start; }
}
</style>
