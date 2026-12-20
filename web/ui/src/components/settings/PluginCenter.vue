<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { pluginRequest } from "@/api/client";
import { saveBlob } from "@/api/webUnits";
import { useFileDropZone } from "@/agent/fileDropZone";
import { formatSize } from "@/agent/fileRows";
import { confirmAction, PgBreathingDot, PgButton, PgEmpty, PgField, toast } from "@/components/base";
import { Archive, Download, Package, Upload } from "@/components/icons/lineIcons";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import { IconPlus } from "./icons";
import PluginDependencyList from "./PluginDependencyList.vue";
import PluginDependencyManager from "./PluginDependencyManager.vue";
import PluginRegistry from "./PluginRegistry.vue";
import { exportName, installPlan, preferredRegistry, saveRegistry, zipBlob, type ZipInspection } from "./pluginDependencies";
import "./configPanels.scss";
import {
  configuration, installSpec, newDraft, suggestedHosts, zipAllowed, zipData,
  type PluginDraft, type PluginInfo, type PluginState,
} from "./pluginSettings";

const { t, locale } = useI18n();
const state = shallowRef<PluginState>();
const busy = ref(false);
const error = ref("");
const formId = useId();
const dialog = ref(false);
const target = shallowRef<PluginInfo>();
const draft = ref<PluginDraft>();
const zipInput = ref<HTMLInputElement>();
const zip = shallowRef<File | null>(null);
const manager = ref(false);
const registry = ref(preferredRegistry());
watch(registry, saveRegistry);
const exporting = ref("");
const checking = ref(false);
const approved = ref(false);
const inspection = shallowRef<ZipInspection>();
const plan = computed(() => inspection.value && installPlan(inspection.value, registry.value, approved.value));
let check: AbortController | undefined;
let inspectedZip = "";
const { over, onEnter, onOver, onLeave, reset } = useFileDropZone(() => !busy.value);
const action = computed(() => draft.value ? t("common.save") : target.value ? t("pluginCenter.update") : t("pluginCenter.install"));
const agents = computed(() => new Map(state.value?.agents?.map(agent => [agent.id, agent.name])));
const video = computed(() => target.value?.id === "dsh-video-lens" || target.value?.source === "video");
const suggestions = computed(() => target.value && draft.value ? suggestedHosts(target.value, draft.value) : []);

function clearZip() {
  check?.abort();
  checking.value = false;
  inspection.value = undefined;
  approved.value = false;
  inspectedZip = "";
  zip.value = null;
}

async function selectZip(files?: FileList | null) {
  if (busy.value) return;
  clearZip();
  const file = files?.length === 1 ? files[0] : null;
  if (!file || !zipAllowed(file)) {
    error.value = t("pluginCenter.zipBad");
    return;
  }
  error.value = "";
  zip.value = file;
  checking.value = true;
  check = new AbortController();
  const { signal } = check;
  try {
    const data = await zipData(file);
    if (signal.aborted) return;
    const info = await pluginRequest<ZipInspection>("inspect", installSpec(data), signal);
    if (signal.aborted) return;
    if (target.value && info.id !== target.value.id) {
      error.value = t("pluginCenter.wrongPlugin", { id: target.value.id });
      return;
    }
    // Submit exactly the bytes reviewed, even if the original file changes.
    inspectedZip = data;
    inspection.value = info;
  } catch (err) {
    if (!signal.aborted) error.value = err instanceof Error ? err.message : String(err);
  } finally {
    if (!signal.aborted) checking.value = false;
  }
}

function picked(event: Event) {
  const input = event.target as HTMLInputElement;
  if (input.files?.length) selectZip(input.files);
  input.value = "";
}

function dropped(event: DragEvent) {
  reset();
  const transfer = event.dataTransfer;
  if (!transfer?.files.length) return;
  const folder = Array.from(transfer.items).some(item => item.webkitGetAsEntry?.()?.isDirectory);
  selectZip(folder ? null : transfer.files);
}

async function load() {
  busy.value = true;
  error.value = "";
  try {
    state.value = await pluginRequest<PluginState>();
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err);
  } finally {
    busy.value = false;
  }
}

