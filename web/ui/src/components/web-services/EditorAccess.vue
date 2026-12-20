<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { webUnitsApi, type UnitEditors } from "@/api/webUnits";
import { failureText } from "@/api/webServiceErrors";
import { PgButton } from "@/components/base";
import { usePhoneLayout } from "@/agent/phoneLayout";
import { useServiceWords } from "./useServiceWords";

const props = defineProps<{ unitId: string }>();
const { say } = useServiceWords();
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const roster = shallowRef<UnitEditors | null>(null), editing = ref(false), busy = ref(false);
const chosen = ref<string[]>([]), error = ref(""), unavailable = ref(false);
let request = 0, ctl: AbortController | undefined;
async function load() {
  const token = ++request;
  ctl?.abort(); const abort = new AbortController(); ctl = abort;
  try {
    const next = await webUnitsApi.editors(props.unitId, abort.signal);
    if (token !== request) return;
    roster.value = next; chosen.value = (next.editors ?? []).map(person => person.id); error.value = ""; unavailable.value = false;
  } catch (cause) {
    if (token !== request || abort.signal.aborted) return;
    if (Number((cause as { status?: number }).status) === 404) { unavailable.value = true; editing.value = false; }
    else error.value = failureText(cause);
  }
}
watch(() => props.unitId, () => { roster.value = null; editing.value = false; unavailable.value = false; void load(); }, { immediate: true });
onBeforeUnmount(() => { request++; ctl?.abort(); });
const people = computed(() => [...new Map([...(roster.value?.editors ?? []), ...(roster.value?.available ?? [])].map(person => [person.id, person])).values()]);
const changed = computed(() => {
  const ids = (roster.value?.editors ?? []).map(person => person.id);
  return ids.length !== chosen.value.length || chosen.value.some(id => !ids.includes(id));
});
async function save() {
  if (busy.value || !roster.value || !changed.value) return;
  const token = request, id = props.unitId;
  busy.value = true; error.value = "";
  try {
    const next = await webUnitsApi.setEditors(id, roster.value.revision, [...chosen.value]);
    if (token === request) { roster.value = next; editing.value = false; }
  } catch (cause) {
    if (token !== request) return;
    if (Number((cause as { status?: number }).status) === 409) {
      await load();
      if (id === props.unitId && !error.value) error.value = say("workspace.editorsChanged");
    } else error.value = failureText(cause);
  } finally { busy.value = false; }
}
function edit() {
  chosen.value = (roster.value?.editors ?? []).map(person => person.id);
  editing.value = true;
  if (!roster.value) void load();
}
</script>

<template>
  <div v-if="!unavailable" class="access" data-testid="web-service-editors">
    <span v-if="roster?.editors?.length" class="names">{{ roster.editors.map(person => person.username).join(", ") }}</span>
    <PgButton size="sm" :disabled="!roster && !error" @click="edit">{{ say("workspace.manageEditors") }}</PgButton>
    <span v-if="error && !editing" role="alert">{{ error }}</span>
    <el-dialog v-model="editing" :title="say('workspace.manageEditors')" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" width="min(410px, calc(100vw - 24px))" :close-on-click-modal="!busy" :close-on-press-escape="!busy" :show-close="!busy">
      <p>{{ say("workspace.editorRights") }}</p>
      <fieldset v-if="roster" :disabled="busy">
        <legend class="pg-sr-only">{{ say("workspace.manageEditors") }}</legend>
        <label v-for="person in people" :key="person.id"><input v-model="chosen" type="checkbox" :value="person.id">{{ person.username }}</label>
        <span v-if="!people.length">{{ say("workspace.noAccounts") }}</span>
      </fieldset>
      <p v-if="error" role="alert">{{ error }} <PgButton v-if="!roster" size="sm" @click="load">{{ say("retry") }}</PgButton></p>
      <template #footer>
        <PgButton v-if="!phone" :disabled="busy" @click="editing = false">{{ say("cancel") }}</PgButton>
        <PgButton variant="solid" :disabled="!changed || busy" :loading="busy" data-testid="web-service-editors-save" @click="save">{{ say("save") }}</PgButton>
        <PgButton v-if="phone" variant="text" :disabled="busy" @click="editing = false">{{ say("cancel") }}</PgButton>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.access { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; margin-top: 8px; }
.names { overflow-wrap: anywhere; }
fieldset { margin: 0; padding: 0; border: 0; max-height: 50vh; overflow: auto; }
label { display: flex; align-items: center; gap: 8px; min-height: 32px; }
</style>
