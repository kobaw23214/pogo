<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useAgentPageContext } from "@/agent/page/context";
import type { ComputerDevice } from "@/api/client";
import { applicationSupport, desktopProtocolLevel, canStreamWindow, canUseFullDesktop, canUseDesktopFusion, canControl, canObserve, computerLabel, computerState, canSwitchApps, supportsConnectedControl, supportsDesktopPreview, supportsLiveDecisions, useComputerDirectory } from "@/agent/computers";
import { compatibilityHint, useComputerVision } from "@/agent/computerVision";
import { useComputerApps } from "@/agent/computerApps";
import { studioPathForSection } from "@/agent/studioPresentation";
import { navigateStudio } from "@/api/platform";
import { PgButton, PgIconButton, vTip } from "@/components/base";
import ComputerReceipts from "@/components/ComputerReceipts.vue";
import { Close, Microphone, Monitor, Refresh } from "@/components/icons/lineIcons";
import ComputerControlBar from "./ComputerControlBar.vue";
import DesktopPreview from "./DesktopPreview.vue";
import DiveSpeechControls from "./DiveSpeechControls.vue";
import DiveVoiceBar from "./DiveVoiceBar.vue";

const { t, computer, dive, current, studioAgentId, modelInEffect, pickerModels, busy, sending, studioEntryLoading } = useAgentPageContext();
const { choice, state, visualModel } = computer;
const open = ref(false);
// Exiting starts asynchronous release. Keep Stop in place until the device
// replies, even though the microphone and conversation have already closed.
const finishingDive = ref(false);
watch([() => dive?.active.value, state], ([active, status], [previous]) => {
  if (!status || active) finishingDive.value = false;
  else if (previous) finishingDive.value = true;
}, { flush: "sync" });
const { data, failed, loading, refresh } = useComputerDirectory(open);
const selected = ref("");
const visionModel = ref("");
const device = computed(() => data.value?.devices?.find(d => d.id === selected.value));
const preview = ref(false);
// Another conversation can hold the action lease. That must neither eject
// this viewer nor allow this picker to send a competing computer task.
function previewReady(d?: ComputerDevice) {
  return d?.state === "ready" && supportsDesktopPreview(d);
}
function selectable(d: ComputerDevice) { return canObserve(d) || previewReady(d); }
const canPreview = computed(() => open.value && !failed.value && previewReady(device.value));
watch([selected, () => device.value?.fingerprint, canPreview], () => { preview.value = false; }, { flush: "sync" });
const apps = computed(() => applicationSupport(device.value));
const canStream = computed(() => canStreamWindow(device.value));
const showVision = computed(() => open.value && !failed.value && canStream.value && supportsLiveDecisions(device.value));
const { options: models, failed: modelsFailed, pending: modelsPending, refresh: refreshModels }
  = useComputerVision(showVision, current, modelInEffect, pickerModels);
const receiver = computed(() => {
  if (visionModel.value) return models.value?.find(m => m.id === visionModel.value)?.id;
  return visualModel.value ? modelInEffect.value : undefined;
});
const modelOptions = computed(() => models.value?.map(model => ({ ...model, compatibilityHint: compatibilityHint(model) })));
const compatibility = computed(() => modelOptions.value?.find(model => model.id === receiver.value)?.compatibilityHint);
const visual = computed(() => !!receiver.value && !!device.value?.capabilities?.includes("image"));
const realtime = computed(() => visual.value && canStream.value);
const control = computed(() => canControl(device.value, visual.value));
const continuous = computed(() => realtime.value && supportsLiveDecisions(device.value));
const desktopFusion = computed(() => realtime.value && canUseDesktopFusion(device.value));
const supportsDesktop = computed(() => canUseFullDesktop(device.value));
// Window inspection is a one-view tool within the desktop task. Only older
// clients without a desktop route need an explicit cross-app scope.
const fullDesktop = computed(() => supportsDesktop.value && realtime.value);
const supportsInventory = computed(() => fullDesktop.value && desktopProtocolLevel(device.value) >= 20);
const desktopOverview = computed(() => !supportsDesktop.value && desktopFusion.value && device.value?.desktop_overview === true);
const canSwitch = computed(() => !supportsDesktop.value && realtime.value && canSwitchApps(device.value));
const appTarget = computed(() => open.value && !failed.value && canSwitch.value ? device.value?.id : undefined);
const { options, pending, selected: extraApps, scope, refresh: refreshApps } = useComputerApps(appTarget);
const locked = computed(() => !computer.enabled.value || !!state.value || busy.value || sending.value || studioEntryLoading.value || !modelInEffect.value);
const canSave = computed(() => open.value && !locked.value && !failed.value && canObserve(device.value)
  && (!supportsDesktop.value || realtime.value) && !modelsPending.value && (!visionModel.value || !!receiver.value)
  && (!extraApps.value.length || !!appTarget.value && !!scope.value));