function open(plugin?: PluginInfo, edit = false) {
  error.value = "";
  target.value = plugin;
  draft.value = plugin && edit ? newDraft(plugin) : undefined;
  if (draft.value) draft.value.agents = draft.value.agents.filter(id => agents.value.has(id));
  reset();
  clearZip();
  dialog.value = true;
}

function close() {
  dialog.value = false;
  draft.value = undefined;
  target.value = undefined;
  reset();
  clearZip();
  error.value = "";
}

async function write(send: () => Promise<unknown>) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    await send();
    close();
    await load();
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err);
  } finally {
    busy.value = false;
  }
}

async function submit() {
  const plugin = target.value;
  const edit = draft.value;
  if (edit && plugin) {
    await write(() => pluginRequest("configure", configuration(plugin, edit)));
    return;
  }
  const current = plan.value;
  if (!inspectedZip || !current || current.blocked) return;
  await write(async () => {
    await pluginRequest("install", { ...installSpec(inspectedZip, plugin), ...current.options });
    toast(t("pluginCenter.installed"));
  });
}

async function exportZip(plugin: PluginInfo) {
  if (busy.value) return;
  busy.value = true;
  exporting.value = plugin.id;
  error.value = "";
  try {
    const result = await pluginRequest<{ zip: string }>("export", { id: plugin.id, revision: plugin.revision });
    saveBlob(zipBlob(result.zip), exportName(plugin));
    toast(t("pluginCenter.exportHint"));
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err);
  } finally {
    busy.value = false;
    exporting.value = "";
  }
}

async function remove(plugin: PluginInfo) {
  if (await confirmAction({
    title: t("pluginCenter.removeTitle", { name: plugin.id }), body: t("pluginCenter.removeBody"),
    confirm: t("pluginCenter.remove"), cancel: t("common.cancel"), danger: true,
  })) await write(() => pluginRequest("remove", { id: plugin.id, revision: plugin.revision }));
}

onMounted(load);
onUnmounted(clearZip);
</script>

