<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgBreathingDot, PgButton, PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import { vTip } from "@/components/base/tip";
import "./configPanels.scss";
import { IconChevronRight, IconDots, IconGlobe, IconLink, IconPlus, IconTerminal } from "./icons";
import McpEventAccess from "./McpEventAccess.vue";
import McpToolsDialog from "./McpToolsDialog.vue";
import McpConnectionDialog from "./McpConnectionDialog.vue";
import { connectionTarget, type McpReason } from "./mcpPresentation";
import type { MCPRow } from "./mcpRows";
import type { McpSettingsStore } from "./useMcpSettings";

/**
 * The connections of the MCP page (ui-details 38): the MCP servers this
 * agent connects to, one to a row.
 *
 * A row says where the connection leads (a local command, or a remote
 * address), how it is doing in words, and — when it is not connected — why,
 * with Retry beside the reason. The switch at the right turns it on and off,
 * saved at once. The rest of the row opens the dialog that edits it.
 *
 * The states are the connection pool's own: connected with its tool count,
 * connecting, not connected with the last error, switched off. There is no
 * "needs sign-in" row: the pool has no sign-in to send anyone to.
 */
const props = defineProps<{ store: McpSettingsStore }>();
const { t } = useI18n();
const {
  mcpConfigRevision, mcpLoadError, mcpError, mcpSaving, mcpServers, mcpConnection, mcpRetrying,
  openMCPAdd, openMCPEdit, toggleMCPEnabled, retryMCP, downloadMCPSample, mcpExportList, openMCPExport,
} = props.store;

const toolsServer = ref("");

const more = computed<PgMenuEntry[]>(() => [
  { key: "import", label: t("mcpSettings.menuImport") },
  { key: "export", label: t("mcpSettings.menuExport"), disabled: !mcpExportList.value.length },
  { key: "sample", label: t("mcpSettings.menuSample") },
]);

function onMore(key: string) {
  if (key === "import") openMCPAdd("paste");
  else if (key === "export") openMCPExport("client");
  else if (key === "sample") downloadMCPSample();
}

function whereOf(row: MCPRow): string {
  const target = connectionTarget(row);
  return t(target.kind === "command" ? "mcpSettings.whereCommand" : "mcpSettings.whereUrl", { what: target.text });
}

/** A connection down because its launcher downloads the server it starts. */
function downloadsHint(row: MCPRow): boolean {
  const state = mcpConnection(row);
  return state.kind === "down" && state.reason?.key === "downDownloads";
}

function reasonText(reason: McpReason): string {
  return reason.key ? t(`mcpSettings.${reason.key}`, reason.params) : reason.detail;
}

/** The few words of a row's status, their colour, and the pool's own words for the tip. */
function statusOf(row: MCPRow): { tone: "ok" | "warn" | "bad" | "quiet"; text: string; detail?: string; dot: boolean; retry: boolean; live: boolean } {
  const state = mcpConnection(row);
  switch (state.kind) {
    case "off":
      return { tone: "quiet", text: t("mcpSettings.stateOff"), dot: false, retry: false, live: false };
    case "connecting":
      return { tone: "quiet", text: t("mcpSettings.stateConnecting"), dot: false, retry: false, live: true };
    case "connected":
      if (state.stale) {
        return { tone: "warn", text: t("mcpSettings.stateStale", { reason: reasonText(state.stale) }), detail: state.stale.detail, dot: true, retry: true, live: false };
      }
      return { tone: "ok", text: t("mcpSettings.stateOk", { n: state.tools }, state.tools), dot: true, retry: false, live: false };
    default:
      return state.reason
        ? { tone: "bad", text: t("mcpSettings.stateDown", { reason: reasonText(state.reason) }), detail: state.reason.detail, dot: true, retry: true, live: false }
        : { tone: "bad", text: t("mcpSettings.stateDownPlain"), dot: true, retry: true, live: false };
  }
}
</script>

