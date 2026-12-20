<script setup lang="ts">
import { computed, nextTick, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgIconButton, PgMenu, toast, type PgMenuEntry } from "@/components/base";
import PgField from "@/components/base/PgField.vue";
import { vTip } from "@/components/base/tip";
import { IconChevronDown, IconChevronUp, IconDots, IconPencil, IconPlus, IconWarning } from "./icons";
import { formatTokens, modelProblem } from "./modelConfig";
import { nextSort, sortModels, type ModelColumn, type ModelSort } from "./modelSort";
import type { ModelRow, ModelServiceStore, ProviderRow } from "./useModelService";

/**
 * The models of the Models page (ui-details 38): which one is used by default
 * and which one reads images, then the list as a table.
 *
 * A row is read, not edited: the name, its provider, the two limits. What can
 * be done to it — make it the default, edit it, test it, delete it — appears
 * at the right when the row is pointed at or holds keyboard focus, so a list
 * of twenty models is not twenty rows of buttons. A model that cannot be used
 * as things stand says why in that same place, all the time.
 *
 * Editing opens the row in place, like a provider's.
 *
 * Each column sorts, from its head: up, down, then the file's order again.
 */
const props = defineProps<{ store: ModelServiceStore }>();
const emit = defineEmits<{
  /** Run one of the two tests of a model, in the request dialog. */
  test: [provider: ProviderRow, model: string, mode: "vision" | "metadata"];
}>();

const { t, locale } = useI18n();
const { rows, defaultModel, visionModel, addModel, renameModel, removeModel } = props.store;

const namedModels = computed(() => [...new Set(rows.models.map((m) => m.id.trim()).filter(Boolean))]);
const providerOptions = computed(() => [...new Set(rows.providers.map((p) => p.name.trim()).filter(Boolean))]);

/** The row open for editing, by identity; one at a time. */
const editing = ref<number | null>(null);
const table = ref<HTMLElement | null>(null);

// ── the order ──
const COLUMNS: readonly { key: ModelColumn; label: string; cell: string }[] = [
  { key: "name", label: "colName", cell: "models__name" },
  { key: "provider", label: "colProvider", cell: "models__provider" },
  { key: "context", label: "colContext", cell: "models__num" },
  { key: "output", label: "colOutput", cell: "models__num" },
];
const sort = ref<ModelSort | null>(null);
const collator = computed(() => new Intl.Collator(locale.value, { numeric: true, sensitivity: "base" }));
/** The row open for editing as it was when its form opened, which is what it
 *  is sorted by until the form closes. */
const held = ref<ModelRow | null>(null);
const shown = computed(() => sortModels(rows.models, sort.value, collator.value.compare, held.value));

function directionOf(column: ModelColumn): "none" | ModelSort["direction"] {
  return sort.value?.column === column ? sort.value.direction : "none";
}
function ariaSort(column: ModelColumn): "none" | "ascending" | "descending" {
  const direction = directionOf(column);
  return direction === "none" ? "none" : direction === "asc" ? "ascending" : "descending";
}

function nameOf(m: ModelRow): string {
  return m.id.trim() || t("modelSettings.newModel");
}

function isDefault(m: ModelRow): boolean {
  return !!m.id.trim() && m.id === defaultModel.value;
}

function problemOf(m: ModelRow): string {
  if (!m.id.trim() || !m.provider) return ""; // still being filled in
  const problem = modelProblem(m, rows.providers);
  if (problem === "placeholder") return t("modelSettings.unusablePlaceholder");
  if (problem === "noKey") return t("modelSettings.unusableNoKey");
  if (problem === "noProvider") return t("modelSettings.unusableNoProvider");
  return "";
}

function providerOf(m: ModelRow): ProviderRow | undefined {
  return rows.providers.find((p) => p.name.trim() === m.provider);
}

async function focusEditor() {
  await nextTick();
  table.value?.querySelector<HTMLInputElement>(".models__edit input")?.focus();
}

/** Opens a row's form, or with null closes the open one. A row just added has
 *  nothing to be sorted by yet, its provider filled in for it included: it is
 *  the last until its form closes. */
