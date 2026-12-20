<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from "vue";
import { useI18n } from "vue-i18n";
import { Icon } from "@iconify/vue/offline";
import { Check, Close, Copy, Lightning } from "@/components/icons/lineIcons";
import { PgIconButton } from "@/components/base";
import type { MessageInputPart } from "@/api/types";
import { inputPartsText } from "@/agent/shortcutStructure";
import { copyPlainText } from "@/agent/copyText";
import ShortcutContent from "./ShortcutContent.vue";
import { starterIconFor } from "@/components/starterIcons";
import { shortcutLanguage } from "./shortcutPresentation";

/**
 * What a shortcut holds, as a card (ui-details 47): a 44-high head with its
 * icon, title, format and copy (and close, in a popover), the content, and a
 * line saying that what was referenced is the content as it was then. The
 * reference in the message box opens it; so do the information library's
 * previews and the editor's nested cards.
 */
const props = defineProps<{ title: string; content: string; icon?: string; language?: string; parts?: MessageInputPart[]; closable?: boolean }>();
const emit = defineEmits<{ close: [] }>();
const { t } = useI18n();
const copyText = computed(() => props.parts?.length ? inputPartsText(props.parts) : props.content);
const iconName = computed(() => starterIconFor(props.icon));
const language = computed(() => shortcutLanguage(props.language));
/** The format, for code only: prose says nothing about it. */
const formatName = computed(() => (props.parts?.length || language.value === "text" || language.value === "markdown" ? "" : t(`shortcuts.languages.${language.value}`)));
const copyState = ref<"" | "copied" | "failed">("");
let resetTimer: ReturnType<typeof setTimeout> | undefined;
async function copy() {
  clearTimeout(resetTimer);
  copyState.value = (await copyPlainText(copyText.value)) ? "copied" : "failed";
  resetTimer = setTimeout(() => { copyState.value = ""; }, 2500);
}
onBeforeUnmount(() => clearTimeout(resetTimer));
</script>

<template>
  <div class="shortcut-details" data-testid="shortcut-details">
    <header class="shortcut-details-heading">
      <span class="sd-mark" aria-hidden="true"><Icon v-if="iconName" :icon="iconName" /><Lightning v-else /></span>
      <strong class="sd-title">{{ title }}</strong>
      <span v-if="formatName" class="sd-format">{{ formatName }}</span>
      <PgIconButton :size="28" :label="t(copyState === 'copied' ? 'shortcuts.copied' : 'shortcuts.copy')" class="sd-copy" :class="{ copied: copyState === 'copied' }" data-testid="shortcut-details-copy" @click.stop="copy"><Check v-if="copyState === 'copied'" /><Copy v-else /></PgIconButton>
      <PgIconButton v-if="closable" :size="28" :label="t('shortcuts.close')" @click="emit('close')"><Close /></PgIconButton>
    </header>
    <div class="shortcut-details-body" tabindex="0" :aria-label="title" data-testid="shortcut-reference-body"><ShortcutContent :parts="parts" :content="content" :language="language" /></div>
    <footer class="shortcut-details-foot">
      <span v-if="copyState === 'failed'" class="sd-error" role="status">{{ t('shortcuts.copyFailed') }}</span>
      <span v-else>{{ t('shortcuts.snapshotHint') }}</span>
    </footer>
  </div>
</template>

<style scoped>
.shortcut-details { display: flex; flex-direction: column; box-sizing: border-box; width: 100%; max-width: 100%; min-width: 0; min-height: 0; max-height: var(--shortcut-details-max-height, none); color: var(--el-text-color-primary); white-space: normal; text-align: left; }
.shortcut-details-heading { flex: none; display: flex; align-items: center; gap: 8px; min-height: 44px; padding: 0 8px 0 14px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.shortcut-details-heading :deep(.pg-iconbtn:not(:hover)) { color: var(--el-text-color-secondary); }
.sd-mark { flex: none; display: inline-flex; width: 16px; height: 16px; color: var(--el-text-color-regular); }
.sd-mark :deep(svg) { width: 16px; height: 16px; }
.sd-title { flex: 1 1 auto; min-width: 0; font-weight: 600; overflow-wrap: anywhere; }
.sd-format { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sd-copy.copied { color: var(--pg-success-text); }
.shortcut-details-body { flex: 0 1 auto; min-height: 0; min-width: 0; max-width: 100%; overflow: auto; overscroll-behavior: contain; padding: 12px 16px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); user-select: text; white-space: normal; overflow-wrap: anywhere; outline: none; }
.shortcut-details-body:focus-visible { box-shadow: inset 0 0 0 2px var(--el-color-primary); }
.shortcut-details-body :deep(.bar) { display: none; }
.shortcut-details-body :deep(.code-block) { box-sizing: border-box; min-width: 0; max-width: 100%; margin: -12px -16px; border: 0; border-radius: 0; background: transparent; }
.shortcut-details-body :deep(.body) { min-width: 0; max-width: 100%; overflow: visible; }
.shortcut-details-body :deep(pre) { box-sizing: border-box; min-width: 0; max-width: 100%; white-space: pre-wrap; overflow-wrap: anywhere; }
/* CodeBlock renders each logical line as a flex row. Its .txt normally keeps
   preformatted code on one line; resetting only pre does not override that. */
.shortcut-details-body :deep(.row) { min-width: 0; max-width: 100%; }
.shortcut-details-body :deep(.txt) { flex: 1 1 auto; min-width: 0; max-width: 100%; white-space: pre-wrap; overflow-wrap: anywhere; }
.shortcut-details-foot { flex: none; display: flex; align-items: center; min-height: 36px; padding: 0 14px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sd-error { color: var(--pg-danger-text); }
</style>
