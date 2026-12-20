<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, inject } from "vue";
import { useI18n } from "vue-i18n";
import { ElMessage } from "element-plus";
import { useWebServicePreview } from "@/agent/useWebServicePreview";
import { copyPlainText } from "@/agent/copyText";
import { serviceReason } from "@/api/webServiceErrors";
import { webServiceStorageWarningKey, websitePageAddress } from "@/api/webServices";
import { baseStatus, siteItem, timeLeft } from "./web-services/model";
import { webServicesPanelKey } from "./web-services/panelKey";
import { Clock, Copy, Monitor, OpenExternal, Refresh } from "@/components/icons/lineIcons";
/** A service's page, framed: a conversation's own, or (`unitId`) a standing one. */
const props = withDefaults(defineProps<{ sessionId?: string; serviceId?: string; unitId?: string; active: boolean; openRequest?: number; toolbarTarget?: string }>(), { sessionId: "", serviceId: "" });
const emit = defineEmits<{ openBrowser: [request: { url: string; title: string; sessionId: string; serviceId: string; unitId?: string }] }>();
const { t } = useI18n();
const panel = inject(webServicesPanelKey, null);
// What a card or a tab of the conversation points at may have been kept since: the account's unit answers for it.
const unit = computed(() => props.unitId ?? (props.serviceId ? panel?.unitOfService(props.serviceId)?.id : undefined));
const { record, grant, viewVersion, issue, closeIssue, loading, closing, stale, now, refresh, open, prepareClose } = useWebServicePreview(() => ({ sessionId: props.sessionId, serviceId: props.serviceId, active: props.active, openRequest: props.openRequest, unitId: unit.value }));
const pageAddress = computed(() => grant.value ? websitePageAddress(grant.value) : "");
const canOpen = computed(() => record.value?.state === "ready" && Date.parse(record.value.lease_expires_at) > now.value && !loading.value && !closing.value && !stale.value);
const failureMessage = computed(() => closeIssue.value || (record.value && ["failed", "interrupted", "degraded"].includes(record.value.state) ? serviceReason(record.value.last_error) : "") || issue.value);
const stateWord = computed(() => record.value ? t(`webServicePanel.state.${baseStatus(siteItem(record.value)).key}`) : "");
/** A standing service has no such time. */
const left = computed(() => {
  if (!record.value || unit.value) return "";
  const found = timeLeft(record.value.lease_expires_at, Math.max(now.value, Date.now()));
  return found ? t(`webServicePanel.left.${found.unit}`, { n: found.n }, found.n) : t("webServicePanel.left.over");
});
async function copyAddress() {
  if (!grant.value) return;
  if (await copyPlainText(grant.value.preview_url)) ElMessage.success(t("webServicePanel.action.addressCopied"));
  else ElMessage.error(t("webServicePanel.action.copyFailed"));
}
async function reload() {
  if (canOpen.value) await open(); else await refresh();
}
async function openBrowser() {
  const owner = props.sessionId, service = props.serviceId, standing = unit.value;
  if (!grant.value) await open();
  if (owner !== props.sessionId || service !== props.serviceId || standing !== unit.value || !props.active || !grant.value || !canOpen.value) return;
  emit("openBrowser", { url: grant.value.preview_url, title: record.value?.name || t("webServices.previewTitle"), sessionId: owner || panel?.sessionId.value || "", serviceId: standing ? grant.value.service_id : service, ...(standing ? { unitId: standing } : {}) });
}
defineExpose({ prepareClose });
</script>
<template>
  <section class="website-pane" data-testid="website-preview">
    <Teleport defer :to="toolbarTarget || 'body'" :disabled="!toolbarTarget">
      <header v-if="!toolbarTarget || active" class="website-toolbar" :class="{ 'in-tabstrip': toolbarTarget }">
        <strong v-if="!toolbarTarget" class="website-title">{{ record?.name || t('webServices.previewTitle') }}</strong>
        <span v-if="record && record.state !== 'ready'" class="website-status" :class="record.state" role="status">{{ stateWord }}</span>
        <span v-if="left" class="website-deadline" v-tip="t('webServices.closeHint')" :aria-label="left" tabindex="0">
          <Clock width="14" height="14" />
          <span class="deadline-label">{{ left }}</span>
        </span>
        <button type="button" :disabled="loading || closing" v-tip="t(canOpen ? (grant ? 'webServices.reopen' : 'webServices.open') : 'webServices.refresh')" :aria-label="t(canOpen ? (grant ? 'webServices.reopen' : 'webServices.open') : 'webServices.refresh')" @click="reload">
          <Refresh width="16" height="16" />
        </button>
        <a v-if="grant" class="website-link" :href="pageAddress" target="_blank" rel="noopener noreferrer" v-tip="pageAddress" :aria-label="t('webServices.open')">
          <OpenExternal width="16" height="16" />
        </a>
        <button v-if="grant" type="button" v-tip="t('webServicePanel.action.copyAddress')" :aria-label="t('webServicePanel.action.copyAddress')" @click="copyAddress">
          <Copy width="16" height="16" />
        </button>
        <button type="button" class="native-open" data-testid="website-open-browser" :disabled="!canOpen" v-tip="t('filePreview.htmlOpenBrowser')" :aria-label="t('filePreview.htmlOpenBrowser')" @click="openBrowser">
          <Monitor width="16" height="16" />
          <span class="control-label">{{ t('filePreview.htmlOpenBrowser') }}</span>
        </button>
        <slot name="actions" :record="record" />
      </header>
    </Teleport>
    <p v-if="failureMessage" class="website-preview-error" role="alert">{{ failureMessage }}</p>
    <p v-if="record?.storage_warning" class="website-storage-warning" role="status" data-testid="website-storage-warning">{{ t(webServiceStorageWarningKey(record)) }}</p>
    <p v-if="closing" class="website-preview-notice" role="status">{{ t('webServices.closing') }}</p>
    <p v-if="!grant && !failureMessage" class="website-preview-empty">{{ t(loading ? 'webServices.loading' : record && record.state !== 'ready' ? 'webServices.previewUnavailable' : 'webServices.previewIdle') }}</p>
    <p v-if="grant && record?.state !== 'ready'" class="website-preview-notice" role="status">{{ t('webServices.previewChanged') }}</p>
    <iframe v-if="grant && record?.state === 'ready'" :key="`${grant.grant_id}:${record.generation}:${viewVersion}`" :src="pageAddress" :title="record?.name || t('webServices.previewTitle')" class="website-frame" sandbox="allow-scripts allow-forms" referrerpolicy="no-referrer" />
  </section>
