<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, useId, watch } from "vue";
import { webUnitsApi, type FileChange, type WorkspaceCopy, type UnitFile } from "@/api/webUnits";
import { failureCode, failureDetails, failureText } from "@/api/webServiceErrors";
import { PgButton } from "@/components/base";
import FileView from "./FileView.vue";
import VersionDiff from "./VersionDiff.vue";
import { useServiceWords } from "./useServiceWords";
import { versionName } from "./versionLabel";

const props = defineProps<{ copy: WorkspaceCopy }>();
const emit = defineEmits<{ close: [] }>();
const { say, versionWord } = useServiceWords();
const tools = useId().replace(/[^a-zA-Z0-9_-]/g, "") + "-latest-tools";
const files = shallowRef<UnitFile[]>([]), differences = shallowRef<FileChange[]>([]);
const selected = ref(""), error = ref(""), diffError = ref(""), loaded = ref(false);
const title = computed(() => props.copy.name + " · " + versionWord(versionName(props.copy.latest_version_label, props.copy.latest_version)));
let ctl: AbortController | undefined;
async function load() {
  ctl?.abort(); const abort = new AbortController(); ctl = abort;
  const c = props.copy; loaded.value = false; error.value = ""; diffError.value = "";
  try {
    const [list, diff] = await Promise.all([
      webUnitsApi.files(c.service_id, c.latest_version, abort.signal),
      webUnitsApi.diff(c.service_id, c.latest_version, c.based_on, "", abort.signal).catch(cause => {
        if (!abort.signal.aborted) diffError.value = baseProblem(cause, c);
        return null;
      }),
    ]);
    if (abort.signal.aborted) return;
    files.value = list.files ?? []; differences.value = diff?.changes ?? [];
    selected.value = ""; loaded.value = true;
  } catch (cause) { if (!abort.signal.aborted) error.value = failureText(cause); }
}
/**
 * Why what changed since the copy was made cannot be shown: the version it was made from is gone, or keeps
 * only its record by now (pogo/docs/design/web-services.md 3.12), which the version page says in these words too.
 */
function baseProblem(cause: unknown, c: WorkspaceCopy): string {
  if (Number((cause as { status?: number }).status) === 404) return say("workspace.baseMissing");
  const details = failureDetails(cause);
  if (failureCode(cause) !== "VERSION_RECORD_ONLY" || details.version !== c.based_on) return failureText(cause);
  return details.kept === "record" ? say("versions.baseRecord", { n: versionName(c.based_on_label, c.based_on) }) : say("workspace.baseMissing");
}
watch(() => [props.copy.service_id, props.copy.latest_version, props.copy.based_on], () => void load(), { immediate: true });
onBeforeUnmount(() => ctl?.abort());
</script>

<template>
  <el-dialog :model-value="true" :title="title" width="min(700px, calc(100vw - 24px))" append-to-body @close="emit('close')">
    <p v-if="error" role="alert">{{ error }} <PgButton size="sm" @click="load">{{ say("retry") }}</PgButton></p>
    <template v-else-if="loaded">
      <div class="actions">
        <el-select v-model="selected" clearable filterable :aria-label="say('tab.files')" :placeholder="say('tab.files')" data-testid="workspace-latest-file">
          <el-option v-for="file in files" :key="file.path" :label="file.path" :value="file.path" />
        </el-select>
        <span :id="tools" />
      </div>
      <FileView v-if="selected" :key="selected" class="preview" :unit-id="copy.service_id" :number="copy.latest_version" :path="selected" :tools="'#' + tools" history-only />
      <div v-else class="differences">
        <p v-if="diffError" role="status">{{ diffError }}</p>
        <p v-else-if="!differences.length">{{ say("versions.sameFiles", { n: versionName(copy.based_on_label, copy.based_on) }) }}</p>
        <VersionDiff v-for="file in differences" :key="file.path" :unit-id="copy.service_id" :version="copy.latest_version" :base="copy.based_on" :path="file.path" :status="file.status" />
      </div>
    </template>
    <p v-else role="status">{{ say("loading") }}</p>
  </el-dialog>
</template>

<style scoped>
.actions { display: flex; align-items: center; gap: 8px; margin-bottom: 8px; }
.preview, .differences { max-height: 58vh; overflow: auto; }
</style>
