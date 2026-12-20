<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import { FitScreen, FullScreen } from "@/components/icons/lineIcons";
import VueJsonPretty from "vue-json-pretty";
import "vue-json-pretty/lib/styles.css";
import { PgButton, PgIconButton, PgSegmented, toast } from "@/components/base";
import { IconChevronDown, IconChevronRight } from "./icons";
import type { ModelServiceStore } from "./useModelService";

/**
 * providers.json itself, for what the form has no control for (aliases,
 * prices, helper models) and for a file the form cannot read. Folded away
 * until asked for: most visits never need it.
 *
 * Two faces over one text: a tree for reading, the source for editing. An
 * edit here makes the text what a save sends; leaving the editor rebuilds the
 * form above from it, so the two never show different worlds for long.
 */
const props = defineProps<{ store: ModelServiceStore }>();
const open = defineModel<boolean>("open", { default: false });

const { t } = useI18n();
const {
  path, parseError, rawBehind, rawFullscreen, onRawKeydown, rawView, rawParsed, showRawPretty, rawText,
  lastEdited, rowsFromRaw, downloadSample,
} = props.store;

const bodyId = useId();
const views = computed(() => [
  { value: "pretty" as const, label: t("settingsDialog.viewPretty") },
  { value: "source" as const, label: t("settingsDialog.viewSource") },
]);

/** The form above follows the text once the editor is left. */
function syncForm() {
  if (lastEdited.value === "raw") rowsFromRaw();
}

// ── Import a providers.json from disk into the editor ──
const fileInput = ref<HTMLInputElement | null>(null);

async function onImportFile(e: Event) {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = ""; // allows picking the same file again after a failure
  if (!file) return;
  const text = await file.text().catch(() => "");
  try {
    // Parsed here only to reject a non-JSON file before it overwrites the
    // editor; the strict rules (unknown fields, dangling references) stay the
    // server's, applied on save — the same ones a restart would apply.
    JSON.parse(text);
  } catch {
    toast(t("settingsDialog.importBadFile"), { tone: "error" });
    return;
  }
  rawText.value = text;
  syncForm();
  toast(t("settingsDialog.imported"), { tone: "success" });
}
</script>

<template>
  <section class="cfg-panel" data-anchor="config">
    <button type="button" class="cfg-row raw__row" :aria-expanded="open" :aria-controls="bodyId" @click="open = !open">
      <component :is="open ? IconChevronDown : IconChevronRight" class="cfg-row__chevron" />
      <span class="cfg-row__name">{{ t("modelSettings.rawFile") }}</span>
      <span class="cfg-fold__note">{{ t("modelSettings.rawFileNote") }}</span>
    </button>
    <div v-if="open" :id="bodyId" class="raw__body">
      <p v-if="parseError" class="raw__note is-bad" role="alert">{{ t("modelSettings.rawBroken") }}</p>
      <!-- The text is the file on disk; form edits are not in it until saved,
           and it says so rather than pretending. -->
      <p v-else-if="rawBehind" class="raw__note">{{ t("settingsDialog.rawBehindNote") }}</p>
      <div class="raw__bar">
        <code class="raw__path">{{ path }}</code>
        <span class="cfg-space" />
        <PgButton variant="text" size="sm" @click="fileInput?.click()">{{ t("settingsDialog.importFile") }}</PgButton>
        <PgButton variant="text" size="sm" @click="downloadSample">{{ t("settingsDialog.sampleFile") }}</PgButton>
      </div>
      <!-- The file's two faces share one box and one text, so the change
           count and the save path are the same whichever is showing. -->
      <div class="raw__wrap" :class="{ 'is-full': rawFullscreen }" tabindex="-1" @keydown="onRawKeydown">
        <div class="raw__tools">
          <PgSegmented v-model="rawView" :options="views" :label="t('modelSettings.rawFile')" />
          <PgIconButton
            :size="28"
            :label="rawFullscreen ? t('settingsDialog.exitFullscreen') : t('settingsDialog.fullscreen')"
            tip-placement="bottom"
            @click="rawFullscreen = !rawFullscreen"
          >
            <FitScreen v-if="rawFullscreen" /><FullScreen v-else />
          </PgIconButton>
        </div>
        <vue-json-pretty v-if="showRawPretty" class="raw__pretty" :data="rawParsed.data" :show-length="true" :show-icon="true" />
        <textarea
          v-else
          v-model="rawText"
          class="raw__editor"
          spellcheck="false"
          :aria-label="t('modelSettings.rawFile')"
          @change="syncForm"
        />
      </div>
      <input ref="fileInput" type="file" accept="application/json,.json" hidden @change="onImportFile" />
    </div>
  </section>
</template>

<style scoped>
.raw__row {
  border-top: 0;
}

.raw__body {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 20px 20px;
  border-top: 1px solid var(--el-border-color-extra-light);
  background: var(--el-fill-color-extra-light);
}

.raw__note {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.raw__note.is-bad {
  color: var(--pg-danger-text);
}

.raw__bar {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.raw__path {
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  text-overflow: ellipsis;
  white-space: nowrap;
  user-select: text;
}

/* The wrapper holds the editor and its tools. .is-full lifts the box out of
   the page to cover the viewport, and the tools float to its corner. */
.raw__wrap {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.raw__wrap:focus {
  outline: none;
}

.raw__wrap.is-full {
  position: fixed;
  inset: 0;
  z-index: var(--pg-z-popup);
  padding: 12px;
  background: var(--el-bg-color);
}

.raw__tools {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
}

.raw__editor,
.raw__pretty {
  box-sizing: border-box;
  width: 100%;
  min-height: 320px;
  padding: 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-note);
  line-height: 1.55;
}

.raw__editor {
  resize: vertical;
  outline: none;
}

.raw__editor:focus {
  border-color: var(--el-border-color-hover);
  box-shadow: var(--pg-ring);
}

.raw__pretty {
  overflow: auto;
}

.raw__wrap.is-full .raw__editor,
.raw__wrap.is-full .raw__pretty {
  flex: 1;
  min-height: 0;
  resize: none;
}

/* The tree, re-tokened onto the skin: the library's defaults are light-only,
   the syntax colours here are the same ramp the code viewer uses. */
.raw__pretty.vjs-tree {
  color: var(--el-text-color-primary);
}

.raw__pretty :deep(.vjs-tree-node:hover),
.raw__pretty :deep(.vjs-tree-node.is-highlight) {
  background-color: var(--el-fill-color-light);
}

.raw__pretty :deep(.vjs-key) {
  color: var(--pg-syn-keyword);
}

.raw__pretty :deep(.vjs-value-string) {
  color: var(--pg-syn-string);
}

.raw__pretty :deep(.vjs-value-number) {
  color: var(--pg-syn-number);
}

.raw__pretty :deep(.vjs-value-boolean),
.raw__pretty :deep(.vjs-value-null),
.raw__pretty :deep(.vjs-value-undefined) {
  color: var(--pg-syn-type);
}

.raw__pretty :deep(.vjs-colon),
.raw__pretty :deep(.vjs-tree-brackets),
.raw__pretty :deep(.vjs-carets),
.raw__pretty :deep(.vjs-node-index) {
  color: var(--el-text-color-secondary);
}

.raw__pretty :deep(.vjs-comment) {
  color: var(--pg-syn-comment);
}
</style>
