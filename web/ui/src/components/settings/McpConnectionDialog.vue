<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgSegmented } from "@/components/base";
import PgField from "@/components/base/PgField.vue";
import { vTip } from "@/components/base/tip";
import { IconCheck, IconChevronDown, IconChevronRight, IconClose, IconWarning } from "./icons";
import type { MCPServerConfig } from "@/api/types";
import { connectionTarget, downloadLauncher, explainMcpError } from "./mcpPresentation";
import { rowFromMCPConfig } from "./mcpRows";
import PairRows from "./PairRows.vue";
import { holdsSavedSecret, isSavedSecret } from "./savedSecret";
import SecretField from "./SecretField.vue";
import type { McpSettingsStore } from "./useMcpSettings";

/**
 * Adding a connection, and editing one (ui-details 38): one dialog, three
 * ways in — an address, a command, or a configuration pasted whole.
 *
 * What most connections need is on the first screen (a name, where it is, how
 * to sign in); the rest is behind "Advanced". Save connects once with what
 * was typed and writes the result above the buttons: found N tools, or why
 * not. A draft that does not connect is not saved until asked again.
 *
 * A pasted configuration is read as it is typed; each connection in it gets a
 * line saying whether it can be added, and the button says how many will be.
 *
 * A saved token is never shown again: its field reads "Saved" with a way to
 * replace it, and so does the value of a header or a variable named for a
 * credential (savedSecret.ts). An address or an argument keeps the stand-in
 * where its secret is.
 */
const props = defineProps<{ store: McpSettingsStore }>();
const { t } = useI18n();
const {
  mcpSaving, mcpEditing, mcpEditingNew, mcpDialogTab, mcpDialogOpen, mcpProbing, mcpProbe, mcpChecked, mcpProblems,
  closeMCPDialog, saveMCP, removeMCPServer, copyMCPCurl,
  mcpImportText, mcpImportParsed, mcpImportableCount, mcpNameSet, mcpImportIgnoredText, mcpImportErrText, confirmMCPImport,
} = props.store;

const advancedId = useId();
const advancedOpen = ref(false);
// A command that downloads its server each time it starts (npx -y, uvx …)
// never starts without the internet: said under the field as it is typed
// (board 65; docs/design/offline-readiness.md section 7).
const downloadsId = useId();
const commandLauncher = computed(() => downloadLauncher({ kind: "stdio", command: mcpEditing.value?.command ?? "", argsText: mcpEditing.value?.argsText ?? "" }));

// The dialog opens with the cursor in its first field — the name when adding,
// the first thing that can be changed when editing — not on its frame.
const form = ref<HTMLFormElement | null>(null);
function focusFirst() {
  form.value?.querySelector<HTMLElement>("input:not([disabled]):not([type=hidden]), textarea:not([disabled])")?.focus();
}
watch(mcpDialogOpen, (open) => {
  if (open) advancedOpen.value = false;
});

const tabs = computed(() => [
  { value: "url" as const, label: t("mcpSettings.kindUrl") },
  { value: "command" as const, label: t("mcpSettings.kindCommand") },
  { value: "paste" as const, label: t("mcpSettings.kindPaste") },
]);

const title = computed(() =>
  mcpEditingNew.value ? t("mcpSettings.dialogAdd") : t("mcpSettings.dialogEdit", { name: mcpEditing.value?.name ?? "" }),
);

// A field is called wrong only once a save was tried, never while it is
// still being filled in for the first time.
const problems = computed(() => (mcpChecked.value ? mcpProblems.value : {}));
const nameError = computed(() => (problems.value.name === "rule" ? t("mcpSettings.nameRule") : problems.value.name === "taken" ? t("mcpSettings.nameTaken") : ""));
const urlError = computed(() => (problems.value.url === "needed" ? t("mcpSettings.urlNeeded") : problems.value.url === "bad" ? t("mcpSettings.urlBad") : ""));
const toolsError = (pattern?: string) => (pattern ? t("mcpSettings.toolsBad", { pattern }) : "");

// "A variable" with the variable's name still empty is that choice, not "none".
const loginEnvChosen = ref(false);
// A saved token set aside by choosing another way to sign in: choosing "a
// token typed here" again, before the dialog closes, brings it back.
const tokenSetAside = ref("");
watch(mcpDialogOpen, (open) => {
  if (open) {
    loginEnvChosen.value = false;
    tokenSetAside.value = "";
  }
});

