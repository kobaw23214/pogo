<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from "vue";
import { useI18n } from "vue-i18n";
import { computerApi, type ComputerDevice } from "@/api/client";
import { applicationSupport, canObserve, canSwitchApps, computerLabel, computerState, pairingFields, requiresReceiptCheck, useComputerDirectory } from "@/agent/computers";
import { confirmAction, PgButton, PgEmpty, PgField, PgIconButton, PgSegmented, toast } from "@/components/base";
import ComputerReceipts from "@/components/ComputerReceipts.vue";
import { ChevronDown, Clock, Download, Monitor, Refresh } from "@/components/icons/lineIcons";

const { t, locale } = useI18n();
const visible = ref(true);
const controller = new AbortController();
onBeforeUnmount(() => { visible.value = false; controller.abort(); });
const { data, failed, loading, refresh } = useComputerDirectory(visible);
const code = ref("");
const fingerprint = ref("");
const name = ref("");
const adding = ref(false);
const submitting = ref(false);
const removing = ref("");
const notice = ref("");
const fields = computed(() => pairingFields(code.value, fingerprint.value, name.value));
const canAdd = computed(() => !!data.value?.enabled && !failed.value && !adding.value && !submitting.value);
const pairForm = ref<HTMLFormElement>();
function add() {
  if (!canAdd.value) return;
  clear();
  adding.value = true;
  void nextTick(() => {
    pairForm.value?.scrollIntoView({ block: "nearest" });
    pairForm.value?.querySelector("input")?.focus();
  });
}
defineExpose({ canAdd, add });

type Filter = "all" | "online" | "available";
const filter = ref<Filter>("all");
const devices = computed(() => {
  const all = data.value?.devices ?? [];
  return {
    all,
    online: all.filter(d => d.state !== "offline"),
    available: all.filter(d => canObserve(d)),
  };
});
const filters = computed(() => (["all", "online", "available"] as const).map(value => ({
  value, label: t("computer." + value) + " · " + devices.value[value].length,
})));
const dateTime = computed(() => new Intl.DateTimeFormat(locale.value, {
  month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit",
}));

function eventLabel(row: NonNullable<ComputerDevice["history"]>[number]) {
  switch (row.state) {
    case "active": return t("computer.running");
    case "paused": return t("computer.paused");
    case "resumed": return t("computer.resumed");
    case "stopped": return t(row.status === "USER_TAKEOVER" ? "computer.takenOver" : "computer.ended");
    case "action": {
      switch (row.action) {
        case "type": case "insert": case "set_value": return t("computer.write");
        case "invoke": return t("computer.invoke");
        case "move": case "click": case "double_click": case "right_click": case "drag": case "point": return t("computer.point");
        case "wheel": case "scroll": return t("computer.scroll");
        case "press": case "hotkey": return t("computer.keyboard");
        case "switch_app": return t("computer.switch_app");
        case "watch": return t("computer.watch");
        case "check": return t("computer.check");
        case "uncheck": return t("computer.uncheck");
        case "select": return t("computer.selectItem");
        case "focus": return t("computer.focus");
      }
    }
  }
  return t("computer.act");
}
function outcome(status: string) {
  return t(status === "verified" ? "computer.confirmed"
    : status === "not_executed" ? "computer.notExecuted" : "computer.review");
}
function writable(device: ComputerDevice) {
  return !requiresReceiptCheck(device) && device.capabilities.some(c => ["set_value", "scroll", "invoke", "point"].includes(c));
}

function taskState(state: string) {
  switch (state) {
    case "pausing": case "paused": case "resuming": case "stopping": return t("computer." + state);
    default: return t("computer.task");
  }
}

// Older hosts omit the product field. Never relabel a previously published installer.
const product = computed(() => {
  const value = data.value?.client_product;
  return value === "AwesomeDive" || value === "PogoConnect" ? value : "PogoDive";
});
const productName = computed(() => product.value === "PogoDive" ? "Pogo Dive" :
  product.value === "PogoConnect" ? "Pogo Connect" : "AwesomeDive");