<template>
  <div class="cfg-page plugins" data-testid="plugin-center">
    <p v-if="error && !dialog" class="problem" role="alert">{{ error }}</p>
    <StudioEntrySkeleton v-if="!state && !error" area="form" />
    <PgButton v-else-if="!state" @click="load">{{ t("common.retry") }}</PgButton>
    <template v-else>
      <section class="cfg-panel">
        <div class="cfg-panel__head">
          <h2 class="cfg-panel__title">{{ t("pluginCenter.list") }}</h2>
          <span class="cfg-status" :class="state.available ? 'is-ok' : 'is-warn'">
            <span class="cfg-dot" />
            {{ state.available ? t("pluginCenter.ready") : t("pluginCenter.offline") }}
            {{ state.version }}
          </span>
          <span class="cfg-space" />
          <PgButton size="sm" variant="text" :loading="busy && !exporting" :disabled="!!exporting" @click="load">{{ t("pluginCenter.refresh") }}</PgButton>
          <PgButton size="sm" :disabled="!state.available || busy" data-testid="plugin-dependencies" @click="manager = true">
            <template #icon><Package /></template>{{ t("pluginCenter.dependencies") }}
          </PgButton>
          <PgButton size="sm" :disabled="!state.available || busy" data-testid="plugin-install" @click="open()">
            <template #icon><IconPlus /></template>{{ t("pluginCenter.install") }}
          </PgButton>
        </div>
        <div v-if="!state.available" class="cfg-row offline">
          <p>{{ t("pluginCenter.offlineHelp") }}</p>
          <span v-if="state.error" class="muted">{{ state.error }}</span>
        </div>
        <PgEmpty v-else-if="!state.plugins?.length" :level="3" :title="t('pluginCenter.empty')" :body="t('pluginCenter.scope')" />
        <div v-for="plugin in state.plugins" :key="plugin.id" class="cfg-row plugin">
          <div class="main">
            <div class="row">
              <strong>{{ plugin.id }}</strong>
              <span class="muted">{{ plugin.version }}</span>
              <span class="cfg-status" :class="{ 'is-ok': plugin.enabled }">
                <span class="cfg-dot" />{{ plugin.enabled ? t("pluginCenter.enabled") : t("mcpSettings.stateOff") }}
              </span>
            </div>
            <p class="muted">{{ t("pluginCenter.access", { n: plugin.agent_ids?.length ?? 0, count: plugin.tools?.length ?? 0 }) }}</p>
          </div>
          <div class="row">
            <PgButton size="sm" :disabled="busy" @click="open(plugin, true)">{{ t("pluginCenter.configure") }}</PgButton>
            <PgButton size="sm" :disabled="busy || !state.available" @click="open(plugin)">{{ t("pluginCenter.update") }}</PgButton>
            <PgButton size="sm" :loading="exporting === plugin.id" :disabled="(busy && exporting !== plugin.id) || !state.available"
              data-testid="plugin-export" @click="exportZip(plugin)">
              <template #icon><Download /></template>{{ t("pluginCenter.export") }}
            </PgButton>
            <PgButton variant="text" size="sm" danger :disabled="busy" @click="remove(plugin)">{{ t("pluginCenter.remove") }}</PgButton>
          </div>
        </div>
      </section>

      <section class="cfg-panel">
        <header class="cfg-panel__head">
          <h2 class="cfg-panel__title">{{ t("mcpSettings.tabCalls") }}</h2>
          <span class="cfg-panel__count">{{ state.calls?.length ?? 0 }}</span>
        </header>
        <p v-if="!state.calls?.length" class="cfg-row muted">{{ t("pluginCenter.noCalls") }}</p>
        <div v-for="(call, index) in state.calls" :key="index" class="cfg-row call">
          <div class="main">
            <div class="row">
              <code>{{ call.tool }}</code>
              <span class="muted">{{ call.plugin }}<template v-if="call.agent"> · {{ agents.get(call.agent) || call.agent }}</template></span>
            </div>
            <p v-if="call.error" class="problem">{{ call.error }}</p>
          </div>
          <div class="row">
            <time class="muted" :datetime="call.at">{{ new Date(call.at).toLocaleString(locale) }}</time>
            <span class="muted">{{ call.duration_ms }} ms</span>
            <span class="cfg-status" :class="call.ok ? 'is-ok' : 'is-bad'">{{ call.ok ? t("pluginCenter.ok") : t("pluginCenter.failed") }}</span>
          </div>
        </div>
      </section>
    </template>

    <el-dialog v-model="manager" :title="t('pluginCenter.dependencies')" width="min(688px, 94vw)" class="plugin-dialog" align-center append-to-body destroy-on-close>
      <PluginDependencyManager v-if="manager" v-model="registry" />
    </el-dialog>

    <el-dialog :model-value="dialog" :title="target ? target.id : action" width="min(624px, 94vw)" append-to-body
      align-center destroy-on-close :close-on-click-modal="false" :show-close="!busy"
      :close-on-press-escape="!busy" class="plugin-dialog" @update:model-value="close">
      <form :id="formId" class="pg-form plugin-form" @submit.prevent="submit">
        <template v-if="target && draft">
          <div class="row">
            <el-switch v-model="draft.enabled" :active-text="t('pluginCenter.enable')" :disabled="busy" />
            <span class="muted">{{ target.version }}</span>
          </div>
          <details>
            <summary>{{ t("pluginCenter.tools") }} · {{ target.tools?.length ?? 0 }}</summary>
            <p v-if="target.description" class="muted">{{ target.description }}</p>
            <details v-for="tool in target.tools" :key="tool.name">
              <summary><code>{{ tool.name }}</code></summary>
              <p>{{ tool.description }}</p>
              <pre>{{ JSON.stringify(tool.inputSchema, null, 2) }}</pre>
            </details>
          </details>
          <PgField :label="t('pluginCenter.agents')" :hint="t('pluginCenter.agentsHint')">
            <template #default="{ id, describedby }">
              <el-select :id="id" v-model="draft.agents" multiple filterable clearable :aria-describedby="describedby"
                :disabled="busy" :placeholder="t('pluginCenter.agents')">
                <el-option v-for="agent in state?.agents" :key="agent.id" :value="agent.id" :label="agent.name" />
              </el-select>
            </template>
          </PgField>
          <el-switch v-model="draft.allowFile" :disabled="busy" :active-text="t('pluginCenter.readFile')" />
          <PgField :label="t('pluginCenter.hosts')" :hint="t('pluginCenter.hostsHint')">
            <template #default="{ id, describedby }">
              <el-input :id="id" v-model="draft.hosts" :aria-describedby="describedby" type="textarea" :rows="2" :disabled="busy" spellcheck="false" />
              <div v-if="suggestions.length" class="row suggestions">
                <PgButton v-for="host in suggestions" :key="host" size="sm" :disabled="busy" @click="draft.hosts = [draft.hosts.trim(), host].filter(Boolean).join('\n')">
                  <template #icon><IconPlus /></template>{{ t("pluginCenter.addHost", { host }) }}
                </PgButton>
              </div>
            </template>
          </PgField>
          <p v-if="video" class="muted">{{ t("pluginCenter.videoHelp") }}</p>
          <div v-if="target.fields?.length" class="fields">
            <PgField v-for="field in target.fields" :key="field.name" :label="(field.label || field.name) + (field.required ? ' *' : '')">
              <template #default="{ id }">
                <el-switch v-if="field.type === 'boolean'" :id="id" v-model="draft.config[field.name]" :disabled="busy" />
                <template v-else-if="field.type === 'secret'">
                  <el-input :id="id" v-model="draft.config[field.name]" type="password" autocomplete="new-password"
                    :placeholder="target.secrets?.includes(field.name) ? t('pluginCenter.saved') : ''"
                    :required="draft.enabled && field.required && !target.secrets?.includes(field.name)"
                    :disabled="busy || draft.clear.includes(field.name)" />
                  <label v-if="target.secrets?.includes(field.name)" class="clear muted">
                    <input v-model="draft.clear" type="checkbox" :value="field.name" :disabled="busy" />
                    {{ t("pluginCenter.clear") }}
                  </label>
                </template>
                <el-input v-else :id="id" v-model="draft.config[field.name]" :type="field.type === 'number' ? 'number' : 'text'"
                  :required="draft.enabled && field.required" :disabled="busy" step="any" autocomplete="off" />
              </template>
            </PgField>
          </div>
        </template>

        <template v-else>
          <p v-if="target" class="update">{{ t("pluginCenter.updateHelp") }}</p>
          <input ref="zipInput" type="file" accept=".zip" hidden :disabled="busy" @change="picked" />
          <button type="button" class="zip-dropzone" data-testid="plugin-zip-dropzone"
            :class="{ over, compact: zip }" :disabled="busy" :aria-describedby="formId + '-zip-hint'"
            @click="zipInput?.click()" @dragenter.stop="onEnter" @dragover.stop.prevent="onOver"
            @dragleave.stop="onLeave" @dragend="reset" @drop.stop.prevent="dropped">
            <component :is="zip ? Archive : Upload" class="zip-icon" aria-hidden="true" />
            <strong>{{ zip ? zip.name : t("pluginCenter.zipDrop") }}</strong>
            <span class="muted">{{ zip ? formatSize(zip.size, locale) + " · " + t("pluginCenter.zipReplace") : t("pluginCenter.zipLimit") }}</span>
          </button>
          <p :id="formId + '-zip-hint'" class="muted">{{ zip ? t("pluginCenter.scope") : t("pluginCenter.zipHint") }}</p>
          <p v-if="checking" class="row muted" role="status"><PgBreathingDot />{{ t("pluginCenter.checking") }}</p>
          <template v-else-if="inspection && plan">
            <div class="row" role="status">
              <strong>{{ inspection.id }}</strong>
              <span class="muted">{{ inspection.version }}</span>
              <span v-if="inspection.offline" class="cfg-status is-ok">{{ t("pluginCenter.offlineOnly") }}</span>
            </div>
            <PluginRegistry v-if="plan.download && !inspection.offline" v-model="registry" :disabled="busy" />
            <p v-if="plan.missing" class="problem" role="alert">{{ t("pluginCenter.missingHelp") }}</p>
            <p v-else-if="plan.download && (inspection.offline || registry === 'offline')" class="problem" role="alert">{{ t("pluginCenter.downloadHelp") }}</p>
            <label v-if="plan.tools.length" class="approval">
              <input v-model="approved" type="checkbox" :disabled="busy" data-testid="plugin-approve-tools" />
              {{ t("pluginCenter.approveTools", { names: plan.tools.join(", ") }) }}
            </label>
            <PluginDependencyList v-if="inspection.dependencies.length" :rows="inspection.dependencies" />
            <p v-else class="muted">{{ t("pluginCenter.none") }}</p>
          </template>
          <p v-else-if="!zip" class="muted">{{ t("pluginCenter.scope") }}</p>
        </template>
      </form>
      <template #footer>
        <p v-if="error" class="problem" role="alert">{{ error }}</p>
        <PgButton :disabled="busy" @click="close">{{ t("common.cancel") }}</PgButton>
        <PgButton type="submit" :form="formId" variant="solid" :loading="busy" :disabled="!draft && (!plan || plan.blocked)">{{ action }}</PgButton>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.plugins, .plugin-form { overflow-wrap: anywhere; }