// "How to sign in" is one choice of three over the two token fields.
const login = computed({
  get: () => {
    const row = mcpEditing.value;
    if (!row) return "none";
    if (row.bearerMode === "direct") return "direct";
    return row.bearerTokenEnv.trim() || loginEnvChosen.value ? "env" : "none";
  },
  set: (choice: string) => {
    const row = mcpEditing.value;
    if (!row) return;
    loginEnvChosen.value = choice === "env";
    if (choice === "direct") {
      row.bearerMode = "direct";
      row.bearerTokenEnv = "";
      if (!row.bearerToken && tokenSetAside.value) row.bearerToken = tokenSetAside.value;
    } else {
      if (isSavedSecret(row.bearerToken)) tokenSetAside.value = row.bearerToken;
      row.bearerMode = "env";
      row.bearerToken = "";
      if (choice === "none") row.bearerTokenEnv = "";
    }
  },
});

/** A whole number of milliseconds from what was typed, or nothing. */
function toMs(text: string): number | undefined {
  const n = Number.parseInt(text.replace(/[^\d]/g, ""), 10);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

// ── the verdict above the buttons ──
const verdict = computed(() => {
  if (mcpProbing.value) return { tone: "quiet" as const, text: t("mcpSettings.probing"), detail: undefined, extra: "" };
  const probe = mcpProbe.value;
  if (!probe) return null;
  if (probe.ok) {
    const n = probe.tools?.length ?? 0;
    const unusable = probe.unregistrable?.length ?? 0;
    return {
      tone: "ok" as const,
      text: t("mcpSettings.probeOk", { n }, n),
      detail: (probe.tools ?? []).join(", ") || undefined,
      extra: unusable ? t("mcpSettings.probeUnusable", { n: unusable }) : "",
    };
  }
  const reason = explainMcpError(probe.error ?? "");
  return {
    tone: "bad" as const,
    text: t("mcpSettings.probeFail", { reason: reason.key ? t(`mcpSettings.${reason.key}`, reason.params) : reason.detail }),
    detail: reason.key ? reason.detail : undefined,
    extra: "",
  };
});
/** The draft was tested and did not connect: the next press saves it anyway. */
const failed = computed(() => !!mcpProbe.value && !mcpProbe.value.ok && !mcpProbing.value);

// ── a pasted configuration ──
const fileInput = ref<HTMLInputElement | null>(null);
async function onFile(e: Event) {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = ""; // allows picking the same file again after a failure
  if (file) mcpImportText.value = await file.text().catch(() => "");
}

/** Where a pasted entry leads, in the words a row of the page uses. */
function whereOf(name: string, config: MCPServerConfig): string {
  const target = connectionTarget(rowFromMCPConfig(name, config));
  return t(target.kind === "command" ? "mcpSettings.whereCommand" : "mcpSettings.whereUrl", { what: target.text });
}

async function remove() {
  const row = mcpEditing.value;
  if (row && (await removeMCPServer(row))) closeMCPDialog();
}
</script>

<template>
  <!-- A click outside does not close it: what was typed would go with it. -->
  <el-dialog
    v-model="mcpDialogOpen"
    :title="title"
    width="480px"
    append-to-body
    align-center
    :close-on-click-modal="false"
    class="mcp-connection-dialog"
    @opened="focusFirst"
  >
    <form v-if="mcpEditing" ref="form" class="pg-form mcp-conn" novalidate @submit.prevent="mcpDialogTab === 'paste' ? confirmMCPImport() : saveMCP(failed)">
      <PgSegmented v-if="mcpEditingNew" v-model="mcpDialogTab" class="mcp-conn__tabs" :options="tabs" :label="t('mcpSettings.addWays')" />

      <!-- A configuration pasted whole -->
      <template v-if="mcpDialogTab === 'paste'">
        <PgField :label="t('mcpSettings.paste')" :hint="t('mcpSettings.pasteHint')">
          <template #default="{ id, describedby }">
            <el-input
              :id="id"
              v-model="mcpImportText"
              class="is-code"
              type="textarea"
              :rows="7"
              :aria-describedby="describedby"
              :placeholder="'{\n  &quot;mcpServers&quot;: {\n    &quot;my-server&quot;: { &quot;command&quot;: &quot;…&quot; }\n  }\n}'"
              spellcheck="false"
            />
          </template>
        </PgField>
        <div class="mcp-conn__file">
          <PgButton variant="text" size="sm" @click="fileInput?.click()">{{ t("mcpSettings.pasteFile") }}</PgButton>
          <input ref="fileInput" type="file" accept="application/json,.json" hidden @change="onFile" />
        </div>
        <div v-if="mcpImportParsed" class="mcp-conn__entries" role="status">
          <p v-if="!mcpImportParsed.ok && mcpImportParsed.reason === 'syntax'" class="mcp-conn__entry is-bad">
            <IconClose />{{ t("mcpSettings.importSyntax", { msg: mcpImportParsed.detail ?? "" }) }}
          </p>
          <p v-else-if="!mcpImportParsed.ok || !mcpImportParsed.entries.length" class="mcp-conn__entry is-bad"><IconClose />{{ t("mcpSettings.importNothing") }}</p>
          <template v-else>
            <p v-for="(entry, i) in mcpImportParsed.entries" :key="i" class="mcp-conn__entry" :class="{ 'is-bad': !!entry.error }">
              <IconClose v-if="entry.error" /><IconCheck v-else />
              <span class="mcp-conn__entry-name">{{ entry.name }}</span>
              <span v-if="entry.config" class="mcp-conn__entry-what">{{ whereOf(entry.name, entry.config) }}</span>
              <span v-else class="mcp-conn__entry-what">{{ mcpImportErrText(entry) }}</span>
              <span v-if="entry.config && mcpNameSet.has(entry.name)" class="mcp-conn__entry-note">{{ t("mcpSettings.importOverwrite") }}</span>
            </p>
            <p v-if="mcpImportIgnoredText" class="mcp-conn__ignored">{{ t("settingsDialog.mcpImportIgnored", { fields: mcpImportIgnoredText }) }}</p>
          </template>
        </div>
      </template>

      <!-- An address or a command -->
      <template v-else>
        <PgField :label="t('mcpSettings.name')" :error="nameError">
          <template #default="{ id, describedby, invalid }">
            <el-input
              :id="id"
              v-model="mcpEditing.name"
              :class="{ 'is-invalid': invalid }"
              :disabled="!mcpEditingNew"
              :aria-describedby="describedby"
              :aria-invalid="invalid"
              placeholder="my-server"
              spellcheck="false"
              autocapitalize="off"
            />
          </template>
        </PgField>

        <template v-if="mcpDialogTab === 'url'">
          <PgField :label="t('mcpSettings.url')" :hint="urlError ? undefined : t(holdsSavedSecret(mcpEditing.url) ? 'mcpSettings.urlSaved' : 'mcpSettings.urlHint')" :error="urlError">
            <template #default="{ id, describedby, invalid }">
              <el-input
                :id="id"
                v-model="mcpEditing.url"
                class="is-code"
                :class="{ 'is-invalid': invalid }"
                :aria-describedby="describedby"
                :aria-invalid="invalid"
                placeholder="https://mcp.example.com/mcp"
                spellcheck="false"
                autocapitalize="off"
              />
            </template>
          </PgField>
          <PgField :label="t('mcpSettings.login')">
            <template #default="{ id }">
              <el-select :id="id" v-model="login">
                <el-option value="none" :label="t('mcpSettings.loginNone')" />
                <el-option value="env" :label="t('mcpSettings.loginEnv')" />
                <el-option value="direct" :label="t('mcpSettings.loginDirect')" />
              </el-select>
            </template>
          </PgField>
          <PgField
            v-if="login === 'env'"
            :label="t('mcpSettings.tokenEnv')"
            :hint="t('mcpSettings.tokenEnvHint')"
            :error="problems.tokenEnv ? t('mcpSettings.tokenEnvBad') : ''"
          >
            <template #default="{ id, describedby, invalid }">
              <el-input
                :id="id"
                v-model="mcpEditing.bearerTokenEnv"
                class="is-code"
                :class="{ 'is-invalid': invalid }"
                :aria-describedby="describedby"
                :aria-invalid="invalid"
                placeholder="MY_MCP_TOKEN"
                spellcheck="false"
                autocapitalize="off"
              />
            </template>
          </PgField>
          <PgField
            v-else-if="login === 'direct'"
            :label="t('mcpSettings.token')"
            :hint="t('mcpSettings.tokenHint')"
            :error="problems.token ? t(problems.token === 'needed' ? 'mcpSettings.tokenNeeded' : 'mcpSettings.tokenBad') : ''"
            :group="isSavedSecret(mcpEditing.bearerToken)"
          >
            <template #default="{ id, describedby, invalid }">
              <SecretField
                :id="id"
                v-model="mcpEditing.bearerToken"
                concealed
                :invalid="invalid"
                :describedby="describedby"
                :saved-label="t('mcpSettings.tokenSaved')"
                :replace-label="t('mcpSettings.secretReplace')"
                :keep-label="t('mcpSettings.tokenKeep')"
              />
            </template>
          </PgField>
        </template>

        <template v-else>
          <PgField :label="t('mcpSettings.command')" :hint="problems.command ? undefined : t('mcpSettings.commandHint')" :error="problems.command ? t('mcpSettings.commandNeeded') : ''">
            <template #default="{ id, describedby, invalid }">
              <el-input
                :id="id"
                v-model="mcpEditing.command"
                class="is-code"
                :class="{ 'is-invalid': invalid }"
                :aria-describedby="commandLauncher ? [describedby, downloadsId].filter(Boolean).join(' ') : describedby"
                :aria-invalid="invalid"
                placeholder="node"
                spellcheck="false"
                autocapitalize="off"
              />
            </template>
          </PgField>
          <p v-if="commandLauncher" :id="downloadsId" class="mcp-conn__downloads" role="status" data-testid="mcp-command-downloads">
            <IconWarning class="mcp-conn__downloads-sign" />
            <span>{{ t("mcpSettings.commandDownloads", { command: commandLauncher }) }}</span>
          </p>
          <PgField :label="t('mcpSettings.args')" :hint="t(holdsSavedSecret(mcpEditing.argsText) ? 'mcpSettings.argsSaved' : 'mcpSettings.argsHint')">
            <template #default="{ id, describedby }">
              <el-input
                :id="id"
                v-model="mcpEditing.argsText"
                class="is-code"
                type="textarea"
                :rows="3"
                :aria-describedby="describedby"
                :placeholder="'/work/mcp/filesystem/dist/index.js\n/work/workspace'"
                spellcheck="false"
              />
            </template>
          </PgField>
        </template>

        <button type="button" class="cfg-fold mcp-conn__fold" :aria-expanded="advancedOpen" :aria-controls="advancedId" @click="advancedOpen = !advancedOpen">
          <component :is="advancedOpen ? IconChevronDown : IconChevronRight" class="cfg-row__chevron" />
          <span class="cfg-fold__name">{{ t("mcpSettings.advanced") }}</span>
          <span class="cfg-fold__note">{{ mcpDialogTab === "url" ? t("mcpSettings.advancedNoteUrl") : t("mcpSettings.advancedNoteCommand") }}</span>
        </button>
        <div v-if="advancedOpen" :id="advancedId" class="mcp-conn__advanced">
          <template v-if="mcpDialogTab === 'url'">
            <PgField :label="t('mcpSettings.transport')">
              <template #default="{ id }">
                <el-select :id="id" v-model="mcpEditing.transport">
                  <el-option value="streamable" :label="t('mcpSettings.transportStreamable')" />
                  <el-option value="sse" :label="t('mcpSettings.transportSse')" />
                </el-select>
              </template>
            </PgField>
            <PgField :label="t('mcpSettings.headers')" :hint="t('mcpSettings.headersHint')" group>
              <PairRows
                :rows="mcpEditing.headers"
                :name-label="t('mcpSettings.headerName')"
                :value-label="t('mcpSettings.headerValue')"
                :remove-label="t('mcpSettings.removeRow')"
                :add-label="t('mcpSettings.addRow')"
                :saved-label="t('mcpSettings.valueSaved')"
                :replace-label="t('mcpSettings.secretReplace')"
                :keep-label="t('mcpSettings.valueKeep')"
                name-placeholder="X-Custom-Header"
              />
            </PgField>
          </template>
          <template v-else>
            <PgField :label="t('mcpSettings.env')" :hint="t('mcpSettings.envHint')" group>
              <PairRows
                :rows="mcpEditing.env"
                :name-label="t('mcpSettings.envName')"
                :value-label="t('mcpSettings.envValue')"
                :remove-label="t('mcpSettings.removeRow')"
                :add-label="t('mcpSettings.addRow')"
                :saved-label="t('mcpSettings.valueSaved')"
                :replace-label="t('mcpSettings.secretReplace')"
                :keep-label="t('mcpSettings.valueKeep')"
                name-placeholder="API_KEY"
              />
            </PgField>
            <PgField :label="t('mcpSettings.cwd')" :hint="t('mcpSettings.cwdHint')">
              <template #default="{ id, describedby }">
                <el-input :id="id" v-model="mcpEditing.cwd" class="is-code" :aria-describedby="describedby" spellcheck="false" autocapitalize="off" />
              </template>
            </PgField>
          </template>

          <div class="mcp-conn__pair">
            <PgField :label="t('mcpSettings.startupTimeout')" :hint="t('mcpSettings.startupTimeoutHint')">
              <template #default="{ id, describedby }">
                <el-input
                  :id="id"
                  :model-value="mcpEditing.startupTimeoutMs === undefined ? '' : String(mcpEditing.startupTimeoutMs)"
                  :aria-describedby="describedby"
                  inputmode="numeric"
                  placeholder="10000"
                  @update:model-value="mcpEditing.startupTimeoutMs = toMs($event)"
                />
              </template>
            </PgField>
            <PgField :label="t('mcpSettings.toolTimeout')" :hint="t('mcpSettings.toolTimeoutHint')">
              <template #default="{ id, describedby }">
                <el-input
                  :id="id"
                  :model-value="mcpEditing.toolTimeoutMs === undefined ? '' : String(mcpEditing.toolTimeoutMs)"
                  :aria-describedby="describedby"
                  inputmode="numeric"
                  placeholder="120000"
                  @update:model-value="mcpEditing.toolTimeoutMs = toMs($event)"
                />
              </template>
            </PgField>
          </div>
          <PgField :label="t('mcpSettings.include')" :hint="problems.include ? undefined : t('mcpSettings.includeHint')" :error="toolsError(problems.include)">
            <template #default="{ id, describedby, invalid }">
              <el-input
                :id="id"
                v-model="mcpEditing.includeText"
                class="is-code"
                :class="{ 'is-invalid': invalid }"
                :aria-describedby="describedby"
                :aria-invalid="invalid"
                placeholder="tool_a, prefix.*"
                spellcheck="false"
              />
            </template>
          </PgField>
          <PgField :label="t('mcpSettings.exclude')" :hint="problems.exclude ? undefined : t('mcpSettings.excludeHint')" :error="toolsError(problems.exclude)">
            <template #default="{ id, describedby, invalid }">
              <el-input
                :id="id"
                v-model="mcpEditing.excludeText"
                class="is-code"
                :class="{ 'is-invalid': invalid }"
                :aria-describedby="describedby"
                :aria-invalid="invalid"
                spellcheck="false"
              />
            </template>
          </PgField>
          <div class="mcp-conn__check">
            <el-checkbox v-model="mcpEditing.trust">{{ t("mcpSettings.trust") }}</el-checkbox>
            <span class="mcp-conn__check-hint" :class="{ 'is-hot': mcpEditing.trust }">{{ t("mcpSettings.trustHint") }}</span>
          </div>
          <div class="mcp-conn__check">
            <el-checkbox v-model="mcpEditing.required">{{ t("mcpSettings.required") }}</el-checkbox>
            <span class="mcp-conn__check-hint">{{ t("mcpSettings.requiredHint") }}</span>
          </div>
          <button v-if="mcpDialogTab === 'url'" type="button" class="cfg-link mcp-conn__curl" @click="copyMCPCurl">{{ t("mcpSettings.copyCurl") }}</button>
        </div>

        <!-- Always in the tree, so a verdict that arrives is announced. -->
        <div class="mcp-conn__verdict" role="status">
          <span v-if="verdict" v-tip="verdict.detail" class="cfg-verdict" :class="`is-${verdict.tone}`">
            <IconCheck v-if="verdict.tone === 'ok'" /><IconClose v-else-if="verdict.tone === 'bad'" />
            <span class="mcp-conn__verdict-text">{{ verdict.text }}</span>
          </span>
          <span v-if="verdict?.extra" class="mcp-conn__verdict-extra">{{ verdict.extra }}</span>
        </div>
      </template>
    </form>

    <template #footer>
      <PgButton v-if="!mcpEditingNew" class="mcp-conn__remove" variant="text" danger :disabled="mcpSaving" @click="remove">{{ t("mcpSettings.remove") }}</PgButton>
      <PgButton @click="closeMCPDialog">{{ t("common.cancel") }}</PgButton>
      <PgButton
        v-if="mcpDialogTab === 'paste'"
        variant="solid"
        :loading="mcpSaving"
        :disabled="!mcpImportableCount"
        data-testid="mcp-import-confirm"
        @click="confirmMCPImport"
      >{{ t("mcpSettings.importN", { n: mcpImportableCount }, mcpImportableCount) }}</PgButton>
      <PgButton v-else variant="solid" :loading="mcpProbing || mcpSaving" data-testid="mcp-save" @click="saveMCP(failed)">
        {{ failed ? t("mcpSettings.saveAnyway") : t("mcpSettings.save") }}
      </PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.mcp-conn {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

/* A launcher that downloads its server: amber, right under the command. */
.mcp-conn__downloads {
  display: flex;
  gap: 8px;
  margin: -4px 0 0;
  padding: 8px 12px;
  border: 1px solid var(--el-color-warning-light-5);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}
.mcp-conn__downloads-sign {
  flex: none;
  margin-top: 3px;
  color: var(--pg-warning-text);
}

.mcp-conn__tabs {
  align-self: flex-start;
  margin-bottom: 4px;
}

.mcp-conn__file {
  display: flex;
  margin-top: -8px;
}

.mcp-conn__file :deep(.pg-btn) {
  padding: 0;
}

.mcp-conn__entries {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.mcp-conn__entry {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  margin: 0;
  color: var(--pg-success-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.mcp-conn__entry.is-bad {
  color: var(--pg-danger-text);
}

.mcp-conn__entry > svg {
  flex: none;
}

.mcp-conn__entry-name {
  flex: none;
  color: var(--el-text-color-primary);
  font-weight: 500;
}

.mcp-conn__entry-what {
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mcp-conn__entry.is-bad .mcp-conn__entry-what {
  color: var(--pg-danger-text);
  white-space: normal;
}

.mcp-conn__entry-note {
  flex: none;
  color: var(--pg-warning-text);
}

.mcp-conn__ignored {
  margin: 4px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.mcp-conn__fold {
  margin-top: 4px;
}

.mcp-conn__advanced {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.mcp-conn__pair {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.mcp-conn__check {
  display: flex;
  flex-direction: column;
}

.mcp-conn__check :deep(.el-checkbox) {
  height: 22px;
}

.mcp-conn__check-hint {
  padding-left: 24px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

/* Running tools without asking is a grant: once ticked, its cost is in the
   warning colour rather than the quiet one. */
.mcp-conn__check-hint.is-hot {
  color: var(--pg-warning-text);
}

.mcp-conn__curl {
  align-self: flex-start;
  padding: 0;
}

.mcp-conn__verdict {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-height: 20px;
  margin-top: 4px;
}

.mcp-conn__verdict-text {
  min-width: 0;
  overflow-wrap: anywhere;
}

.mcp-conn__verdict-extra {
  padding-left: 22px;
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
</style>

<style>
/* The dialog is teleported to body, where scoped rules do not reach its
   footer. Delete sits apart from the two buttons that close the dialog. */
.mcp-connection-dialog .el-dialog__footer .mcp-conn__remove {
  margin-right: auto;
  padding: 0;
}

.mcp-connection-dialog .el-dialog__body {
  max-height: min(70vh, 640px);
  overflow-y: auto;
}

/* The board's dialog (ui-details 38): 20 of padding. Its title is every
   dialog's (styles/_element.scss). */
.mcp-connection-dialog {
  --el-dialog-padding-primary: 20px;
}
</style>