function edit(m: ModelRow | null, added = false) {
  editing.value = m?.uid ?? null;
  held.value = m && { ...m, ...(added ? { provider: "" } : {}) };
  if (m) void focusEditor();
}

function toggleEdit(m: ModelRow) {
  edit(editing.value === m.uid ? null : m);
}

function add() {
  edit(addModel(), true);
}

function menuFor(m: ModelRow): PgMenuEntry[] {
  const testable = !!m.id.trim() && !!providerOf(m);
  return [
    { key: "vision", label: t("modelSettings.menuVision"), disabled: !testable },
    { key: "metadata", label: t("modelSettings.menuInfo"), disabled: !testable },
    { separator: true },
    { key: "remove", label: t("modelSettings.menuRemove"), danger: true },
  ];
}

function onMenu(m: ModelRow, key: string) {
  if (key === "remove") {
    if (editing.value === m.uid) edit(null);
    const users = removeModel(m).map((row) => row.id.trim());
    if (users.length) {
      const list = new Intl.ListFormat(locale.value, { type: "conjunction" }).format(users);
      toast(t("modelSettings.removedRefs", { users: list, model: m.id.trim() }, users.length));
    }
    return;
  }
  const provider = providerOf(m);
  if (provider && (key === "vision" || key === "metadata")) emit("test", provider, m.id.trim(), key);
}