function show() {
  if (locked.value) return;
  selected.value = choice.value?.device || "";
  visionModel.value = choice.value?.vision_model ?? "";
  open.value = true;
}
function choose(id: string) {
  visionModel.value = "";
  selected.value = id;
}
function toggleApp(name: string) {
  if (extraApps.value.includes(name)) extraApps.value = extraApps.value.filter(app => app !== name);
  else if (extraApps.value.length < 3 && options.value?.others.includes(name)) extraApps.value.push(name);
}
const canDive = computed(() => canSave.value && fullDesktop.value && control.value && continuous.value && device.value?.live_control);
function apply(voice = false) {
  const target = device.value;
  if (!target || !canSave.value || !modelInEffect.value || (voice && !canDive.value)) return;
  // Use the dedicated low-latency route for a supported chat model.
  // Never silently choose a different image recipient.
  const model = visionModel.value || (supportsConnectedControl(target) &&
    models.value?.some(m => m.id === receiver.value) ? receiver.value : undefined);
  const level = voice ? desktopProtocolLevel(target) : 0;
  choice.value = { device: target.id, name: target.name, fingerprint: target.fingerprint,
    control: control.value, visual: visual.value, realtime: realtime.value, model: modelInEffect.value,
    ...(fullDesktop.value ? { full_desktop: true } : {}),
    ...(level >= 12 ? { displayCapable: true } : {}),
    ...(level >= 14 ? { playbackCapable: true } : {}),
    ...(voice && canPreview.value ? { previewCapable: true } : {}),
    ...(!fullDesktop.value && scope.value ? { apps: scope.value } : {}),
    ...(model ? { vision_model: model } : {}),
    ...(continuous.value ? { continuous: true } : {}),
    ...(desktopFusion.value ? { desktop_fusion: true } : {}),
    ...(desktopOverview.value ? { desktop_overview: true } : {}) };
  open.value = false;
  if (voice) void dive.start(choice.value);
}
watch([current, modelInEffect], () => { open.value = false; });
watch(locked, value => { if (value) open.value = false; });
watch([open, data], () => {
  if (!open.value || selected.value || failed.value) return;
  const ready = data.value?.devices?.filter(canObserve);
  if (ready?.length === 1) choose(ready[0].id);
  else if (!ready?.length) {
    const viewers = data.value?.devices?.filter(previewReady);
    if (viewers?.length === 1) choose(viewers[0].id);
  }
}, { immediate: true });
watch(device, target => {
  if (target && !showVision.value) visionModel.value = "";
});
watch(options, list => {
  const saved = choice.value;
  if (list && saved?.device === selected.value && saved.apps?.[0] === list.foreground
      && saved.apps.slice(1).every(name => list.others.includes(name))) {
    extraApps.value = saved.apps.slice(1);
  }
});
</script>

