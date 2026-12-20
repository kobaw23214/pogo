<script setup lang="ts">
import { ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { saveBlob } from "@/api/webUnits";
import PgButton from "./base/PgButton.vue";
import PgIconButton from "./base/PgIconButton.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { staticHTMLPreview } from "./staticHTMLPreview";

const props = defineProps<{ source: string }>();
const { t } = useI18n();
const open = ref(false);
const page = ref("");
watch(() => props.source, () => { open.value = false; });

function preview() {
  page.value = staticHTMLPreview(props.source);
  open.value = true;
}
function download() {
  saveBlob(new Blob([props.source], { type: "application/octet-stream" }), "report.html");
}
</script>

<template>
  <PgButton variant="text" size="sm" data-block-action="html-preview" @click="preview">
    {{ t("htmlArtifact.sandbox") }}
  </PgButton>
  <PgIconButton :label="t('htmlArtifact.download')" :size="28" data-block-action="html-download" @click="download">
    <BlockGlyph name="download" />
  </PgIconButton>
  <el-dialog
    v-if="open" v-model="open" append-to-body destroy-on-close
    :title="t('htmlArtifact.sandbox')" width="min(1200px, 96vw)" top="5vh"
  >
    <p class="preview-note">{{ t("htmlArtifact.staticNote") }}</p>
    <iframe
      v-if="page"
      class="static-page"
      sandbox=""
      referrerpolicy="no-referrer"
      :title="t('htmlArtifact.sandbox')"
      :srcdoc="page"
    />
    <p v-else role="alert">{{ t("htmlArtifact.openFailed") }}</p>
  </el-dialog>
</template>

<style scoped>
.preview-note { margin: 0 0 12px; font-size: var(--pg-font-aux); color: var(--el-text-color-secondary); }
.static-page { display: block; width: 100%; height: 70vh; border: 0; background: white; }
</style>