/** A whole number of tokens from what was typed, or nothing. */
function toCount(text: string): number | undefined {
  const n = Number.parseInt(text.replace(/[^\d]/g, ""), 10);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

// The tri-state of "sees images" as a choice of three.
function visionChoice(m: ModelRow): "auto" | "yes" | "no" {
  return m.vision === undefined ? "auto" : m.vision ? "yes" : "no";
}
function setVision(m: ModelRow, choice: string) {
  m.vision = choice === "auto" ? undefined : choice === "yes";
}
</script>

<template>
  <section class="cfg-panel" data-anchor="models" :aria-label="t('modelSettings.models')">
    <div class="cfg-grid models__choices pg-form">
      <PgField :label="t('modelSettings.defaultModel')" :hint="t('modelSettings.defaultModelHint')">
        <template #default="{ id, describedby }">
          <el-select :id="id" v-model="defaultModel" :empty-values="[null, undefined]" :aria-describedby="describedby">
            <el-option value="" :label="t('modelSettings.defaultFirst')" />
            <el-option v-for="model in namedModels" :key="model" :value="model" :label="model" />
          </el-select>
        </template>
      </PgField>
      <PgField :label="t('modelSettings.visionModel')" :hint="t('modelSettings.visionModelHint')">
        <template #default="{ id, describedby }">
          <el-select :id="id" v-model="visionModel" :empty-values="[null, undefined]" :aria-describedby="describedby">
            <el-option value="" :label="t('modelSettings.visionNone')" />
            <el-option v-for="model in namedModels" :key="model" :value="model" :label="model" />
          </el-select>
        </template>
      </PgField>
    </div>

    <div class="cfg-panel__head is-sub">
      <h2 class="cfg-panel__title">{{ t("modelSettings.models") }}</h2>
      <span class="cfg-panel__count">{{ t("modelSettings.countOf", { n: rows.models.length }) }}</span>
      <span class="cfg-space" />
      <PgButton @click="add"><template #icon><IconPlus /></template>{{ t("modelSettings.addModel") }}</PgButton>
    </div>

    <p v-if="!rows.models.length" class="models__empty">{{ t("modelSettings.emptyModels") }}</p>
    <div v-else ref="table" class="models" role="table" :aria-label="t('modelSettings.models')">
      <div class="models__head" role="row">
        <span v-for="column in COLUMNS" :key="column.key" :class="column.cell" role="columnheader" :aria-sort="ariaSort(column.key)">
          <button type="button" class="models__sort" :class="{ 'is-on': directionOf(column.key) !== 'none' }" @click="sort = nextSort(sort, column.key)">
            <span>{{ t(`modelSettings.${column.label}`) }}</span>
            <component :is="directionOf(column.key) === 'desc' ? IconChevronDown : IconChevronUp" :size="12" class="models__sort-mark" />
          </button>
        </span>
        <span class="models__actions" role="columnheader"><span class="models__sr">{{ t("modelSettings.colActions") }}</span></span>
      </div>
      <template v-for="m in shown" :key="m.uid">
        <div class="models__row" role="row" :class="{ 'is-off': !!problemOf(m), 'is-editing': editing === m.uid }">
          <span class="models__name" role="cell">
            <span class="models__id" :class="{ 'is-blank': !m.id.trim() }">{{ nameOf(m) }}</span>
            <span v-if="isDefault(m)" class="models__tag">{{ t("modelSettings.tagDefault") }}</span>
          </span>
          <span class="models__provider" role="cell">{{ m.provider }}</span>
          <span class="models__num" role="cell">{{ formatTokens(m.contextWindow) || "—" }}</span>
          <span class="models__num" role="cell">{{ formatTokens(m.maxTokens) || "—" }}</span>
          <span class="models__actions" role="cell">
            <span v-if="problemOf(m)" v-tip="problemOf(m)" class="models__problem"><IconWarning /><span class="models__problem-text">{{ problemOf(m) }}</span></span>
            <span class="models__tools">
              <button v-if="!isDefault(m) && !problemOf(m) && m.id.trim()" type="button" class="cfg-link" @click="defaultModel = m.id">
                {{ t("modelSettings.setDefault") }}
              </button>
              <PgIconButton
                :size="28"
                :label="t('modelSettings.editModel', { name: nameOf(m) })"
                :active="editing === m.uid"
                :aria-expanded="editing === m.uid"
                @click="toggleEdit(m)"
              ><IconPencil /></PgIconButton>
              <PgMenu :items="menuFor(m)" placement="bottom-end" @select="(key) => onMenu(m, key)">
                <template #trigger="{ props: trigger }">
                  <PgIconButton v-bind="trigger" :size="28" :label="t('modelSettings.moreFor', { name: nameOf(m) })"><IconDots /></PgIconButton>
                </template>
              </PgMenu>
            </span>
          </span>
        </div>
        <div v-if="editing === m.uid" class="models__edit-row" role="row">
          <div class="cfg-body pg-form models__edit" role="cell">
            <div class="cfg-grid">
              <PgField :label="t('modelSettings.modelId')" :hint="t('modelSettings.modelIdHint')">
                <template #default="{ id, describedby }">
                  <el-input
                    :id="id"
                    class="is-code"
                    :model-value="m.id"
                    :aria-describedby="describedby"
                    placeholder="glm-5.3"
                    spellcheck="false"
                    autocapitalize="off"
                    @update:model-value="renameModel(m, $event)"
                  />
                </template>
              </PgField>
              <PgField :label="t('modelSettings.modelProvider')" :hint="t('modelSettings.modelProviderHint')">
                <template #default="{ id, describedby }">
                  <el-select :id="id" v-model="m.provider" :aria-describedby="describedby">
                    <el-option v-for="name in providerOptions" :key="name" :value="name" :label="name" />
                  </el-select>
                </template>
              </PgField>
            </div>
            <div class="cfg-grid">
              <PgField :label="t('modelSettings.contextWindow')" :hint="t('modelSettings.contextWindowHint')">
                <template #default="{ id, describedby }">
                  <el-input
                    :id="id"
                    :model-value="m.contextWindow === undefined ? '' : String(m.contextWindow)"
                    :aria-describedby="describedby"
                    inputmode="numeric"
                    placeholder="200000"
                    @update:model-value="m.contextWindow = toCount($event)"
                  />
                </template>
              </PgField>
              <PgField :label="t('modelSettings.maxTokens')" :hint="t('modelSettings.maxTokensHint')">
                <template #default="{ id, describedby }">
                  <el-input
                    :id="id"
                    :model-value="m.maxTokens === undefined ? '' : String(m.maxTokens)"
                    :aria-describedby="describedby"
                    inputmode="numeric"
                    placeholder="8192"
                    @update:model-value="m.maxTokens = toCount($event)"
                  />
                </template>
              </PgField>
            </div>
            <div class="cfg-grid">
              <PgField :label="t('modelSettings.vision')" :hint="t('modelSettings.visionHint')">
                <template #default="{ id, describedby }">
                  <el-select :id="id" :model-value="visionChoice(m)" :aria-describedby="describedby" @update:model-value="setVision(m, $event)">
                    <el-option value="auto" :label="t('modelSettings.visionAuto')" />
                    <el-option value="yes" :label="t('modelSettings.visionYes')" />
                    <el-option value="no" :label="t('modelSettings.visionNo')" />
                  </el-select>
                </template>
              </PgField>
              <div class="models__done">
                <PgButton @click="edit(null)">{{ t("modelSettings.done") }}</PgButton>
              </div>
            </div>
          </div>
        </div>
      </template>
    </div>
  </section>
</template>

<style scoped>
.models__choices {
  padding: 16px 20px;
}

.models__empty {
  margin: 0;
  padding: 16px 20px 20px;
  border-top: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-regular);
}