<template>
  <div class="computer-bar" :class="{ selected: choice && !dive.active.value, live: state && !finishingDive, voice: dive.active.value }" :data-testid="state ? undefined : 'computer-bar'">
    <!-- Keep the transcript mounted when a task starts, pauses or releases. -->
    <DiveVoiceBar v-if="dive.active.value" />
    <ComputerControlBar v-else-if="choice && state" :inline="finishingDive" />
    <template v-else-if="!state">
      <PgButton size="sm" variant="text" :disabled="locked" aria-haspopup="dialog" @click="show">
        <template #icon><Monitor /></template>{{ t(choice ? "computer.change" : "computer.select") }}
      </PgButton>
      <template v-if="choice">
        <div class="target">
          <bdi>{{ computerLabel(choice) }}</bdi>
          <bdi v-if="choice.apps" class="scope" v-tip="choice.apps.join(' · ')" data-testid="computer-chosen-apps">{{ t("computer.crossApp") }} · {{ choice.apps.join(" · ") }}</bdi>
          <bdi v-if="choice.vision_model" class="scope" v-tip="choice.vision_model" data-testid="computer-chosen-model">{{ choice.vision_model }}</bdi>
          <span v-if="choice.full_desktop" class="overview" data-testid="computer-chosen-desktop">{{ t("computer.fullDesktop") }}</span>
          <span v-else-if="choice.desktop_overview" class="overview" data-testid="computer-chosen-overview">{{ t("computer.desktopOverview") }}</span>
          <span v-if="!choice.control">{{ t("computer.read") }}</span>
        </div>
        <PgIconButton :label="t('common.cancel')" :disabled="sending" @click="choice = null"><Close /></PgIconButton>
      </template>
    </template>
    <el-dialog v-model="open" append-to-body :title="t('computer.select')"
      :width="preview ? 'min(900px, calc(100vw - 24px))' : 'min(480px, calc(100vw - 24px))'" top="8dvh" destroy-on-close @close="preview = false">
      <div class="picker" :class="{ viewing: preview }">
        <div class="row">
          <PgButton size="sm" variant="text" @click="navigateStudio(studioPathForSection('computers'))">{{ t("computer.title") }}</PgButton>
          <PgIconButton :label="t('computer.refresh')" :disabled="loading" @click="refresh"><Refresh /></PgIconButton>
        </div>
        <p v-if="failed" role="alert" class="warn">{{ t("computer.failed") }}</p>
        <p v-else-if="!data" role="status">{{ t("common.loading") }}</p>
        <p v-else-if="!data.devices?.length">{{ t("computer.empty") }}</p>
        <template v-else>
          <div class="devices" role="group" :aria-label="t('computer.title')">
            <div v-for="d in data.devices" :key="d.id">
              <label class="device" :class="{ off: !selectable(d) }">
                <input type="radio" name="computer" :checked="selected === d.id" :disabled="!selectable(d)" @change="choose(d.id)" />
                <bdi>{{ computerLabel(d) }}</bdi>
                <span>{{ t('computer.' + computerState(d)) }}</span>
              </label>
              <ComputerReceipts :device="d" @refresh="refresh" />
            </div>
          </div>
          <DesktopPreview v-if="preview && canPreview && device" :device="device.id" :agent="studioAgentId"
            :capable="canPreview" @close="preview = false" />
          <div v-else-if="device && selectable(device)" class="details">
            <div class="preview-start">
              <PgButton size="sm" :disabled="!canPreview" data-testid="computer-preview" @click="preview = true">
                <template #icon><Monitor /></template>{{ t('desktopPreview.title') }}
              </PgButton>
              <small>{{ t(canPreview ? "desktopPreview.note" : "desktopPreview.upgrade") }}</small>
            </div>
            <template v-if="canObserve(device)">
            <small v-if="!control">{{ t("computer.read") }}</small>
            <div v-if="showVision" class="vision">
              <label class="vision-model">
                <span>{{ t("computer.visionModel") }}</span>
                <select v-model="visionModel" data-testid="computer-vision-model" :disabled="modelsPending">
                  <option value="">{{ visualModel ? t("computer.followModel", { model: modelInEffect }) : t("computer.chooseModel") }}</option>
                  <option v-for="model in modelOptions" :key="model.id" :value="model.id">{{ model.id }} · {{ model.provider }}{{ model.compatibilityHint ? " · " + t(model.compatibilityHint.label) : "" }}</option>
                </select>
              </label>
              <small v-if="modelsPending" role="status">{{ t("common.loading") }}</small>
              <div v-else-if="modelsFailed" class="row warn" role="alert">
                <small>{{ t("computer.modelsFailed") }}</small>
                <PgIconButton :label="t('computer.refreshModels')" @click="refreshModels"><Refresh /></PgIconButton>
              </div>
              <small v-else-if="visionModel && !receiver" class="warn" role="alert">{{ t("computer.noModels") }}</small>
              <small v-else-if="!receiver">{{ t(models?.length ? "computer.needsModel" : "computer.noVision") }}</small>
              <small v-else-if="compatibility" :class="{ overview: compatibility.warning }" role="status" data-testid="computer-model-compatibility">{{ t(compatibility.hint) }}</small>
            </div>
            <small v-if="fullDesktop" class="overview" data-testid="computer-desktop-scope">{{ t("computer.fullDesktopScope", { model: receiver }) }}</small>
            <small v-else-if="desktopOverview" class="overview">{{ t("computer.desktopOverviewScope", { model: receiver }) }}</small>
            <small v-else-if="desktopFusion">{{ t("computer.desktopFusionScope") }}</small>
            <small v-else-if="realtime">{{ t("computer.realtimeScope") }}</small>
            <small v-else-if="!visualModel && !showVision">{{ t("computer.noVision") }}</small>
            <small v-if="supportsInventory" class="overview" data-testid="computer-inventory-scope">{{ t("computer.inventoryScope") }}</small>
            <details v-if="canSwitch" :open="!!choice?.apps && choice.device === selected" class="apps" data-testid="computer-cross-app">
              <summary>{{ t("computer.crossApp") }}<bdi v-if="scope"> · {{ scope.join(" · ") }}</bdi></summary>
              <div class="row">
                <small>{{ t("computer.appSelection") }}</small>
                <PgIconButton :label="t('computer.refreshApps')" :disabled="pending" @click="refreshApps"><Refresh /></PgIconButton>
              </div>
              <p v-if="pending" role="status">{{ t("common.loading") }}</p>
              <p v-else-if="!options" role="alert" class="warn">{{ t("computer.appsUnavailable") }}</p>
              <div v-else class="app-list" role="group" :aria-label="t('computer.crossApp')">
                <span>{{ t("computer.foreground") }} · <bdi>{{ options.foreground }}</bdi></span>
                <PgButton v-for="name in options.others" :key="name" size="sm"
                  :variant="extraApps.includes(name) ? 'solid' : 'outline'" :aria-pressed="extraApps.includes(name)"
                  :disabled="extraApps.length >= 3 && !extraApps.includes(name)" @click="toggleApp(name)">
                  <bdi>{{ name }}</bdi>
                </PgButton>
                <small v-if="!options.others.length" role="status">{{ t("computer.noOtherApp") }}</small>
              </div>
            </details>
            <small v-if="apps === 'upgrade'" class="warn">{{ t("computer.appUpgrade") }}</small>
            <small v-else-if="apps === 'unavailable'">{{ t("computer.appUnavailable") }}</small>
            <small v-if="!supportsDesktop">{{ t(scope ? "computer.crossScope" : desktopFusion ? "computer.desktopTaskScope" : "computer.scope", { model: receiver || modelInEffect }) }}</small>
            <small data-testid="computer-stop-guide">{{ t("computer.stopGuide") }}</small>
            <small v-if="canDive" class="dive-note"><a href="/dive-asr/v2.0.4/NOTICE.txt" target="_blank" rel="noopener noreferrer">SenseVoice</a> · {{ t("dive.note") }}</small>
            </template>
          </div>
        </template>
        <DiveSpeechControls v-if="open && !preview && dive.speech" />
      </div>
      <template #footer>
        <div class="picker-actions">
          <PgButton variant="text" @click="open = false">{{ t("common.cancel") }}</PgButton>
          <PgButton data-testid="dive-start" :disabled="!canDive" :title="t(canDive ? 'dive.note' : 'dive.unavailable')" @click="apply(true)">
            <template #icon><Microphone /></template>{{ t("dive.mode") }}
          </PgButton>
          <PgButton variant="solid" :disabled="!canSave" @click="apply()">{{ t("computer.once") }}</PgButton>
        </div>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.computer-bar, .row, .device, .target, .app-list { display: flex; gap: 8px; align-items: center; }