const downloading = ref(false);
async function download() {
  if (downloading.value || !data.value?.windows_download || failed.value) return;
  downloading.value = true;
  try {
    const zip = await computerApi.downloadWindows(controller.signal);
    if (controller.signal.aborted) return;
    const link = document.createElement("a");
    const version = data.value?.client_version;
    link.download = version && /^[0-9.]+$/.test(version)
      ? product.value + '-' + version + '-win-x64.zip' : product.value + '-win-x64.zip';
    link.href = URL.createObjectURL(zip);
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 60_000);
  } catch {
    if (visible.value) toast(t("computer.downloadFailed"), { tone: "error" });
  } finally {
    downloading.value = false;
  }
}
function clear() {
  code.value = fingerprint.value = name.value = notice.value = "";
  adding.value = false;
}
async function pair() {
  if (!fields.value || submitting.value || !data.value?.enabled || failed.value) return;
  submitting.value = true;
  notice.value = "";
  try {
    await computerApi.approve(fields.value);
    if (!visible.value) return;
    clear();
    notice.value = "paired";
    await refresh();
  } catch {
    notice.value = "pairFailed";
  } finally {
    submitting.value = false;
  }
}
async function forget(device: ComputerDevice) {
  if (removing.value || failed.value || !await confirmAction({
    title: t("computer.forgetTitle"), body: t("computer.forgetBody", { name: computerLabel(device) }),
    confirm: t("computer.forget"), cancel: t("common.cancel"), danger: true, sheet: true,
  }) || !visible.value || failed.value || removing.value || !data.value?.devices.some(d => d.id === device.id)) return;
  removing.value = device.id;
  try {
    await computerApi.forget(device.id);
    if (visible.value) await refresh();
  } catch {
    if (visible.value) toast(t("computer.failed"), { tone: "error" });
  } finally {
    removing.value = "";
  }
}
</script>
<template>
  <div class="computers" data-testid="computers-page">
    <section class="directory" :aria-label="t('computer.devices')">
      <div class="filters">
        <PgSegmented v-if="data && !failed" v-model="filter" :options="filters" :label="t('computer.filter')" />
        <PgIconButton :label="t('computer.refresh')" :disabled="loading" @click="refresh"><Refresh /></PgIconButton>
      </div>
      <p v-if="failed" role="alert" class="problem">{{ t("computer.failed") }}</p>
      <p v-else-if="!data" role="status">{{ t("common.loading") }}</p>
      <template v-if="data">
        <form v-if="adding" ref="pairForm" class="pairing" autocomplete="off" @submit.prevent="pair">
          <h2>{{ t("computer.add") }}</h2>
          <p>{{ t("computer.step") }}</p>
          <dl>
            <div><dt>{{ t("computer.endpoint") }}</dt><dd><code>{{ data.endpoint }}</code></dd></div>
            <div><dt>{{ t("computer.serverPin") }}</dt><dd><code>{{ data.server_fingerprint }}</code></dd></div>
          </dl>
          <div class="fields">
            <PgField v-slot="{ id }" :label="t('computer.code')">
              <el-input :id="id" v-model="code" maxlength="12" :disabled="submitting" :spellcheck="false" autocomplete="off" />
            </PgField>
            <PgField v-slot="{ id }" :label="t('computer.pin')">
              <el-input :id="id" v-model="fingerprint" maxlength="24" :disabled="submitting" :spellcheck="false" autocomplete="off" />
            </PgField>
            <PgField v-slot="{ id }" :label="t('computer.alias')">
              <el-input :id="id" v-model="name" maxlength="40" :disabled="submitting" autocomplete="off" />
            </PgField>
          </div>
          <footer>
            <PgButton :disabled="submitting" @click="clear">{{ t("common.cancel") }}</PgButton>
            <PgButton type="submit" variant="solid" :loading="submitting" :disabled="!fields || failed">{{ t("computer.pair") }}</PgButton>
          </footer>
        </form>
        <p v-if="notice" :class="{problem: notice === 'pairFailed'}" role="status">{{ t('computer.' + notice) }}</p>
        <template v-if="!failed">
          <PgEmpty v-if="!devices.all.length && !adding && !notice" :icon="Monitor" :body="t('computer.empty')" />
          <PgEmpty v-else-if="devices.all.length && !devices[filter].length" :icon="Monitor" :body="t('computer.noMatch')" />
          <article v-for="device in devices[filter]" :key="device.id" class="pc" data-testid="computer-device">
            <header>
              <span class="display" aria-hidden="true"><Monitor /></span>
              <div class="identity">
                <h2><bdi>{{ device.name }}</bdi></h2>
                <code>{{ device.fingerprint.slice(0, 12).toUpperCase() }}</code>
              </div>
              <span class="state" :class="computerState(device)">{{ t("computer." + computerState(device)) }}</span>
            </header>
            <div v-if="device.capabilities.length" class="features">
              <template v-if="device.managed">
                <span data-testid="management-state">{{ t("computer.managementOnline") }}</span>
                <span data-testid="control-state">{{ t(device.control_connected ? "computer.controlOpen" : "computer.controlIdle") }}</span>
              </template>
              <span>{{ t(writable(device) ? "computer.controlCap" : "computer.read") }}</span>
              <span v-if="device.capabilities.includes('image')">{{ t("computer.imageCap") }}</span>
              <code v-if="device.client_version">{{ device.client_version }}</code>
            </div>
            <p v-if="applicationSupport(device) === 'upgrade'" class="fine warn">{{ t("computer.appUpgrade") }}</p>
            <p v-else-if="applicationSupport(device) === 'unavailable'" class="fine">{{ t("computer.appUnavailable") }}</p>
            <p v-else-if="canSwitchApps(device)" class="fine">{{ t("computer.crossHint") }}</p>
            <div v-if="device.active" class="current">
              <strong>{{ taskState(device.active.state) }}</strong>
              <bdi>{{ device.active.agent }}</bdi>
              <span v-if="device.active.last_action">{{ outcome(device.active.last_action) }}</span>
            </div>
            <ComputerReceipts :device="device" @refresh="refresh" />
            <details class="history">
              <summary>
                <Clock aria-hidden="true" />{{ t("computer.history") }}<ChevronDown aria-hidden="true" />
              </summary>
              <template v-if="device.history?.length">
                <p class="fine">{{ t("computer.historyNote") }}</p>
                <ol>
                  <li v-for="(row, i) in device.history.slice(0, 20)" :key="i">
                    <time>{{ dateTime.format(row.at) }}</time>
                    <span>{{ eventLabel(row) }}</span>
                    <span v-if="row.state === 'action' && row.status" :class="{ warn: row.status !== 'verified' }">{{ outcome(row.status) }}</span>
                  </li>
                </ol>
              </template>
              <p v-else class="fine">{{ t("computer.noHistory") }}</p>
            </details>
            <PgButton class="forget" variant="text" size="sm" danger :loading="removing === device.id"
              :disabled="!!removing" :aria-label="t('computer.forgetTitle', { name: device.name })" @click="forget(device)">
              {{ t("computer.forget") }}
            </PgButton>
          </article>
        </template>
      </template>
    </section>
    <aside class="guide">
      <h2>{{ t("computer.setup") }}</h2>
      <div v-if="data?.windows_download" class="client">
        <p>{{ productName }} <bdi>{{ data.client_version }}</bdi></p>
        <PgButton :disabled="failed" :loading="downloading" @click="download">
          <template #icon><Download /></template>{{ t("computer.download") }}
        </PgButton>
      </div>
      <p>{{ t("computer.guide") }}</p>
      <p>{{ t("computer.stopGuide") }}</p>
      <p>{{ t("computer.autoHint") }}</p>
      <p>{{ t("computer.appHint") }}</p>
      <p>{{ t("computer.taskHint") }}</p>
      <details v-if="data && !adding && !failed" class="server">
        <summary>{{ t("computer.server") }}<ChevronDown aria-hidden="true" /></summary>
        <dl>
          <div><dt>{{ t("computer.endpoint") }}</dt><dd><code>{{ data.endpoint }}</code></dd></div>
          <div><dt>{{ t("computer.serverPin") }}</dt><dd><code>{{ data.server_fingerprint }}</code></dd></div>
        </dl>
      </details>
    </aside>
  </div>
