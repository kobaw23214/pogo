<script setup lang="ts">
import { computed, ref, watch } from "vue";
import type { UnitVersion } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import type { ServiceItem } from "./model";
import VersionLabelField from "./VersionLabelField.vue";
import { useServiceWords } from "./useServiceWords";
import { useVersionActions } from "./useVersionActions";
import { labelProblem, labelToSend, nextLabel, normalLabel, versionName } from "./versionLabel";
import { usePhoneLayout } from "@/agent/phoneLayout";

/**
 * An earlier version stored again as the newest one (the unit line's 10.1):
 * what the new version is called — the next one of the day unless written
 * over — and nothing else; it is not put into use. On a phone it rises from
 * the bottom, its buttons one under another (ui-details 66).
 */
const props = defineProps<{ request: { item: ServiceItem; version: UnitVersion } | null }>();
const emit = defineEmits<{ close: [] }>();
const { say } = useServiceWords();
const phone = usePhoneLayout();
const actions = useVersionActions(() => props.request!.item);
const label = ref(""), busy = ref(false), error = ref("");
const latest = computed(() => props.request?.item.latestLabel ?? "");
const proposed = computed(() => props.request ? props.request.item.nextLabel || nextLabel(latest.value) : "");
const next = computed(() => labelProblem(label.value, latest.value) ? proposed.value : normalLabel(label.value));
const from = computed(() => props.request ? versionName(props.request.version.label, props.request.version.number) : "");
const shown = computed({ get: () => !!props.request, set: value => { if (!value && !busy.value) emit("close"); } });
watch(() => props.request, request => { if (request) { label.value = proposed.value; error.value = ""; } }, { immediate: true });
async function store() {
  const request = props.request;
  if (!request || busy.value || labelProblem(label.value, latest.value)) return;
  busy.value = true; error.value = "";
  try {
    const done = await actions.copyAs(request.version, labelToSend(label.value, proposed.value));
    if (done === true) emit("close");
    else if (done) error.value = done;
    else emit("close");
  } finally { busy.value = false; }
}
</script>

<template>
  <el-dialog v-model="shown" :title="say('versions.copy')" width="min(420px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" :close-on-click-modal="false" :close-on-press-escape="!busy" data-testid="web-service-copy-version">
    <form v-if="request" novalidate @submit.prevent="store">
      <p class="from">{{ say('versions.copyNote', { n: from }) }}</p>
      <VersionLabelField v-model="label" :latest="latest" :disabled="busy" />
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </form>
    <template #footer>
      <PgButton v-if="!phone" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
      <PgButton variant="solid" :loading="busy" :disabled="!!labelProblem(label, latest)" data-testid="web-service-copy-version-yes" @click="store">{{ say('importing.storeAs', { n: next }) }}</PgButton>
      <PgButton v-if="phone" variant="text" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.from { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
</style>
