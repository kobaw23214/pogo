<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import type { ToolCatalogEntry } from "@/api/types";
import HiText from "./HiText.vue";

// One declared tool: the card both views of the skills panel share. `showSkill`
// adds the origin badge, which the by-tool view needs and the by-skill view
// would repeat once per row. `q` is the panel's live filter: its literal run
// is highlighted in the name, title, description and origin.
//
// The badges are the gate's vocabulary, not decoration: 只读 says the call
// skips review, 破坏性 says it always asks, 仅目录 says the model cannot call
// it at all (the skill's docs teach it; the model reaches it through bash).
const props = defineProps<{ tool: ToolCatalogEntry; showSkill?: boolean; q?: string; catalog?: boolean }>();

const { t } = useI18n();

const expanded = ref(false);
const tableId = useId();
const params = computed(() => {
  const p = props.tool.input_schema?.properties ?? {};
  const required = new Set(Array.isArray(props.tool.input_schema?.required) ? props.tool.input_schema.required : []);
  return Object.entries(p).map(([name, spec]) => ({
    name,
    type: Array.isArray(spec?.type) ? spec.type.join(" | ") : spec?.type ?? "any",
    required: required.has(name),
    enum: Array.isArray(spec?.enum) ? spec.enum : [],
    desc: spec?.description ?? "",
  }));
});

const hasParams = computed(() => params.value.length > 0);
</script>

<template>
  <div class="tool-card" :class="{ 'catalog-card': catalog }">
    <div class="tool-head">
      <span class="tool-name"><HiText :text="catalog ? tool.name : tool.wire_name" :q="q" /></span>
      <span v-if="showSkill && tool.skill" class="tag skill-tag" v-tip="t('skillsPanel.fromSkill', { skill: tool.skill })">
        <HiText :text="tool.skill" :q="q" />
      </span>
      <span v-if="tool.read_only" class="tag ok">{{ t("skillsPanel.readOnly") }}</span>
      <span v-if="tool.destructive" class="tag danger">{{ t("skillsPanel.destructive") }}</span>
      <!-- Only the manifest half knows registration; an MCP tool (no field) is
           callable through its connection, never "catalog only". -->
      <span v-if="tool.registered === false" class="tag">{{ t("skillsPanel.catalogOnly") }}</span>
    </div>
    <div v-if="tool.title" class="tool-title"><HiText :text="tool.title" :q="q" /></div>
    <div class="tool-desc"><HiText :text="tool.description" :q="q" /></div>
    <!-- The parameter table reads from the schema the way the model sees it:
         name, type, required. Enum values are spelled out rather than hinted
         at, because a closed set is exactly the thing worth seeing whole. -->
    <template v-if="catalog">
      <div class="tool-meta">
        <button v-if="hasParams" type="button" :aria-expanded="expanded" :aria-controls="tableId" @click="expanded = !expanded">
          <span aria-hidden="true" class="caret">›</span>{{ t("mcpTools.params", { n: params.length }) }}
        </button>
        <code v-if="tool.wire_name && tool.wire_name !== tool.name">{{ tool.wire_name }}</code>
      </div>
    </template>
    <table v-if="hasParams" v-show="!catalog || expanded" :id="tableId" class="params">
      <thead>
        <tr>
          <th>{{ t("skillsPanel.param") }}</th>
          <th>{{ t("skillsPanel.type") }}</th>
          <th>{{ t("skillsPanel.options") }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="p in params" :key="p.name">
          <td>
            <span class="p-name"><HiText :text="p.name" :q="q" /></span>
            <span v-if="p.required" class="req" :aria-label="t('skillsPanel.required')" v-tip="t('skillsPanel.required')">*</span>
          </td>
          <td>{{ p.type }}</td>
          <td>
            <span v-if="p.enum.length" class="enums">{{ p.enum.join(" · ") }}</span>
            <span v-else-if="p.desc" class="p-desc">{{ p.desc }}</span>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped lang="scss">
.tool-card {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 9px 11px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
}

.tool-head {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  min-width: 0;
}

.tool-name {
  font-size: var(--pg-font-aux);
  font-weight: 600;
  font-family: var(--el-font-family-mono, ui-monospace, monospace);
  color: var(--el-text-color-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tool-title {
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
}

.tool-desc {
  font-size: 0.75rem;
  color: var(--el-text-color-regular);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.tag {
  flex: 0 0 auto;
  padding: 0 6px;
  border-radius: 4px;
  background: var(--el-fill-color-dark);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);

  &.ok {
    background: var(--el-color-success-light-9);
    color: var(--pg-success-text);
  }

  &.danger {
    background: var(--el-color-danger-light-9);
    color: var(--pg-danger-text);
  }
}

.params {
  margin-top: 4px;
  border-collapse: collapse;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-regular);

  th {
    text-align: left;
    font-weight: 500;
    color: var(--el-text-color-secondary);
    padding: 2px 10px 2px 0;
  }

  td {
    padding: 2px 10px 2px 0;
    vertical-align: top;
  }

  .p-name {
    font-family: var(--el-font-family-mono, ui-monospace, monospace);
  }

  .req {
    color: var(--pg-danger-text);
    margin-left: 2px;
  }

  .enums {
    font-family: var(--el-font-family-mono, ui-monospace, monospace);
    font-size: var(--pg-font-note);
  }

  .p-desc {
    color: var(--el-text-color-secondary);
    font-size: var(--pg-font-note);
  }
}

.catalog-card {
  min-width: 0;
  padding: 12px 14px;
  gap: 6px;
  overflow-wrap: anywhere;
  user-select: text;
  .tool-name { font-size: var(--pg-font-ui); white-space: normal; }
  .tool-desc { display: block; font-size: var(--pg-font-aux); white-space: pre-wrap; }
  .params { width: 100%; table-layout: fixed; border-top: 1px solid var(--el-border-color-lighter); }
  .params th:first-child { width: 31%; }
  .params th:nth-child(2) { width: 20%; }
  .params td, .params th { padding-block: 6px; }
}
.tool-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 12px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  &:empty { display: none; }
  code { font-family: var(--pg-mono); }
  button {
    display: inline-flex; align-items: center; gap: 5px;
    padding: 2px 0; border: 0; background: none; font: inherit;
    color: var(--pg-accent-text); cursor: pointer;
  }
  button:hover { text-decoration: underline; }
  .caret { font-size: var(--pg-font-ui); }
  button[aria-expanded="true"] .caret { transform: rotate(90deg); }
}
</style>
