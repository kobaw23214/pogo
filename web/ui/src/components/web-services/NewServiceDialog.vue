<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitProfile } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import { languageName } from "./model";
import VersionLabelField from "./VersionLabelField.vue";
import { labelProblem, labelToSend, nextLabel } from "./versionLabel";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { usePhoneLayout } from "@/agent/phoneLayout";

/**
 * A new service (ui-details 50): what it is called and what it is written in.
 * It starts from the smallest program of its kind, its first version called
 * today's first (v26.11.30-rc.1) unless written over; once it is made, its page shows it being built
 * and started.
 */
const open = defineModel<boolean>({ required: true });
const panel = useWebServicesPanelState();
const { say } = useServiceWords();
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const uid = useId();
const name = ref(""), kind = ref(""), busy = ref(false), error = ref(""), label = ref("");
/** What the first version is called unless written over: the first of the day the dialog opened on (versionLabel.ts). */
const proposed = ref("");
const nameInput = ref<{ focus(): void } | null>(null);

/** The kinds whose smallest program has to be built first. */
const BUILT = ["java-web", "go-web"];
const keyOf = (row: UnitProfile) => `${row.profile} ${row.version}`;
const off = (row: UnitProfile) => BUILT.includes(row.profile) && !row.build;
const kinds = computed(() => panel.platform.value?.profiles ?? []);
const chosen = computed(() => kinds.value.find(row => keyOf(row) === kind.value));
const valid = computed(() => !!name.value.trim() && [...name.value.trim()].length <= 80 && !!chosen.value && !off(chosen.value) && !labelProblem(label.value));
watch(open, now => {
  if (!now) return;
  name.value = ""; error.value = ""; proposed.value = nextLabel(); label.value = proposed.value;
  kind.value = kinds.value.filter(row => !off(row)).map(keyOf)[0] ?? "";
}, { immediate: true });
async function create() {
  const row = chosen.value;
  if (!valid.value || !row || busy.value) return;
  busy.value = true; error.value = "";
  try {
    const unit = await webUnitsApi.create({ name: name.value.trim(), profile: row.profile, version: row.version, agent: panel.agentId.value, label: labelToSend(label.value, proposed.value) });
    panel.adopt(unit);
    open.value = false;
    panel.go({ kind: "unit", id: unit.id, tab: "versions" });
    void panel.start(unit.id);
  } catch (cause) { error.value = failureText(cause); }
  finally { busy.value = false; }
}
</script>

<template>
  <el-dialog v-model="open" :title="say('newService.title')" width="min(480px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" :close-on-click-modal="!busy" :close-on-press-escape="!busy" data-testid="web-service-new" @opened="nameInput?.focus()">
    <form novalidate @submit.prevent="create">
      <label class="label" :for="`${uid}-name`">{{ say('newService.name') }}</label>
      <el-input :id="`${uid}-name`" ref="nameInput" v-model="name" maxlength="80" :disabled="busy" data-testid="web-service-new-name" />
      <fieldset class="kinds">
        <legend class="label">{{ say('newService.kind') }}</legend>
        <p v-if="!kinds.length" class="hint">{{ say('newService.noKinds') }}</p>
        <div class="grid">
          <label v-for="row in kinds" :key="keyOf(row)" class="kind" :class="{ on: kind === keyOf(row), off: off(row) }">
            <input v-model="kind" type="radio" :name="`${uid}-kind`" :value="keyOf(row)" :disabled="off(row) || busy" />
            <span class="kind-name">{{ languageName(row.profile, row.version) }}</span>
            <span v-if="off(row)" class="kind-note">{{ say('newService.noBuild') }}</span>
          </label>
        </div>
      </fieldset>
      <VersionLabelField v-model="label" :disabled="busy" />
      <p class="hint">{{ say('newService.hint') }}</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </form>
    <template #footer>
      <PgButton v-if="!phone" :disabled="busy" @click="open = false">{{ say('cancel') }}</PgButton>
      <PgButton variant="solid" :loading="busy" :disabled="!valid" data-testid="web-service-new-create" @click="create">{{ say('newService.create') }}</PgButton>
      <PgButton v-if="phone" variant="text" :disabled="busy" @click="open = false">{{ say('cancel') }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.label { display: block; margin: 0 0 6px; padding: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.kinds { margin: 16px 0 0; padding: 0; border: 0; min-width: 0; }
.grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.kind { display: flex; align-items: center; gap: 10px; height: 40px; padding: 0 12px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); cursor: pointer; }
.kind:hover:not(.off) { border-color: var(--el-border-color-hover); }
.kind.on { border-color: var(--pg-solid); }
.kind.off { border-color: var(--el-border-color-extra-light); background: var(--el-fill-color-extra-light); color: var(--el-text-color-placeholder); cursor: default; }
.kind:has(:focus-visible) { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.kind input { flex: none; width: 16px; height: 16px; margin: 0; accent-color: var(--pg-solid); outline: none; }
.kind-name { flex: 1 1 auto; min-width: 0; }
.kind-note { flex: none; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.hint { margin: 12px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
@media (max-width: 599px) { .grid { grid-template-columns: minmax(0, 1fr); } .kind { height: 44px; } }
</style>
