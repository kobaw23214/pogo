<script setup lang="ts">
import { computed, useId } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import PgField from "@/components/base/PgField.vue";
import { vTip } from "@/components/base/tip";
import McpLogsPanel from "../McpLogsPanel.vue";
import "./configPanels.scss";
import { IconChevronDown, IconChevronRight } from "./icons";
import { isSavedSecret } from "./savedSecret";
import SecretField from "./SecretField.vue";
import type { McpSettingsStore } from "./useMcpSettings";

/**
 * This machine as an MCP server — the "对外提供" tab (ui-details 38, in the
 * grammar of the connections beside it).
 *
 * Three panels. The service: whether it runs (the switch at the head's right
 * end, its state in words beside it), where other agents connect, how they
 * sign in and whether their calls wait for you; the three limits that need a
 * restart sit behind "Advanced". Which tools are open, ticked by group. The
 * calls it has received.
 *
 * The form saves from the page head like every config page (ui-details 36);
 * what keeps it from saving is said under the field, once a save was tried.
 * The file's field names (token, policy, include_tools) are not on the page.
 */
const props = defineProps<{
  store: McpSettingsStore;
  /** Rendered inside a Studio page: export and save live in the tab row and the page head there. */
  embedded?: boolean;
  /** The page is on screen, so the call log may poll. */
  active: boolean;
}>();
const { t } = useI18n();
const {
  mcpLoadError, mcpSaving, mcpSrv, mcpSrvAdvOpen, mcpSrvCatalog, mcpSrvChecks, mcpSrvPickSects,
  serveGroupDown, serveGroupDownHint, serveGroupOn, serveGroupPart, serveGroupCount, serveGroupLabel, serveToolSub,
  toggleServeTool, toggleServeGroup, mcpSrvDirty, mcpSrvParts, mcpSrvEnvTaken, mcpSrvStatus, mcpSrvAddresses,
  mcpSrvChecked, mcpSrvProblems, saveMCPServe, openMCPExport,
} = props.store;

const advancedId = useId();

// A field is called wrong only once a save was tried.
const problems = computed(() => (mcpSrvChecked.value ? mcpSrvProblems.value : {}));
const tokenEnvError = computed(() => {
  const problem = problems.value.tokenEnv;
  return problem === "needed" ? t("mcpSettings.serveTokenEnvNeeded") : problem === "bad" ? t("mcpSettings.tokenEnvBad") : "";
});
const tokenError = computed(() => {
  const problem = problems.value.token;
  return problem === "needed" ? t("mcpSettings.tokenNeeded") : problem === "bad" ? t("mcpSettings.tokenBad") : "";
});
const includeError = computed(() => (problems.value.include ? t("mcpSettings.toolsBad", { pattern: problems.value.include }) : ""));

// "standard" written out in the file is the default the first choice names.
const approval = computed({
  get: () => (mcpSrv.value.policy === "standard" ? "" : mcpSrv.value.policy),
  set: (value: "" | "strict" | "auto") => (mcpSrv.value.policy = value),
});

/** The limits behind "Advanced": what each is called, and the server's default. */
const LIMITS = [
  { key: "maxConcurrent", label: "mcpSettings.serveMaxConcurrent", fallback: 8 },
  { key: "submitRpm", label: "mcpSettings.serveSubmitRpm", fallback: 60 },
  { key: "maxWaits", label: "mcpSettings.serveMaxWaits", fallback: 32 },
] as const;