.plugins p, .plugin-form p { margin: 0; }
.cfg-panel__head, .cfg-row { flex-wrap: wrap; padding-block: 10px; box-sizing: border-box; }
.cfg-status { margin-left: 0; }
.main { flex: 1 1 15rem; min-width: 0; }
.row { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 10px; }
.muted, .problem, .update {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.problem {
  color: var(--pg-danger-text);
  overflow-wrap: anywhere;
  text-align: left;
  margin: 0;
  max-height: 6em;
  overflow-y: auto;
}
.update { color: var(--pg-warning-text); }
.offline { display: grid; gap: 4px; }
.main > p { margin-top: 3px; }
code, pre { font-family: var(--pg-mono); font-size: var(--pg-font-code); }
.plugin-form { display: grid; grid-template-columns: minmax(0,1fr); gap: 16px; }
.zip-dropzone {
  display: flex; flex-direction: column; align-items: center; gap: 8px;
  padding: 26px 16px; background: var(--el-fill-color-lighter); border: 1px dashed var(--el-border-color);
  border-radius: var(--pg-radius-card); font: inherit; color: var(--el-text-color-primary); cursor: pointer;
}
.zip-dropzone:is(:hover, :focus-visible, .over):enabled { border-color: var(--el-color-primary); background: var(--el-color-primary-light-9); }
.zip-dropzone.over { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.zip-dropzone.compact {
  display: grid; grid-template-columns: auto minmax(0,1fr); gap: 2px 12px;
  text-align: left; padding: 10px 14px;
}
.zip-dropzone.compact .zip-icon { grid-row: span 2; }
.zip-dropzone:disabled { cursor: wait; opacity: .65; }
.zip-dropzone strong { max-width: 100%; overflow-wrap: anywhere; font-weight: 550; }
.zip-icon { width: 26px; height: 26px; color: var(--pg-accent-text); }
.approval { display: flex; align-items: baseline; gap: 8px; cursor: pointer; }
.approval input { margin: 0; flex: none; }
.plugin-form :deep(.el-switch__label) { white-space: normal; height: auto; }
.plugin-form details { padding: 10px 12px; background: var(--el-fill-color-light); border-radius: var(--pg-radius-control); }
.plugin-form summary { cursor: pointer; }
.plugin-form details details { padding: 6px 0; }
.plugin-form details p { margin: 6px 0; }
pre { margin: 6px 0 0; overflow: auto; max-height: 12rem; background: var(--el-bg-color); padding: 8px; }
.fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 228px), 1fr)); gap: 12px; }
.suggestions { margin-top: 8px; }
.suggestions .pg-btn { white-space: normal; max-width: 100%; height: auto; min-height: 28px; }
.clear { display: flex; align-items: center; gap: 6px; margin-top: 4px; }
</style>

<style>
.plugin-dialog .el-dialog__body { max-height: 65dvh; overflow-y: auto; overscroll-behavior-y: contain; }
.plugin-dialog .el-dialog__footer { flex-wrap: wrap; }
.plugin-dialog .el-dialog__footer .problem { flex-basis: 100%; }
.plugin-dialog .el-dialog__title { overflow-wrap: anywhere; }
</style>