</template>
<style scoped>
.computers {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(260px, 29%);
  align-items: start;
  gap: 28px;
  max-width: 1120px;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}
.directory, .guide, .pairing { display: grid; gap: 16px; min-width: 0; }
header, footer, .filters, .current, .features, li { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.filters { justify-content: space-between; }
.filters :deep(.pg-seg) { max-width: 100%; overflow-x: auto; }
h2, p, dl, dd, ol { margin: 0; }
h2 { font-size: 1rem; font-weight: 600; overflow-wrap: anywhere; }
p { color: var(--el-text-color-regular); line-height: 1.65; }
.problem { color: var(--pg-danger-text); }
.pairing, .pc, .guide { box-sizing: border-box; padding: 18px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-bubble); }
.guide { background: var(--el-fill-color-lighter); font-size: var(--pg-font-aux); }
.client { display: grid; justify-items: start; gap: 8px; }
.client :deep(.pg-btn) { max-width: 100%; white-space: normal; height: auto; min-height: 32px; }
dl { display: grid; gap: 10px; padding: 10px 12px; background: var(--el-bg-color); border-radius: var(--pg-radius-control); }
.pairing dl, .display { background: var(--el-fill-color-light); }
dt, code, .fine, li, .current, .features, summary { font-size: var(--pg-font-aux); }
dt, time, .fine, .identity code { color: var(--el-text-color-secondary); }
code { font-family: var(--pg-mono); overflow-wrap: anywhere; user-select: all; }
.fields { display: grid; grid-template-columns: 1fr 1.35fr 1fr; gap: 14px; }
footer { justify-content: flex-end; }
.pc { display: grid; min-width: 0; grid-template-columns: minmax(0,1fr) auto; gap: 12px; }
.pc > :not(.forget):not(.history) { grid-column: 1 / -1; }
header { gap: 12px; }
.display { width: 42px; height: 42px; border-radius: var(--pg-radius-control); display: grid; place-items: center; }
.display svg { width: 22px; height: 22px; }
.identity { flex: 1; min-width: 100px; display: grid; gap: 2px; }
.features { flex-wrap: wrap; gap: 6px; }
.features span, .features code { padding: 2px 8px; color: var(--el-text-color-regular); background: var(--el-fill-color-lighter); border-radius: var(--pg-radius-control); }
.current { overflow-wrap: anywhere; padding: 9px 12px; border-radius: var(--pg-radius-control); background: var(--el-color-primary-light-9); }
.state { display: inline-flex; gap: 6px; align-items: center; font-size: var(--pg-font-aux); }
.state::before { content: ""; width: 7px; height: 7px; border-radius: 50%; background: var(--el-text-color-placeholder); }
.ready::before { background: var(--el-color-success); }
.busy::before { background: var(--el-color-warning); }
.warn { color: var(--pg-warning-text); }
summary { display: flex; align-items: center; gap: 6px; cursor: pointer; list-style: none; min-height: 28px; }
summary::-webkit-details-marker { display: none; }
summary svg { width: 14px; height: 14px; flex: none; }
details[open] summary svg:last-child { transform: rotate(180deg); }
.server { border-top: 1px solid var(--el-border-color-light); padding-top: 10px; }
.server summary { justify-content: space-between; }
.server dl { margin-top: 8px; }
.history { grid-column: 1; min-width: 0; }
.history summary { width: fit-content; }
.history .fine { margin: 10px 0; }
.forget { justify-self: end; grid-column: 2; align-self: start; }
ol { padding: 0; list-style: none; }
li { padding: 7px 0; border-top: 1px solid var(--el-border-color-lighter); }
time { font-variant-numeric: tabular-nums; }
@media(max-width: 980px) {
  .computers { grid-template-columns: minmax(0,1fr); }
  .guide { gap: 10px; }
}
@media(max-width: 680px) {
  .computers { gap: 18px; }
  .pairing, .pc, .guide { padding: 14px; }
  .fields, .pc { grid-template-columns: minmax(0,1fr); }
  .forget { grid-column: 1; justify-self: start; }
  .filters :deep(.pg-seg__item) { padding: 0 7px; }
  .fields :deep(input) { font-size: 1rem; }
}
</style>