/** A whole number from what was typed, or nothing (the default). */
function toCount(text: string): number | undefined {
  const n = Number.parseInt(text.replace(/[^\d]/g, ""), 10);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

/** Nothing ticked is written as "_": no tool open, which is not "all open". */
const noneOpen = computed(() => mcpSrv.value.includeText.trim() === "_");
const toolsCount = computed(() => {
  if (!mcpSrvCatalog.value) return "";
  if (noneOpen.value) return t("mcpSettings.serveToolsNone");
  const n = mcpSrvChecks.value.size;
  return t("mcpSettings.serveToolsCount", { n }, n);
});
</script>

<template>
  <div class="cfg-page serve">
    <p v-if="mcpLoadError" class="serve__broken" role="alert">{{ t("mcpSettings.fileBroken", { error: mcpLoadError }) }}</p>

    <!-- The service -->
    <section class="cfg-panel" :aria-label="t('mcpSettings.serveTitle')">
      <div class="cfg-panel__head">
        <h2 class="cfg-panel__title">{{ t("mcpSettings.serveTitle") }}</h2>
        <span class="cfg-space" />
        <span class="cfg-status" :class="`is-${mcpSrvStatus.tone}`" role="status">
          <span v-if="mcpSrvStatus.dot" class="cfg-dot" />{{ t(`mcpSettings.${mcpSrvStatus.key}`) }}
        </span>
        <template v-if="!embedded">
          <PgButton size="sm" @click="openMCPExport('serve')">{{ t("settingsDialog.mcpExportServe") }}</PgButton>
          <PgButton size="sm" :disabled="mcpSaving || mcpSrvEnvTaken || !mcpSrvDirty" @click="saveMCPServe">{{ t("common.save") }}</PgButton>
        </template>
        <el-switch v-model="mcpSrv.enabled" class="serve__switch" :disabled="mcpSrvEnvTaken" :aria-label="t('mcpSettings.serveSwitch')" />
      </div>

      <div class="cfg-body pg-form serve__body">
        <p v-if="mcpSrvEnvTaken" class="serve__note is-warn" role="status">{{ t("mcpSettings.serveEnvTaken") }}</p>
        <p v-else-if="mcpSrvParts.restart" class="serve__note is-warn" role="status">{{ t("mcpSettings.serveRestart") }}</p>

        <PgField v-if="mcpSrvAddresses.length" :label="t('mcpSettings.serveAddress')" :hint="t('mcpSettings.serveAddressHint')" group>
          <ul class="serve__addresses">
            <li v-for="address in mcpSrvAddresses" :key="address" class="serve__address">{{ address }}</li>
          </ul>
        </PgField>

        <div class="cfg-grid">
          <PgField :label="t('mcpSettings.login')" :hint="mcpSrv.tokenMode === 'off' ? t('mcpSettings.serveLoginNoneHint') : t('mcpSettings.serveLoginHint')">
            <template #default="{ id, describedby }">
              <el-select :id="id" v-model="mcpSrv.tokenMode" :disabled="mcpSrvEnvTaken" :aria-describedby="describedby">
                <el-option value="off" :label="t('mcpSettings.loginNone')" />
                <el-option value="env" :label="t('mcpSettings.loginEnv')" />
                <el-option value="direct" :label="t('mcpSettings.loginDirect')" />
              </el-select>
            </template>
          </PgField>
          <PgField v-if="mcpSrv.tokenMode === 'env'" :label="t('mcpSettings.tokenEnv')" :hint="t('mcpSettings.tokenEnvHint')" :error="tokenEnvError">
            <template #default="{ id, describedby, invalid }">
              <el-input
                :id="id"
                v-model="mcpSrv.tokenEnv"
                class="is-code"
                :class="{ 'is-invalid': invalid }"
                :disabled="mcpSrvEnvTaken"
                :aria-describedby="describedby"
                :aria-invalid="invalid"
                placeholder="POGO_MCP_TOKEN"
                spellcheck="false"
                autocapitalize="off"
              />
            </template>
          </PgField>
          <PgField
            v-else-if="mcpSrv.tokenMode === 'direct'"
            :label="t('mcpSettings.token')"
            :hint="t('mcpSettings.tokenHint')"
            :error="tokenError"
            :group="isSavedSecret(mcpSrv.token)"
          >
            <template #default="{ id, describedby, invalid }">
              <SecretField
                :id="id"
                v-model="mcpSrv.token"
                concealed
                :invalid="invalid"
                :describedby="describedby"
                :disabled="mcpSrvEnvTaken"
                :saved-label="t('mcpSettings.tokenSaved')"
                :replace-label="t('mcpSettings.secretReplace')"
                :keep-label="t('mcpSettings.tokenKeep')"
              />
            </template>
          </PgField>
        </div>

        <div class="cfg-grid serve__row">
          <PgField :label="t('mcpSettings.serveApproval')" :hint="t('mcpSettings.serveApprovalHint')">
            <template #default="{ id, describedby }">
              <!-- "" is the default choice, not an empty select. -->
              <el-select :id="id" v-model="approval" :empty-values="[null, undefined]" :disabled="mcpSrvEnvTaken" :aria-describedby="describedby">
                <el-option value="" :label="t('mcpSettings.serveApprovalStandard')" />
                <el-option value="strict" :label="t('mcpSettings.serveApprovalStrict')" />
                <el-option value="auto" :label="t('mcpSettings.serveApprovalAuto')" />
              </el-select>
            </template>
          </PgField>
        </div>

        <button type="button" class="cfg-fold" :aria-expanded="mcpSrvAdvOpen" :aria-controls="advancedId" @click="mcpSrvAdvOpen = !mcpSrvAdvOpen">
          <component :is="mcpSrvAdvOpen ? IconChevronDown : IconChevronRight" class="cfg-row__chevron" />
          <span class="cfg-fold__name">{{ t("mcpSettings.advanced") }}</span>
          <span class="cfg-fold__note">{{ t("mcpSettings.serveAdvancedNote") }}</span>
        </button>
        <div v-if="mcpSrvAdvOpen" :id="advancedId" class="serve__advanced">
          <div class="serve__limits">
            <PgField v-for="limit in LIMITS" :key="limit.key" :label="t(limit.label)" :hint="t('mcpSettings.serveDefault', { n: limit.fallback })">
              <template #default="{ id, describedby }">
                <el-input
                  :id="id"
                  :model-value="mcpSrv[limit.key] ?? ''"
                  inputmode="numeric"
                  :placeholder="String(limit.fallback)"
                  :disabled="mcpSrvEnvTaken"
                  :aria-describedby="describedby"
                  @update:model-value="mcpSrv[limit.key] = toCount($event)"
                />
              </template>
            </PgField>
          </div>
          <p class="cfg-note">{{ t("mcpSettings.serveAdvancedRestart") }}</p>
        </div>
      </div>
    </section>

    <!-- Which tools are open -->
    <section class="cfg-panel" :aria-label="t('mcpSettings.serveTools')">
      <div class="cfg-panel__head">
        <h2 class="cfg-panel__title">{{ t("mcpSettings.serveTools") }}</h2>
        <span v-if="toolsCount" class="cfg-panel__count">{{ toolsCount }}</span>
      </div>
      <div class="cfg-body pg-form serve__body">
        <p class="serve__hint">{{ t("mcpSettings.serveToolsHint") }}</p>

        <!-- A server that sends no catalog: the list, typed out. -->
        <PgField v-if="!mcpSrvCatalog" :label="t('mcpSettings.include')" :hint="t('mcpSettings.includeHint')" :error="includeError">
          <template #default="{ id, describedby, invalid }">
            <el-input
              :id="id"
              v-model="mcpSrv.includeText"
              class="is-code"
              :class="{ 'is-invalid': invalid }"
              :disabled="mcpSrvEnvTaken"
              :aria-describedby="describedby"
              :aria-invalid="invalid"
              placeholder="mal.*, agent_task_status"
              spellcheck="false"
            />
          </template>
        </PgField>

        <template v-else>
          <p v-if="noneOpen" class="serve__note is-warn">{{ t("mcpSettings.serveToolsNoneHint") }}</p>
          <div v-for="sect in mcpSrvPickSects" :key="sect.id" class="serve__sect">
            <h3 class="serve__sect-title">{{ sect.title }}</h3>
            <p v-if="!sect.groups.length" class="serve__empty">{{ sect.empty }}</p>
            <div v-for="g in sect.groups" :key="g.id" class="serve__group" :class="{ 'is-down': serveGroupDown(g) }">
              <div class="serve__group-head">
                <el-checkbox
                  :model-value="serveGroupOn(g)"
                  :indeterminate="serveGroupPart(g)"
                  :disabled="mcpSrvEnvTaken || serveGroupDown(g) || !g.tools.length"
                  @update:model-value="(on: boolean) => toggleServeGroup(g, on)"
                >
                  <span class="serve__group-name">{{ serveGroupLabel(g) }}</span>
                </el-checkbox>
                <span class="serve__group-count">{{ serveGroupCount(g) }}/{{ g.tools.length }}</span>
              </div>
              <p v-if="serveGroupDown(g)" class="serve__down">{{ serveGroupDownHint(g) }}</p>
              <ul class="serve__tools">
                <li v-for="tool in g.tools" :key="tool.name" class="serve__tool">
                  <el-checkbox
                    :model-value="mcpSrvChecks.has(tool.name)"
                    :disabled="mcpSrvEnvTaken || serveGroupDown(g)"
                    @update:model-value="(on: boolean) => toggleServeTool(tool.name, on)"
                  >
                    <span class="serve__tool-name">{{ tool.title || tool.name }}</span>
                  </el-checkbox>
                  <template v-if="g.kind === 'runtime'">
                    <span v-if="tool.readOnly" v-tip="t('settingsDialog.mcpSrvPickRuntimeReadOnlyHint')" class="serve__tag">{{ t("settingsDialog.mcpSrvPickRuntimeReadOnly") }}</span>
                    <span v-else v-tip="t('settingsDialog.mcpSrvPickWriteHint')" class="serve__tag is-warn">{{ t("settingsDialog.mcpSrvPickWrite") }}</span>
                    <span v-if="tool.fileInputs" v-tip="t('settingsDialog.mcpSrvPickRuntimeUploadHint')" class="serve__tag">{{ t("settingsDialog.mcpSrvPickRuntimeUpload") }}</span>
                    <span v-if="tool.writesArtifacts" v-tip="t('settingsDialog.mcpSrvPickRuntimeArtifactHint')" class="serve__tag">{{ t("settingsDialog.mcpSrvPickRuntimeArtifact") }}</span>
                  </template>
                  <span v-if="g.kind === 'forward' && !tool.readOnly" v-tip="t('settingsDialog.mcpSrvPickWriteHint')" class="serve__tag is-warn">{{ t("settingsDialog.mcpSrvPickWrite") }}</span>
                  <span v-if="serveToolSub(tool)" v-tip="serveToolSub(tool)" class="serve__tool-sub">{{ serveToolSub(tool) }}</span>
                </li>
              </ul>
            </div>
          </div>
        </template>
      </div>
    </section>

    <!-- The calls it has received -->
    <section class="cfg-panel" :aria-label="t('mcpSettings.serveCalls')">
      <div class="cfg-panel__head">
        <h2 class="cfg-panel__title">{{ t("mcpSettings.serveCalls") }}</h2>
      </div>
      <div class="cfg-body serve__body">
        <p class="serve__hint">{{ t("mcpLogs.subtitle") }}</p>
        <McpLogsPanel :active="active" />
      </div>
    </section>
  </div>
</template>

<style scoped>
.serve__broken {
  margin: 0;
  color: var(--pg-danger-text);
  overflow-wrap: anywhere;
}

/* A panel's own body, not a row opened in it: no indent under a chevron and
   no tint. */
.serve__body {
  gap: 16px;
  padding-left: 20px;
  background: var(--el-bg-color);
}

.serve__switch {
  margin-left: 4px;
}

.serve__note {
  margin: 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.serve__note.is-warn {
  color: var(--pg-warning-text);
}

.serve__hint {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.serve__addresses {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.serve__address {
  min-width: 0;
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-aux);
  line-height: 2.25rem;
  overflow-wrap: anywhere;
  user-select: all;
}

/* The approval sits alone in the first column, level with the sign-in above. */
.serve__row {
  margin-top: 0;
}

/* The fold's own top margin is the body's gap here. */
.serve__body > .cfg-fold {
  margin-top: 0;
}

.serve__advanced {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.serve__limits {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16px 20px;
}

.serve__sect {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.serve__sect-title {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

.serve__empty {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.serve__group {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
}

.serve__group.is-down {
  opacity: 0.6;
}

.serve__group-head {
  display: flex;
  align-items: center;
  gap: 8px;
}

.serve__group-head :deep(.el-checkbox) {
  flex: 1 1 auto;
  min-width: 0;
  height: auto;
  margin-right: 0;
}

.serve__group-name {
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-aux);
}

.serve__group-count {
  flex: none;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-variant-numeric: tabular-nums;
}

.serve__down {
  margin: 0;
  padding-left: 24px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.serve__tools {
  display: flex;
  flex-direction: column;
  margin: 0;
  padding: 0 0 0 24px;
  list-style: none;
}

.serve__tool {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  min-height: 28px;
}

.serve__tool :deep(.el-checkbox) {
  flex: none;
  height: auto;
  margin-right: 0;
}

.serve__tool-name {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
}

.serve__tag {
  flex: none;
  padding: 0 6px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-tag);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
}

.serve__tag.is-warn {
  border-color: var(--el-color-warning-light-5);
  color: var(--pg-warning-text);
}

.serve__tool-sub {
  flex: 1 1 0;
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  text-overflow: ellipsis;
  white-space: nowrap;
}

@media (max-width: 860px) {
  .serve__limits {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
