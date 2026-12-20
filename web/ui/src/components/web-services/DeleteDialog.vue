<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { formatSize } from "@/agent/fileRows";
import { webUnitsApi, type UnitUsage } from "@/api/webUnits";
import { PgButton, toast } from "@/components/base";
import type { ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { usePhoneLayout } from "@/agent/phoneLayout";

/** Deleting a service (ui-details 27, 51): what is lost, what is not, and a way to take the source out first. Focus starts on 取消. */
const props = defineProps<{ item: ServiceItem | null }>();
const emit = defineEmits<{ close: []; export: [item: ServiceItem] }>();
const panel = useWebServicesPanelState();
const { say, locale } = useServiceWords();
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const usage = ref<UnitUsage | null>(null), busy = ref(false), error = ref("");
const cancel = ref<InstanceType<typeof PgButton> | null>(null);
let ticket = 0;
const open = computed({ get: () => !!props.item, set: value => { if (!value && !busy.value) emit("close"); } });
watch(() => props.item?.key, key => {
  const mine = ++ticket;
  usage.value = null; error.value = "";
  if (!key || props.item?.kind !== "unit") return;
  // How much there is to lose, if it can be said in time; the sentence stands without it.
  webUnitsApi.usage(props.item.id).then(value => { if (mine === ticket) usage.value = value; }).catch(() => {});
}, { immediate: true });
const body = computed(() => {
  if (props.item?.kind !== "unit") return say("remove.siteBody");
  const versions = usage.value?.source.versions, bytes = usage.value?.storage?.data_bytes;
  return versions && bytes !== undefined ? say("remove.unitBody", { n: versions, size: formatSize(bytes, locale.value) }, versions) : say("remove.unitBodyPlain");
});
async function remove() {
  const item = props.item;
  if (!item || busy.value) return;
  busy.value = true; error.value = "";
  try {
    const done = item.kind === "unit" ? await panel.removeUnit(item.id) : !!item.site && await panel.sites.remove(item.site);
    if (done) { emit("close"); return; }
    const said = item.kind === "unit" ? panel.unitProblems.value[item.id] ?? "" : panel.sites.deleteErrors.value[item.id] ?? "";
    // Not over, but under way: the list says so, and the same can be asked again there.
    if (item.kind === "site" && panel.sites.deleting.value[item.id]) { toast(`${item.name}${say("colon")}${said}`); emit("close"); return; }
    error.value = said;
  } finally { busy.value = false; }
}
</script>

<template>
  <el-dialog v-model="open" :title="say('remove.title', { name: item?.name ?? '' })" width="min(420px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" :close-on-click-modal="!busy" :close-on-press-escape="!busy" data-testid="web-service-delete" @opened="cancel?.$el?.focus()">
    <p class="body">{{ body }}</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <template #footer>
      <!-- Standing, the one at risk is on top, outlined red, not dark; focus still starts on 取消. -->
      <template v-if="phone">
        <PgButton danger :loading="busy" data-testid="web-service-delete-yes" @click="remove">{{ say('remove.yes') }}</PgButton>
        <PgButton v-if="item?.kind === 'unit' && item.latest > 0" :disabled="busy" @click="item && emit('export', item)">{{ say('remove.exportFirst') }}</PgButton>
        <PgButton ref="cancel" variant="text" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
      </template>
      <template v-else>
        <PgButton v-if="item?.kind === 'unit' && item.latest > 0" class="first" variant="text" :disabled="busy" @click="item && emit('export', item)">{{ say('remove.exportFirst') }}</PgButton>
        <PgButton ref="cancel" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
        <PgButton danger :loading="busy" data-testid="web-service-delete-yes" @click="remove">{{ say('remove.yes') }}</PgButton>
      </template>
    </template>
  </el-dialog>
</template>

<style scoped>
.body { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); overflow-wrap: anywhere; }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.first { margin-right: auto; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
</style>
