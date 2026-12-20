<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { formatSize } from "@/agent/fileRows";
import { failureCode, failureDetails, failureText, problemText } from "@/api/webServiceErrors";
import { downloadPackage, webUnitsApi, type ExportKind, type ImportProblem, type UnitVersion, type WebUnit } from "@/api/webUnits";
import { PgButton, toast } from "@/components/base";
import { Download, Package } from "@/components/icons/lineIcons";
import { keepsFiles } from "./model";
import { useServiceWords } from "./useServiceWords";
import { versionName } from "./versionLabel";
import { usePhoneLayout } from "@/agent/phoneLayout";

/**
 * Taking a service out as a package (ui-details 53): its source, or a delivery
 * for somewhere without the platform (the unit line's 2.1); which version, and
 * what does not go with it.
 */
const props = defineProps<{ request: { unit: WebUnit; version?: number } | null }>();
const emit = defineEmits<{ close: [] }>();
const { say, versionWord, locale } = useServiceWords();
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const uid = useId();
const versions = ref<UnitVersion[]>([]), number = ref(0), busy = ref(false), error = ref(""), kind = ref<ExportKind>("source");
/** The version asked for keeps only its record, or is gone, by the time the list came (its row was on an older page): what it is called, and which was chosen instead. */
const instead = ref<{ asked: string; kept: "record" | "gone"; chosen: number } | null>(null);
let ticket = 0, controller: AbortController | undefined;
const open = computed({ get: () => !!props.request, set: value => { if (!value) close(); } });
const chosen = computed(() => versions.value.find(version => version.number === number.value));
/** Why another version than the one asked for is chosen: said for as long as that one is. */
const notice = computed(() => {
  const swap = instead.value, now = chosen.value;
  if (!swap || !now || swap.chosen !== now.number) return "";
  return say(swap.kept === "record" ? "exporting.askedRecord" : "exporting.askedGone", { asked: swap.asked, chosen: versionName(now.label, now.number) });
});
/** A delivery is made of what was built of the version, so one whose build is not kept has nothing to deliver until it is put into use; one with nothing to build delivers its source. */
const deliverable = computed(() => !chosen.value || !chosen.value.builds || !!chosen.value.result);
const kinds = computed(() => [
  { value: "source" as const, icon: Package, title: say("exporting.source"), hint: say("exporting.sourceHint"), size: chosen.value ? formatSize(chosen.value.bytes, locale.value) : "", disabled: false },
  { value: "delivery" as const, icon: Download, title: say("exporting.delivery"), hint: deliverable.value ? say("exporting.deliveryHint") : say("exporting.deliveryNone"), size: "", disabled: !deliverable.value },
]);
const ready = computed(() => !!chosen.value && (kind.value === "source" || deliverable.value));
watch(() => props.request, request => {
  const mine = ++ticket;
  controller?.abort(); versions.value = []; error.value = ""; busy.value = false; kind.value = "source"; instead.value = null;
  if (!request) return;
  number.value = request.version || request.unit.current_version || request.unit.latest_version;
  webUnitsApi.versions(request.unit.id).then(result => {
    if (mine !== ticket) return;
    // Only what keeps its files can be taken along: one that keeps only its record, or its name, is refused (VERSION_RECORD_ONLY).
    const kept = (result.versions ?? []).filter(keepsFiles);
    versions.value = kept;
    // The one asked for has only its record left by now: the one taken when none is asked for.
    if (!kept.some(version => version.number === number.value)) {
      const asked = number.value;
      number.value = [request.unit.current_version, request.unit.latest_version].find(n => kept.some(version => version.number === n)) ?? kept[0]?.number ?? number.value;
      // Said only where a version was asked for and another one is taken; one the list does not have at all is gone.
      const was = (result.versions ?? []).find(version => version.number === asked);
      if (request.version && number.value !== asked) instead.value = { asked: versionName(was?.label, asked), kept: was?.keeps === "record" ? "record" : "gone", chosen: number.value };
    }
  }).catch(cause => { if (mine === ticket) error.value = failureText(cause); });
}, { immediate: true });
function close() { ticket++; controller?.abort(); emit("close"); }
async function exportIt() {
  const request = props.request, mine = ticket, n = number.value, what = kind.value;
  if (!request || busy.value || !n || !ready.value) return;
  busy.value = true; error.value = "";
  const abort = new AbortController(); controller = abort;
  try {
    const name = await downloadPackage(request.unit.id, n, abort.signal, what);
    if (mine !== ticket) return;
    toast(say("exporting.done", { name }));
    emit("close");
  } catch (cause) { if (mine === ticket && !abort.signal.aborted) error.value = what === "delivery" ? deliveryProblem(cause, n) : failureText(cause); }
  finally { if (mine === ticket) busy.value = false; }
}
const names = (value: unknown) => Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : [];
/** Why a delivery could not be made, in the words of taking it out rather than of bringing one in. */
function deliveryProblem(cause: unknown, n: number): string {
  const details = failureDetails(cause);
  switch (failureCode(cause)) {
    case "NO_RESULT": return say("exporting.noResult", { n: typeof details.service_version_label === "string" && details.service_version_label ? details.service_version_label : versionName(versions.value.find(version => version.number === n)?.label, n) });
    case "SECRET_IN_SOURCE": return say("exporting.secrets", { secrets: names(details.secrets).join(", "), files: names(details.files).slice(0, 3).join(", ") });
    case "PACKAGE_REJECTED": {
      const first = Array.isArray(details.problems) ? details.problems[0] as ImportProblem | undefined : undefined;
      return first ? say("exporting.rejected", { reason: [problemText(first).text, problemText(first).about].filter(Boolean).join(" · ") }) : failureText(cause);
    }
    case "RUNNER_CAPACITY": return say("exporting.busyReading");
    case "DELIVERY_UNAVAILABLE": return say("exporting.unavailable");
    default: return failureText(cause);
  }
}
</script>