<template>
  <div class="cfg-page">
    <p v-if="mcpLoadError" class="mcp-page__broken" role="alert">{{ t("mcpSettings.fileBroken", { error: mcpLoadError }) }}</p>
    <p v-if="mcpError" class="mcp-page__broken" role="alert">{{ mcpError }}</p>

    <section class="cfg-panel" :aria-label="t('mcpSettings.connections')">
      <div class="cfg-panel__head">
        <h2 class="cfg-panel__title">{{ t("mcpSettings.connections") }}</h2>
        <span class="cfg-panel__count">{{ t("mcpSettings.countOf", { n: mcpServers.length }) }}</span>
        <span class="cfg-space" />
        <PgButton data-testid="mcp-add" @click="openMCPAdd('url')"><template #icon><IconPlus /></template>{{ t("mcpSettings.add") }}</PgButton>
        <PgMenu :items="more" placement="bottom-end" @select="onMore">
          <template #trigger="{ props: trigger }">
            <PgIconButton v-bind="trigger" class="mcp-page__more" :label="t('mcpSettings.more')" tip-placement="bottom"><IconDots /></PgIconButton>
          </template>
        </PgMenu>
      </div>

      <div v-if="!mcpServers.length" class="cfg-empty">
        <span class="cfg-empty__tile"><IconLink /></span>
        <p class="cfg-empty__title">{{ t("mcpSettings.emptyTitle") }}</p>
        <p class="cfg-empty__body">{{ t("mcpSettings.emptyBody") }}</p>
        <div class="cfg-empty__actions">
          <PgButton @click="openMCPAdd('url')"><template #icon><IconPlus /></template>{{ t("mcpSettings.add") }}</PgButton>
          <PgButton variant="text" @click="openMCPAdd('paste')">{{ t("mcpSettings.menuImport") }}</PgButton>
        </div>
      </div>

      <div v-for="row in mcpServers" :key="row.name" class="cfg-row mcp-row" :class="{ 'is-off': !row.enabled }">
        <button type="button" class="mcp-row__main" :aria-label="t('mcpSettings.edit', { name: row.name })" @click="openMCPEdit(row)">
          <span class="cfg-tile"><IconTerminal v-if="row.kind === 'stdio'" /><IconGlobe v-else /></span>
          <span class="mcp-row__text">
            <span class="mcp-row__name">
              <span class="mcp-row__name-text">{{ row.name }}</span>
              <span v-if="row.trust" class="mcp-row__tag">{{ t("mcpSettings.trusted") }}</span>
            </span>
            <span class="mcp-row__where">{{ whereOf(row) }}</span>
            <!-- Started through a launcher that downloads it, and not connected:
                 what to do instead, inside a company network (board 65). -->
            <span v-if="downloadsHint(row)" class="mcp-row__hint" data-testid="mcp-row-downloads">{{ t("mcpSettings.rowDownloads") }}</span>
          </span>
        </button>
        <button
          v-if="statusOf(row).tone === 'ok'"
          type="button"
          class="cfg-status mcp-row__status mcp-row__tools is-ok"
          aria-haspopup="dialog"
          :aria-label="t('mcpTools.open', { name: row.name, status: statusOf(row).text })"
          v-tip="t('mcpTools.title', { name: row.name })"
          @click="toolsServer = row.name"
        >
          <span class="cfg-dot" />
          <span class="mcp-row__status-text">{{ statusOf(row).text }}</span>
          <IconChevronRight aria-hidden="true" />
        </button>
        <span v-else v-tip="statusOf(row).detail" class="cfg-status mcp-row__status" :class="`is-${statusOf(row).tone}`">
          <PgBreathingDot v-if="statusOf(row).live" tone="muted" />
          <span v-else-if="statusOf(row).dot" class="cfg-dot" />
          <span class="mcp-row__status-text">{{ statusOf(row).text }}</span>
        </span>
        <PgButton v-if="statusOf(row).retry" size="sm" :loading="mcpRetrying.has(row.name)" @click="retryMCP(row)">{{ t("mcpSettings.retry") }}</PgButton>
        <el-switch
          class="mcp-row__switch"
          :model-value="row.enabled"
          :aria-label="t('mcpSettings.enable', { name: row.name })"
          :disabled="mcpSaving"
          @change="toggleMCPEnabled(row)"
        />
      </div>
    </section>

    <McpEventAccess :revision="mcpConfigRevision" :sources="mcpServers.filter(row => row.enabled).map(row => row.name)" />
    <McpToolsDialog v-model="toolsServer" />
    <McpConnectionDialog :store="store" />
  </div>
</template>

<style scoped>
.mcp-page__broken {
  margin: 0;
  color: var(--pg-danger-text);
  overflow-wrap: anywhere;
}

/* The more button is drawn as the outline button beside it. */
.mcp-page__more {
  border: 1px solid var(--el-border-color);
  background: var(--el-bg-color);
}

.mcp-row {
  gap: 12px;
  min-height: 64px;
}

/* Everything left of the status is one target: it opens the connection. */
.mcp-row__main {
  flex: 1 1 0;
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  align-self: stretch;
  margin: 0 0 0 -8px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.mcp-row__main:hover .mcp-row__name-text {
  text-decoration: underline;
  text-underline-offset: 3px;
}

.mcp-row__main:focus-visible {
  outline-offset: -2px;
}

.mcp-row__text {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.mcp-row__name {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  font-weight: 500;
}

.mcp-row__name-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mcp-row__tag {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 500;
  line-height: var(--pg-line-note);
}

.mcp-row__where {
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* What to do instead, in full: it is the point of the line. */
.mcp-row__hint {
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

/* A connection that is off is quieter all along its row. */
.mcp-row.is-off .mcp-row__name,
.mcp-row.is-off .cfg-tile {
  color: var(--el-text-color-secondary);
}

.mcp-row__status {
  flex: 0 1 auto;
  min-width: 0;
  max-width: 46%;
  margin-left: 0;
}

/* A reason can be a sentence from another program; the whole of it is in the tip. */
.mcp-row__status-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mcp-row__tools {
  background: transparent;
  border: none;
  border-radius: var(--pg-radius-control);
  min-height: 32px;
  font-family: inherit;
  cursor: pointer;
  padding: 4px 6px;
  text-align: start;
}
.mcp-row__tools svg { width: 14px; height: 14px; flex: none; }
.mcp-row__tools:hover, .mcp-row__tools:focus-visible { background: var(--el-fill-color-light); }
.mcp-row__tools:hover .mcp-row__status-text { text-decoration: underline; text-underline-offset: 3px; }

.mcp-row__switch {
  flex: none;
  margin-left: 8px;
}

/* A phone: the connection — its name, where it leads, what to do about it —
   takes the first line; how it is doing, Retry and the switch the second.
   Side by side, the three at the right squeezed the name to nothing. */
@media (max-width: 600px) {
  .mcp-row {
    flex-wrap: wrap;
    row-gap: 6px;
    padding-top: 10px;
    padding-bottom: 10px;
  }
  .mcp-row__main {
    flex: 1 0 100%;
  }
  .mcp-row__status {
    flex: 1 1 0;
    max-width: none;
    margin-left: 44px;
  }
  .mcp-row__status-text {
    white-space: normal;
    overflow-wrap: anywhere;
  }
}
</style>
