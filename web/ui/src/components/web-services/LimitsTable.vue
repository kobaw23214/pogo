<script setup lang="ts">
import { computed, nextTick, ref } from "vue";
import { usePhoneLayout } from "@/agent/phoneLayout";
import { PgButton, toast } from "@/components/base";
import { useServiceWords } from "./useServiceWords";

/**
 * What a service may use, on its 资源 page: read as a table of words, with
 * what nobody set marked 默认, and changed only after 修改 (the user's word
 * on 11-27: a running service's limits are not to be changed by a stray
 * click). 修改 turns the rows into the choices; 保存 — 保存并重启 where saving
 * restarts it, said in a line above — or 取消 turn them back. Whoever may not
 * change them sees no 修改.
 */
export interface LimitRow {
  key: string;
  label: string;
  /** What it was set to; 0 where nobody set it, which is `standard`. */
  value: number;
  standard: number;
  /** The most it may be given, where there is such a limit. */
  limit?: number;
  /** What can be chosen besides the default. */
  choices: readonly number[];
}
const props = defineProps<{
  rows: readonly LimitRow[];
  amount: (key: string, value: number) => string;
  editable: boolean;
  /** Saving restarts the service, which runs: 保存并重启, and a line that says so. */
  restarts: boolean;
  /** Something else is done to it: it cannot be saved meanwhile. */
  busy?: boolean;
  /** Saves what was changed (0 is the default again); the words of what went wrong, or "" when it was saved. */
  save: (changes: Record<string, number>) => Promise<string>;
  /** What saving told once it was saved, for a moment; "" where the page says more itself. */
  saved: () => string;
  uid: string;
}>();
/** The rows are open for changing; the table keeps this itself unless the page holds it. */
const editing = defineModel<boolean>("editing", { default: false });
const { say } = useServiceWords();
const phone = usePhoneLayout();

const edits = ref<Record<string, number>>({}), saving = ref(false), problem = ref("");
const changes = computed(() => Object.keys(edits.value).length);
const valueOf = (row: LimitRow) => edits.value[row.key] ?? row.value;
/** "1 核", or what the default comes to. */
const shown = (row: LimitRow) => row.value ? props.amount(row.key, row.value) : row.standard ? props.amount(row.key, row.standard) : say("config.standard");
const hint = (row: LimitRow) => valueOf(row) === 0 ? say("config.standard") : row.limit ? say("config.limit", { limit: props.amount(row.key, row.limit) }) : "";
function set(row: LimitRow, value: number) {
  const { [row.key]: _old, ...rest } = edits.value;
  edits.value = value === row.value ? rest : { ...rest, [row.key]: value };
}

const selects = ref<Record<string, { focus: () => void } | null>>({});
function keep(key: string, value: unknown) { selects.value[key] = value as { focus: () => void } | null; }
/** Opens the rows for changing, with focus on the first, or on the one asked for ("调高内存"). */
async function edit(key = "") {
  if (!props.editable) return;
  editing.value = true; problem.value = "";
  await nextTick();
  selects.value[key && selects.value[key] ? key : props.rows[0]?.key ?? ""]?.focus();
}
function cancel() { editing.value = false; edits.value = {}; problem.value = ""; }
async function commit() {
  if (saving.value) return;
  if (!changes.value) { cancel(); return; }
  saving.value = true; problem.value = "";
  try {
    const said = await props.save({ ...edits.value });
    if (said) { problem.value = said; return; }
    const told = props.saved();
    if (told) toast(told);
    cancel();
  } finally { saving.value = false; }
}
defineExpose({ edit, editing });
</script>

