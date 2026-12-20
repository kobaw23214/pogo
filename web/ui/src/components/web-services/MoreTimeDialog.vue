<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { formatMoment } from "@/agent/timeText";
import { MAX_WEBSITE_SECONDS, type WebServiceRecord } from "@/api/webServices";
import { PgButton } from "@/components/base";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { usePhoneLayout } from "@/agent/phoneLayout";

/**
 * More time for a service that goes with its conversation: how long it may run
 * from now. Keeping it is the way that does not end; this is for when that is
 * more than is wanted.
 */
const props = defineProps<{ record: WebServiceRecord | null }>();
const emit = defineEmits<{ close: [] }>();
const panel = useWebServicesPanelState();
const { say, locale } = useServiceWords();
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const uid = useId();
const UNITS = [{ value: 60, key: "minutes" }, { value: 3600, key: "hours" }, { value: 86400, key: "days" }] as const;
const amount = ref(1), unit = ref(86400), busy = ref(false), error = ref("");
const open = computed({ get: () => !!props.record, set: value => { if (!value && !busy.value) emit("close"); } });
const seconds = computed(() => Math.round(Number(amount.value) * unit.value));
const valid = computed(() => Number.isSafeInteger(seconds.value) && seconds.value > 0 && seconds.value <= MAX_WEBSITE_SECONDS);
const until = computed(() => valid.value ? formatMoment(panel.sites.now.value + seconds.value * 1000, locale.value) : "");
watch(() => props.record?.service_id, id => {
  if (!id) return;
  error.value = "";
  // What the platform gives a new one, in the largest unit that says it whole.
  const usual = panel.sites.operations.value[id]?.leaseSeconds || panel.sites.defaultLeaseSeconds.value;
  unit.value = usual % 86400 === 0 ? 86400 : usual % 3600 === 0 ? 3600 : 60;
  amount.value = Math.max(1, Math.round(usual / unit.value));
}, { immediate: true });
async function save() {
  const record = props.record;
  if (!record || !valid.value || busy.value) return;
  busy.value = true; error.value = "";
  try {
    await panel.sites.action(record, "renew", seconds.value);
    error.value = panel.sites.actionErrors.value[record.service_id] ?? "";
    if (!error.value) emit("close");
  } finally { busy.value = false; }
}
</script>

<template>
  <el-dialog v-model="open" :title="say('moreTime.title', { name: record?.name ?? '' })" width="min(420px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" :close-on-click-modal="!busy" :close-on-press-escape="!busy" data-testid="web-service-more-time">
    <form novalidate @submit.prevent="save">
      <label class="label" :for="`${uid}-amount`">{{ say('moreTime.label') }}</label>
      <div class="duration">
        <el-input-number :id="`${uid}-amount`" v-model="amount" :min="1" :max="Math.floor(MAX_WEBSITE_SECONDS / unit)" :step="1" step-strictly controls-position="right" :disabled="busy" :aria-describedby="`${uid}-until`" data-testid="web-service-more-time-amount" />
        <el-select v-model="unit" :disabled="busy" :aria-label="say('moreTime.unit')">
          <el-option v-for="option in UNITS" :key="option.value" :value="option.value" :label="say(`moreTime.${option.key}`)" />
        </el-select>
      </div>
      <p :id="`${uid}-until`" class="hint">{{ until ? say('moreTime.until', { time: until }) : say('moreTime.invalid') }}</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </form>
    <template #footer>
      <PgButton v-if="!phone" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
      <PgButton variant="solid" :loading="busy" :disabled="!valid" data-testid="web-service-more-time-save" @click="save">{{ say('moreTime.save') }}</PgButton>
      <PgButton v-if="phone" variant="text" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.label { display: block; margin: 0 0 6px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.duration { display: flex; align-items: center; gap: 8px; }
.duration :deep(.el-input-number) { width: 160px; min-width: 0; }
.duration :deep(.el-select) { width: 112px; flex: none; }
.hint { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
</style>