</template>
<style scoped>
.website-pane{display:flex;flex-direction:column;height:100%;min-height:0;width:100%;background:var(--el-bg-color);color:var(--el-text-color-regular)}
.website-toolbar{display:flex;align-items:center;gap:4px;padding:6px 10px;min-width:0;flex:0 0 auto;border-bottom:1px solid var(--el-border-color-light);background:var(--el-bg-color-page)}
.website-toolbar.in-tabstrip{padding:0 2px;border:0;background:transparent;min-height:34px}
.website-status{flex-shrink:0;font-size:var(--pg-font-note);color:var(--el-text-color-secondary)}.website-status.failed,.website-status.interrupted,.website-status.degraded{color:var(--pg-danger-text)}
.website-storage-warning{margin:0;padding:8px 12px;border-bottom:1px solid var(--el-color-warning-light-5);background:var(--el-color-warning-light-9);color:var(--el-color-warning-dark-2);font-size:var(--pg-font-note);line-height:1.6;overflow-wrap:anywhere}
.website-title{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:0.8125rem}.website-deadline{display:inline-flex;align-items:center;gap:5px;font-size:var(--pg-font-note);color:var(--el-text-color-secondary);white-space:nowrap;padding:0 4px}
.website-toolbar button,.website-link{display:inline-flex;align-items:center;justify-content:center;gap:6px;flex-shrink:0;min-width:28px;height:28px;padding:4px;border:0;border-radius:var(--pg-radius-tag);background:transparent;color:var(--el-text-color-regular);cursor:pointer;font:inherit;text-decoration:none;box-sizing:border-box}
.website-toolbar button:hover,.website-link:hover{background:var(--el-fill-color-light)}.website-toolbar button:disabled{opacity:.45;cursor:default}.website-toolbar .native-open{padding:4px 7px;color:var(--pg-accent-text);font-size:var(--pg-font-note)}.control-label{white-space:nowrap}
.website-preview-notice,.website-preview-error{padding:6px 12px;margin:0}.website-preview-notice{font-size:var(--pg-font-note);color:var(--el-text-color-secondary);line-height:1.5}.website-preview-error{font-size:0.75rem;color:var(--pg-danger-text);overflow-wrap:anywhere}.website-preview-empty{padding:24px;font-size:0.8125rem;color:var(--el-text-color-secondary);line-height:1.7}.website-frame{display:block;border:0;width:100%;min-height:0;flex:1;background:white}
@container preview-toolbar (max-width:700px){.in-tabstrip .control-label,.in-tabstrip .deadline-label{display:none}.website-toolbar.in-tabstrip{gap:1px}.website-toolbar.in-tabstrip .native-open{padding:4px}.in-tabstrip .website-deadline{padding:0 3px}}
</style>