<template>
  <section class="limits" :aria-labelledby="`${uid}-limits`" data-testid="web-service-limits">
    <div class="head">
      <h4 :id="`${uid}-limits`" class="title">{{ say('resources.limits') }}</h4>
      <PgButton v-if="editable && !editing" class="change" size="sm" data-testid="web-service-limits-edit" @click="edit()">{{ say('resources.edit') }}</PgButton>
    </div>
    <table v-if="!editing" class="table" :aria-labelledby="`${uid}-limits`">
      <tbody>
        <tr v-for="row in rows" :key="row.key" :data-testid="`web-service-limit-${row.key}`">
          <th scope="row">{{ row.label }}</th>
          <td><span class="value">{{ shown(row) }}</span> <span v-if="!row.value && row.standard" class="tag">{{ say('config.standard') }}</span></td>
        </tr>
      </tbody>
    </table>
    <template v-else>
      <div v-for="row in rows" :key="row.key" class="row">
        <label class="name" :for="`${uid}-${row.key}`">{{ row.label }}</label>
        <span v-if="edits[row.key] !== undefined" class="mark">{{ say('config.notSaved') }}</span>
        <el-select :id="`${uid}-${row.key}`" :ref="(value: unknown) => keep(row.key, value)" class="choice" :model-value="valueOf(row)" :aria-label="row.label" :disabled="saving" :data-testid="`web-service-resource-${row.key}`" @update:model-value="set(row, $event)">
          <el-option :value="0" :label="row.standard ? amount(row.key, row.standard) : say('config.standard')"><span class="option"><span>{{ row.standard ? amount(row.key, row.standard) : say('config.standard') }}</span><span class="option-note">{{ say('config.standard') }}</span></span></el-option>
          <el-option v-for="value in row.choices" :key="value" :value="value" :label="amount(row.key, value)" />
        </el-select>
        <span class="hint">{{ hint(row) }}</span>
      </div>
      <p v-if="restarts" class="note">{{ say('resources.restartNote') }}</p>
      <p v-if="problem" class="problem" role="alert">{{ problem }}</p>
      <div class="acts">
        <span v-if="changes" class="count">{{ say('config.unsaved', { n: changes }, changes) }}</span>
        <!-- Standing on a phone, the likeliest on top and 取消 at the foot (66). -->
        <PgButton v-if="!phone" variant="text" :disabled="saving" data-testid="web-service-limits-cancel" @click="cancel">{{ say('cancel') }}</PgButton>
        <PgButton variant="solid" :loading="saving" :disabled="busy && !saving" data-testid="web-service-limits-save" @click="commit">{{ say(restarts ? 'config.saveAndRestart' : 'save') }}</PgButton>
        <PgButton v-if="phone" variant="text" :disabled="saving" data-testid="web-service-limits-cancel" @click="cancel">{{ say('cancel') }}</PgButton>
      </div>
    </template>
  </section>
</template>

<style scoped>
.limits { display: flex; flex-direction: column; min-width: 0; }
.head { display: flex; align-items: center; gap: 8px; min-height: 24px; }
.title { flex: 1 1 auto; min-width: 0; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.change { flex: none; }
.table { width: 100%; margin-top: 4px; border-collapse: collapse; }
.table th, .table td { height: 40px; padding: 0; border-bottom: 1px solid var(--el-border-color-extra-light); text-align: left; font-weight: 400; }
.table th { color: var(--el-text-color-regular); }
.table td { text-align: right; color: var(--el-text-color-primary); font-variant-numeric: tabular-nums; white-space: nowrap; }
.tag { margin-left: 2px; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.row { display: flex; align-items: center; gap: 8px; min-height: 40px; min-width: 0; border-bottom: 1px solid var(--el-border-color-extra-light); }
.name { flex: 1 1 auto; min-width: 0; }
.mark { flex: none; color: var(--pg-accent-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.choice { flex: none; width: 112px; }
.choice :deep(.el-select__selected-item) { color: var(--el-text-color-primary); }
.choice :deep(.el-select__wrapper) { min-height: 28px; padding: 0 10px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); border-radius: var(--pg-radius-control); }
.hint { flex: 0 0 76px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-align: right; white-space: nowrap; }
.option { display: flex; align-items: center; justify-content: space-between; gap: 16px; }
.option-note, .note { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.note { margin: 8px 0 0; }
.problem { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.acts { display: flex; align-items: center; justify-content: flex-end; gap: 8px; margin-top: 12px; }
.count { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
/* A phone (66): a row each, 修改 44 high; the buttons one under another, 48 high. */
@media (max-width: 599px) {
  .table th, .table td { height: 52px; }
  .change { height: 44px; }
  .row { min-height: 52px; }
  .choice :deep(.el-select__wrapper) { min-height: 44px; font-size: var(--pg-font-body); }
  .acts { flex-direction: column; align-items: stretch; }
  .acts > :deep(.pg-btn) { height: 48px; justify-content: center; border-radius: var(--pg-radius-card); font-size: 0.9375rem; }
  .count { text-align: center; }
}
</style>