.models__head,
.models__row {
  display: flex;
  align-items: center;
  padding: 0 20px;
  border-top: 1px solid var(--el-border-color-extra-light);
}

.models__head {
  min-height: 32px;
  background: var(--el-fill-color-extra-light);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

/* A column's head sorts by it. The arrow keeps its place: it says which way
   once the column is sorted, and under the pointer which way it would be. */
.models__sort {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  min-height: 24px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: inherit;
  font: inherit;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--pg-dur-fast) var(--pg-ease);
}

.models__sort:hover,
.models__sort.is-on {
  color: var(--el-text-color-primary);
  transition-duration: 0s;
}

.models__sort-mark {
  flex: none;
  opacity: 0;
  transition: opacity var(--pg-dur-fast) var(--pg-ease);
}

.models__sort:hover .models__sort-mark,
.models__sort:focus-visible .models__sort-mark {
  opacity: 0.6;
  transition-duration: 0s;
}

.models__sort.is-on .models__sort-mark {
  opacity: 1;
}

/* The head's provider cell holds a button, whose focus ring needs the room. */
.models__head .models__provider {
  overflow: visible;
}

.models__row {
  min-height: 48px;
  color: var(--el-text-color-regular);
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}

.models__row:hover,
.models__row.is-editing {
  background: var(--el-fill-color-lighter);
  transition-duration: 0s;
}

.models__name {
  flex: 1 1 0;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
}

.models__id {
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-primary);
  font-weight: 500;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.models__id.is-blank {
  color: var(--el-text-color-secondary);
  font-weight: 400;
}

.models__tag {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 500;
  line-height: var(--pg-line-note);
}

.models__provider {
  flex: 0 0 150px;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The same width in the head as in the rows, however long the head's word is. */
.models__num {
  flex: 0 0 90px;
  min-width: 0;
}

/* One width for every row, or the columns to its left would not line up. */
.models__actions {
  flex: 0 0 248px;
  min-width: 0;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

/* A model that cannot be used is quieter, and says why where its actions are. */
.models__row.is-off .models__id,
.models__row.is-off {
  color: var(--el-text-color-secondary);
}

.models__problem {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  color: var(--pg-warning-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.models__problem > svg {
  flex: none;
}

/* A longer language runs out of column; the whole sentence is in the tip. */
.models__problem-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The actions wait until the row is pointed at or holds focus. They stay in
   the tab order while hidden; arriving at one by keyboard reveals the group,
   so focus never rests on something that cannot be seen. */
.models__tools {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  opacity: 0;
  transition: opacity var(--pg-dur-fast) var(--pg-ease);
}

.models__row:hover .models__tools,
.models__row:focus-within .models__tools,
.models__row.is-editing .models__tools,
.models__tools:has([aria-expanded="true"]) {
  opacity: 1;
  transition-duration: 0s;
}

/* Nothing to point with: the actions are simply there, and so are the marks of
   the columns that can be sorted. */
@media (hover: none) {
  .models__tools {
    opacity: 1;
  }

  .models__sort:not(.is-on) .models__sort-mark {
    opacity: 0.5;
  }
}

.models__edit-row {
  display: block;
}

.models__edit {
  padding-left: 20px;
}

.models__done {
  display: flex;
  align-items: flex-end;
  justify-content: flex-end;
}

.models__sr {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}

@media (max-width: 860px) {
  .models__num,
  .models__head .models__provider,
  .models__provider {
    display: none;
  }

  .models__actions {
    flex-basis: auto;
  }
}
</style>
