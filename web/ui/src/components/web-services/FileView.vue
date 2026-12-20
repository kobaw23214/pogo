<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { copyPlainText } from "@/agent/copyText";
import { formatSize } from "@/agent/fileRows";
import { failureText } from "@/api/webServiceErrors";
import { saveBlob, webUnitsApi, type UnitFileContent, type UnitManifest } from "@/api/webUnits";
import CodeBlock from "@/components/CodeBlock.vue";
import { PgButton, PgIconButton, PgMenu, PgSegmented, toast, type PgMenuEntry } from "@/components/base";
import { Copy, Download, Fail, Link, More } from "@/components/icons/lineIcons";
import ManifestSummary from "./ManifestSummary.vue";
import WorkspaceOpen from "./WorkspaceOpen.vue";
import { MANIFEST } from "./fileTree";
import { useServiceWords } from "./useServiceWords";

/** Read-only contents of a saved version. Editing takes place in the conversation workspace. */
const props = defineProps<{ unitId: string; number: number; path: string; tools: string; draft?: string; historyOnly?: boolean }>();
const { say, locale } = useServiceWords();
const file = shallowRef<UnitFileContent | null>(null), manifest = shallowRef<UnitManifest | null>(null), error = ref(""), text = ref("");
const isManifest = computed(() => props.path === MANIFEST);
const view = ref<"summary" | "source">("summary");
const views = computed(() => [{ value: "summary" as const, label: say("files.summary") }, { value: "source" as const, label: say("files.source") }]);
let ticket = 0, controller: AbortController | undefined;
async function load() {
  const mine = ++ticket, abort = new AbortController();
  controller?.abort(); controller = abort; error.value = "";
  try {
    const [content, version] = await Promise.all([webUnitsApi.file(props.unitId, props.number, props.path, abort.signal), isManifest.value ? webUnitsApi.version(props.unitId, props.number, abort.signal) : undefined]);
    if (mine !== ticket) return;
    file.value = content; manifest.value = version?.manifest ?? null;
    text.value = props.draft ?? content.content;
  } catch (cause) { if (mine === ticket && !abort.signal.aborted) error.value = failureText(cause); }
}
watch(() => [props.unitId, props.number, props.path].join("\n"), () => { file.value = null; manifest.value = null; view.value = "summary"; void load(); }, { immediate: true });
onBeforeUnmount(() => { ticket++; controller?.abort(); });
const readable = computed(() => !!file.value && !file.value.binary && !file.value.too_big);
const summary = computed(() => isManifest.value && view.value === "summary" && !!manifest.value);
const language = computed(() => /\.([A-Za-z0-9]+)$/.exec(props.path)?.[1] ?? props.path.split("/").pop() ?? "");
const about = computed(() => [isManifest.value ? say("files.manifestOnly") : "", file.value ? formatSize(file.value.size, locale.value) : ""].filter(Boolean).join(" · "));

const menu = computed<PgMenuEntry[]>(() => [
  { key: "path", label: say("files.copyPath"), icon: Link },
  { key: "copy", label: say("files.copyText"), icon: Copy, disabled: !readable.value },
  { key: "save", label: say("files.download"), icon: Download, disabled: !readable.value },
]);
async function choose(key: string) {
  if (key === "save") { saveBlob(new Blob([text.value], { type: "text/plain;charset=utf-8" }), props.path.split("/").pop() || "file"); return; }
  const done = await copyPlainText(key === "path" ? props.path : text.value);
  toast(done ? say(key === "path" ? "files.pathCopied" : "files.textCopied") : say("action.copyFailed"), done ? {} : { tone: "error" });
}
</script>

<template>
  <div class="file-view" data-testid="web-service-file">
    <Teleport defer :to="tools">
      <PgSegmented v-if="isManifest && manifest" v-model="view" :options="views" :label="say('files.viewAs')" />
      <PgMenu v-if="file" :items="menu" :label="say('moreNamed', { name: path })" :sheet="path" :cancel-label="say('cancel')" placement="bottom-end" @select="choose">
        <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" :size="28" :label="say('moreNamed', { name: path })" :tip="say('more')"><More /></PgIconButton></template>
      </PgMenu>
    </Teleport>
    <div v-if="!file" class="state" :role="error ? 'alert' : 'status'">
      <template v-if="error"><Fail class="state-fail" /><p class="state-body">{{ error }}</p><PgButton @click="load">{{ say('retry') }}</PgButton></template>
      <span v-else class="pg-sr-only">{{ say('loading') }}</span>
    </div>
    <template v-else>
      <ManifestSummary v-if="summary && manifest && draft === undefined" class="content" :manifest="manifest" />
      <div v-else class="content code" tabindex="0" role="group" :aria-label="path">
        <p v-if="file.binary" class="note">{{ say('versions.binary') }}</p>
        <p v-else-if="file.too_big" class="note">{{ say('files.tooBig') }}</p>
        <p v-else-if="!text" class="note">{{ say('files.emptyFile') }}</p>
        <CodeBlock v-else :code="text" :lang="language" line-numbers plain uncollapsed preserve-trailing-line />
      </div>
      <footer class="foot"><span class="about">{{ about }}</span><WorkspaceOpen v-if="!historyOnly" :unit-id="unitId" /></footer>
    </template>
  </div>
</template>

<style scoped>
.file-view { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.content { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; }
.code:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.note { margin: 0; padding: 16px; color: var(--el-text-color-secondary); }
.foot { flex: none; display: flex; align-items: center; gap: 8px; min-height: 52px; padding: 0 12px 0 16px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); }
.about { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.state { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 200px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-body { max-width: 280px; margin: 8px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
</style>