.computer-bar { flex: none; min-width: 0; font-size: var(--pg-font-aux); }
.computer-bar.selected { padding: 5px 8px; background: var(--el-fill-color-lighter); border-radius: var(--pg-radius-control); }
.computer-bar.voice { display: flex; flex: 1 1 auto; min-height: 0; width: 100%; align-items: stretch; }
.computer-bar.live:not(.voice) { display: none; }
.picker-actions { display: flex; align-items: center; justify-content: flex-end; flex-wrap: wrap; gap: 8px; }
.picker-actions > :first-child { margin-inline-end: auto; }
.picker-actions :deep(.pg-btn) { margin: 0; }
.dive-note a { color: var(--pg-accent-text); }
.dive-note { border-top: 1px solid var(--el-border-color-lighter); padding-top: 10px; }
@media (max-width: 440px) {
  .picker-actions { gap: 6px; }
  .picker-actions :deep(.pg-btn) { padding-inline: 8px; }
}
.target { flex: 1; min-width: 0; flex-wrap: wrap; row-gap: 2px; }
.target bdi { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.target span, .picker p, .device span { color: var(--el-text-color-regular); }
.picker { max-height: 56dvh; overflow-y: auto; overscroll-behavior: contain; font-size: var(--pg-font-ui); }
.picker p { margin: 10px 0; overflow-wrap: anywhere; line-height: 1.55; }
.row { justify-content: space-between; }
.devices { border-block: 1px solid var(--el-border-color-lighter); margin: 8px 0 14px; }
.device { min-height: 42px; padding: 4px 2px; }
.device bdi { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.device.off { color: var(--el-text-color-secondary); }
.device span { font-size: var(--pg-font-aux); }
.details { display: grid; gap: 10px; min-width: 0; }
.preview-start { display: flex; align-items: center; gap: 10px; }
.preview-start .pg-btn { flex: none; }
.picker.viewing { max-height: 65dvh; }
.picker .desktop-preview { height: clamp(190px, 52dvh, 540px); border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); }
.picker .desktop-preview.expanded, .picker .desktop-preview:fullscreen { height: 100%; }
.details small { color: var(--el-text-color-regular); line-height: 1.55; overflow-wrap: anywhere; }
.scope { color: var(--pg-accent-text); }
.target .overview, .details .overview { color: var(--pg-warning-text); }
.apps { border-block: 1px solid var(--el-border-color-lighter); padding-block: 8px; min-width: 0; }
.apps summary { cursor: pointer; overflow-wrap: anywhere; font-weight: 500; line-height: 1.6; }
.apps .row { margin-top: 6px; }
.app-list { flex-wrap: wrap; gap: 6px; margin-block: 6px; }
.app-list span { flex-basis: 100%; font-size: var(--pg-font-aux); overflow-wrap: anywhere; }
.app-list :deep(.pg-btn) { max-width: 100%; height: auto; white-space: normal; overflow-wrap: anywhere; }
.vision-model { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.vision select {
  flex: 1 1 10rem;
  box-sizing: border-box;
  max-width: 100%;
  min-width: 0;
  height: 34px;
  padding-inline: 8px;
  border-radius: var(--pg-radius-control);
  border: 1px solid var(--el-border-color);
  color: var(--el-text-color-primary);
  background: var(--el-bg-color);
  font-size: var(--pg-font-ui);
  text-overflow: ellipsis;
}
.vision select:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.vision .warn small { color: inherit; }
label { cursor: pointer; min-height: 32px; }
input { flex: none; margin: 0; width: 16px; height: 16px; accent-color: var(--el-color-primary); }
.picker .warn { color: var(--pg-danger-text); }
@media(max-width: 600px) {
  .picker > .row { min-height: 44px; padding-inline-end: 6px; }
  .target { flex-direction: column; align-items: flex-start; }
}
</style>
