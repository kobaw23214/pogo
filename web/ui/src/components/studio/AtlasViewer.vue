<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { ChevronLeft, ChevronRight, Close } from "@/components/icons/lineIcons";
import { atlasImages } from "./landingMotionConfig";

const { t } = useI18n();
const dialog = ref<HTMLDialogElement | null>(null);
const index = ref(0);
const current = computed(() => atlasImages[index.value]);
const name = computed(() => t("atlasUI." + current.value.id));

function open(id: string) {
  const at = atlasImages.findIndex((image) => image.id === id);
  if (at < 0) return;
  index.value = at;
  dialog.value?.showModal();
}
function step(by: number) {
  index.value = (index.value + by + atlasImages.length) % atlasImages.length;
}
defineExpose({ open });
</script>

<template>
  <dialog
    ref="dialog"
    :aria-label="t('studioEntry.atlas')"
    @click.self="dialog?.close()"
    @keydown.left.prevent="step(-1)"
    @keydown.right.prevent="step(1)"
  >
    <div class="print">
      <header>
        <span>{{ t("studioEntry.atlas") }}</span>
        <button type="button" autofocus :aria-label="t('atlasUI.dismiss')" @click="dialog?.close()"><Close /></button>
      </header>
      <div class="image" role="img" :aria-label="name" :class="current.id"></div>
      <footer>
        <button type="button" :aria-label="t('atlasUI.prev')" @click="step(-1)"><ChevronLeft /></button>
        <span aria-live="polite"
          >{{ name }} <small>{{ index + 1 }} / {{ atlasImages.length }}</small></span
        >
        <button type="button" :aria-label="t('atlasUI.next')" @click="step(1)"><ChevronRight /></button>
      </footer>
    </div>
  </dialog>
</template>

<style scoped>
dialog {
  margin: auto;
  padding: 0;
  border: none;
  width: min(92vw, 680px, calc(100dvh - 134px));
  background: var(--paper);
  color: var(--ink);
  overscroll-behavior: contain;
}
dialog::backdrop {
  background: #112524a6;
}
.print {
  padding: 0 15px;
}
header,
footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding-block: 6px;
}
header {
  color: #49635d;
  font-size: 0.8125rem;
  letter-spacing: 0.05em;
}
footer span {
  font: 1.125rem var(--serif);
}
small {
  color: #45625c;
  font: 0.75rem var(--mono);
  margin-left: 8px;
}
button {
  border: 0;
  width: 42px;
  height: 42px;
  padding: 10px;
  color: inherit;
  background: transparent;
  cursor: pointer;
}
button:hover {
  color: var(--blue);
  background: #e5e9df;
}
button:focus-visible {
  outline: 2px solid var(--blue);
}
svg {
  width: 100%;
  height: 100%;
}
.image {
  aspect-ratio: 1;
  background: url("../../assets/studio/scientific-atlas.webp") no-repeat 0 0 / 300% 200%;
}
.wave {
  background-position: 50% 0;
}
.shell {
  background-position: 100% 0;
}
.mountain {
  background-position: 0 100%;
}
.iris {
  background-position: 50% 100%;
}
.leaf {
  background-position: 100% 100%;
}
</style>