<template>
  <el-dialog v-model="open" :title="say('exporting.title', { name: request?.unit.name ?? '' })" width="min(456px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" data-testid="web-service-export">
    <div class="kinds" role="radiogroup" :aria-label="say('exporting.kind')">
      <label v-for="choice in kinds" :key="choice.value" class="card" :class="{ on: kind === choice.value, off: choice.disabled }">
        <input v-model="kind" type="radio" class="pg-sr-only" :name="`${uid}-kind`" :value="choice.value" :disabled="choice.disabled || busy" :data-testid="`web-service-export-${choice.value}`" />
        <component :is="choice.icon" class="card-icon" />
        <span class="card-text"><strong>{{ choice.title }}</strong><span>{{ choice.hint }}</span></span>
        <span class="card-size">{{ choice.size }}</span>
      </label>
    </div>
    <div class="which">
      <label :for="`${uid}-version`">{{ say('exporting.which') }}</label>
      <el-select :id="`${uid}-version`" v-model="number" class="select" :disabled="busy || !versions.length" data-testid="web-service-export-version">
        <el-option v-for="version in versions" :key="version.number" :value="version.number" :label="version.current ? say('versionCurrent', { n: versionName(version.label, version.number) }) : versionWord(versionName(version.label, version.number))" />
      </el-select>
    </div>
    <p v-if="notice" class="notice" role="status" data-testid="web-service-export-notice">{{ notice }}</p>
    <p class="hint">{{ say('exporting.without') }}</p>
    <p v-if="busy && kind === 'delivery'" class="hint" role="status">{{ say('exporting.preparing') }}</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <template #footer>
      <PgButton v-if="!phone" @click="close">{{ say('cancel') }}</PgButton>
      <PgButton variant="solid" :loading="busy" :disabled="!ready" data-testid="web-service-export-yes" @click="exportIt">{{ say('exporting.yes') }}</PgButton>
      <PgButton v-if="phone" variant="text" @click="close">{{ say('cancel') }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.kinds { display: flex; flex-direction: column; gap: 8px; }
.card { display: flex; align-items: flex-start; gap: 10px; min-height: 64px; padding: 12px; box-sizing: border-box; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); cursor: pointer; }
.card.on { border-color: var(--el-color-primary); box-shadow: inset 0 0 0 1px var(--el-color-primary); }
.card.off { cursor: default; }
.card.off .card-icon, .card.off strong { color: var(--el-text-color-placeholder); }
.card:has(input:focus-visible) { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.select :deep(.el-select__selected-item) { color: var(--el-text-color-primary); }
.card-icon { flex: none; width: 16px; height: 16px; margin-top: 2px; color: var(--el-text-color-regular); }
.card-text { flex: 1 1 auto; min-width: 0; display: flex; flex-direction: column; font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); }
.card-text strong { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.card-size { flex: none; font-size: var(--pg-font-note); line-height: var(--pg-line-aux); color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; }
.which { display: flex; align-items: center; gap: 12px; margin-top: 14px; color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.select { width: 168px; font-weight: 400; }
.select :deep(.el-select__wrapper) { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.hint { margin: 12px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.notice { margin: 8px 0 0; color: var(--pg-warning-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
</style>
