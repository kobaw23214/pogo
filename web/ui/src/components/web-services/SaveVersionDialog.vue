<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { failureCode, failureDetails, failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitVersion } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import { itemVersionName, shortPath, type ServiceItem } from "./model";
import VersionLabelField from "./VersionLabelField.vue";
import { labelProblem, labelToSend, nextLabel, normalLabel, versionName } from "./versionLabel";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { usePhoneLayout } from "@/agent/phoneLayout";

/**
 * Storing what was changed in the panel as the next version (ui-details 52):
 * one line that says what was changed, which is then the version's name, what
 * the version is called (the next one of the day unless written over), and
 * whether to put it into use at once.
 */
const props = defineProps<{ item: ServiceItem; open: boolean; base: number; files: Record<string, string>; builds: boolean }>();
const emit = defineEmits<{ close: []; stored: [version: UnitVersion] }>();
const panel = useWebServicesPanelState();
const { say } = useServiceWords();
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const uid = useId();
const note = ref(""), activate = ref(true), busy = ref(false), error = ref(""), label = ref("");
/**
 * Somebody stored a version meanwhile: which, what it and the one this was stored onto are called, as the refusal calls
 * them (the panel, once it has heard of the newer one, may know the other by no name of its own), and which files it
 * changed that were changed here too. `baseKept`: the version this began with keeps only its record, or its name, by now
 * (pogo/webunit/records.go): what changed since cannot be told, and that is what is said, not that other files were changed.
 */
const newer = ref<{ latest: number; latestLabel: string; baseLabel: string; both: string[]; baseKept: "" | "record" | "name" } | null>(null);
const input = ref<{ focus(): void } | null>(null);
const shown = computed({ get: () => props.open, set: value => { if (!value && !busy.value) emit("close"); } });
const onto = computed(() => newer.value?.latest ?? props.base);
/** What the versions are called (versionLabel.ts): the newest there is, and the one this one would be unless it is called otherwise. */
const latest = computed(() => newer.value?.latestLabel || props.item.latestLabel);
const proposed = computed(() => newer.value ? nextLabel(newer.value.latestLabel) : props.item.nextLabel || nextLabel(props.item.latestLabel));
/** What it will be called, as the title and the sentences say it: what is written where it will do. */
const next = computed(() => labelProblem(label.value, latest.value) ? proposed.value : normalLabel(label.value));
const paths = computed(() => Object.keys(props.files));
const free = computed(() => !props.item.activation && !panel.unitBusy.value[props.item.id]);
watch(() => props.open, now => { if (now) { note.value = ""; error.value = ""; newer.value = null; activate.value = free.value; label.value = proposed.value; } }, { immediate: true });
const consequence = computed(() => {
  if (!activate.value) return say("saving.later", { n: next.value });
  if (props.builds) return props.item.version ? say("saving.builds", { current: props.item.versionLabel }) : say("saving.buildsFirst");
  return props.item.version ? say("saving.swaps", { current: props.item.versionLabel }) : say("saving.starts");
});
async function store() {
  if (busy.value || !paths.value.length || labelProblem(label.value, latest.value)) return;
  busy.value = true; error.value = "";
  const base = onto.value;
  try {
    const version = await webUnitsApi.edit(props.item.id, { base, note: note.value.trim(), label: labelToSend(label.value, proposed.value), files: paths.value.map(path => ({ path, content: props.files[path] })), deleted: [] });
    const wanted = activate.value && free.value;
    if (props.item.unit) panel.adopt({ ...props.item.unit, latest_version: Math.max(props.item.unit.latest_version, version.number), ...(version.label ? { latest_version_label: version.label, next_version_label: nextLabel(version.label) } : {}) });
    emit("stored", version);
    emit("close");
    if (wanted) void panel.activate(props.item.id, version.number);
  } catch (cause) {
    const details = failureDetails(cause);
    if (failureCode(cause) === "VERSION_STALE" && typeof details.latest === "number") {
      const changed = Array.isArray(details.changed) ? details.changed.filter((path): path is string => typeof path === "string") : [];
      // What was written for this one stays; the next one after the newer one, where nothing was.
      const kept = label.value !== proposed.value;
      newer.value = { latest: details.latest, latestLabel: typeof details.latest_label === "string" && details.latest_label ? details.latest_label : versionName(undefined, details.latest),
        baseLabel: typeof details.base_label === "string" && details.base_label ? details.base_label : itemVersionName(props.item, typeof details.base === "number" ? details.base : base),
        both: paths.value.filter(path => changed.includes(path)), baseKept: details.base_kept === "record" || details.base_kept === "name" ? details.base_kept : "" };
      if (!kept) label.value = proposed.value;
      panel.loadSoon();
    } else error.value = failureText(cause);
  } finally { busy.value = false; }
}
</script>

<template>
  <el-dialog v-model="shown" :title="say('saving.title', { n: next })" width="min(420px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" :close-on-click-modal="false" :close-on-press-escape="!busy" data-testid="web-service-save" @opened="input?.focus()">
    <form novalidate @submit.prevent="store">
      <label class="label" :for="`${uid}-note`">{{ say('saving.what') }}</label>
      <el-input :id="`${uid}-note`" ref="input" v-model="note" maxlength="200" :placeholder="say('saving.placeholder', { file: shortPath(paths[0] ?? '', 24) })" :disabled="busy" data-testid="web-service-save-note" />
      <VersionLabelField v-model="label" :latest="latest" :disabled="busy" />
      <label class="check"><input v-model="activate" type="checkbox" :disabled="busy || !free" /><span>{{ say('saving.activate') }}</span></label>
      <p class="hint">{{ free ? consequence : say('saving.busy') }}</p>
      <div v-if="newer" class="newer" role="alert">
        <p>{{ say('saving.newer', { latest: newer.latestLabel, base: newer.baseLabel }) }}</p>
        <p v-if="newer.both.length">{{ say('saving.newerSame', { latest: newer.latestLabel, files: newer.both.slice(0, 4).map(path => shortPath(path, 30)).join(say('listSeparator')) }) }}</p>
        <p v-else-if="newer.baseKept">{{ say(newer.baseKept === 'record' ? 'versions.baseRecord' : 'versions.baseGone', { n: newer.baseLabel }) }}</p>
        <p v-else>{{ say('saving.newerOther') }}</p>
      </div>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </form>
    <template #footer>
      <PgButton v-if="!phone" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
      <PgButton variant="solid" :loading="busy" :disabled="!!labelProblem(label, latest)" data-testid="web-service-save-yes" @click="store">{{ newer ? say('saving.onto', { n: newer.latestLabel }) : say(activate ? (builds ? 'saving.andBuild' : 'saving.andSwap') : 'saving.only') }}</PgButton>
      <PgButton v-if="phone" variant="text" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.label { display: block; margin: 0 0 6px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.check { display: flex; align-items: center; gap: 8px; margin-top: 12px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); cursor: pointer; }
.check input { flex: none; width: 16px; height: 16px; margin: 0; accent-color: var(--pg-solid); }
.hint { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.newer { margin-top: 10px; padding: 8px 10px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--pg-warning-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.newer p { margin: 0; }
.newer p + p { margin-top: 2px; }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
</style>
