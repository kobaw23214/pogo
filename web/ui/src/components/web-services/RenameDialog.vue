<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { failureText } from "@/api/webServiceErrors";
import { webUnitsApi } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import type { ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { usePhoneLayout } from "@/agent/phoneLayout";

/** Another name for a service. Its address, data and settings stay. */
const props = defineProps<{ item: ServiceItem | null }>();
const emit = defineEmits<{ close: [] }>();
const panel = useWebServicesPanelState();
const { say } = useServiceWords();
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const uid = useId();
const name = ref(""), error = ref(""), busy = ref(false);
const input = ref<{ focus(): void; select(): void } | null>(null);
const open = computed({ get: () => !!props.item, set: value => { if (!value && !busy.value) emit("close"); } });
const clean = computed(() => name.value.trim());
const valid = computed(() => !!clean.value && [...clean.value].length <= 80 && !/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/u.test(clean.value));
watch(() => props.item?.key, key => { if (key && props.item) { name.value = props.item.name; error.value = ""; } }, { immediate: true });
async function save() {
  const item = props.item;
  if (!item || !valid.value || busy.value) return;
  if (clean.value === item.name) { emit("close"); return; }
  busy.value = true; error.value = "";
  try {
    if (item.kind === "unit") {
      const config = await webUnitsApi.setConfig(item.id, { name: clean.value });
      if (item.unit) panel.adopt({ ...item.unit, name: config.name });
      emit("close");
    } else if (item.site) {
      await panel.sites.action(item.site, "rename", clean.value);
      error.value = panel.sites.actionErrors.value[item.id] ?? "";
      if (!error.value) emit("close");
    }
  } catch (cause) { error.value = failureText(cause); }
  finally { busy.value = false; }
}
</script>

<template>
  <el-dialog v-model="open" :title="say('rename.title')" width="min(420px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" :close-on-click-modal="!busy" :close-on-press-escape="!busy" data-testid="web-service-rename" @opened="input?.select()">
    <form novalidate @submit.prevent="save">
      <label class="label" :for="`${uid}-name`">{{ say('newService.name') }}</label>
      <el-input :id="`${uid}-name`" ref="input" v-model="name" maxlength="80" :disabled="busy" :aria-describedby="`${uid}-hint`" data-testid="web-service-rename-name" />
      <p :id="`${uid}-hint`" class="hint">{{ say('rename.hint') }}</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </form>
    <template #footer>
      <PgButton v-if="!phone" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
      <PgButton variant="solid" :loading="busy" :disabled="!valid" data-testid="web-service-rename-save" @click="save">{{ say('save') }}</PgButton>
      <PgButton v-if="phone" variant="text" :disabled="busy" @click="emit('close')">{{ say('cancel') }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.label { display: block; margin: 0 0 6px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.hint { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
</style>
