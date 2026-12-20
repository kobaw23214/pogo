<script setup lang="ts">
import { onBeforeUnmount } from "vue";
import { useI18n } from "vue-i18n";
import PgIconButton from "@/components/base/PgIconButton.vue";
import { toast } from "@/components/base/toast";
import { announce } from "@/a11y/announce";
import BlockGlyph from "./BlockGlyph.vue";
import { createCopyFeedback, writeClipboard, type CopyPayload } from "./copyFeedback";
import type { BlockGlyphName } from "./blockGlyphs";

/**
 * The copy action of a content block (ui-details 06): a 28 square icon whose
 * name shows on hover. Once it has copied, the icon is a tick and the word
 * "已复制" stands beside it, both in the success ink; a second and a half
 * later it is a copy button again.
 *
 * `content` is read when the button is pressed, not when it is drawn, so a
 * block that is still streaming copies what is there at that moment — and a
 * table can build its two clipboard flavours only when asked.
 *
 * A copy that fails says so in a toast: a button that silently does nothing
 * sends the reader back to the page to find out what they pasted.
 */
const props = withDefaults(
  defineProps<{
    /** The text, or a function that returns the text or both flavours. */
    content: string | (() => string | CopyPayload);
    /** The action's name: "复制代码", "复制表格". */
    label: string;
    /** The resting icon. A diagram copies its source, so it wears the code glyph. */
    glyph?: BlockGlyphName;
  }>(),
  { glyph: "copy" },
);

const { t } = useI18n();
const feedback = createCopyFeedback();
const copied = feedback.copied;

async function copy() {
  const value = typeof props.content === "function" ? props.content() : props.content;
  const ok = await writeClipboard(typeof value === "string" ? { text: value } : value);
  if (!ok) {
    toast(t("contentBlock.copyFailed"), { tone: "error" });
    return;
  }
  feedback.flash();
  announce(t("common.copied"));
}

onBeforeUnmount(feedback.dispose);
</script>

<template>
  <span class="block-copy" :class="{ 'is-copied': copied }">
    <!-- Seen, not read out: the announcer has already said it once. -->
    <span v-if="copied" class="block-copied" aria-hidden="true">{{ t("common.copied") }}</span>
    <PgIconButton :label="copied ? t('common.copied') : label" :size="28" :tip="copied ? false : undefined" data-block-action="copy" @click="copy">
      <BlockGlyph :name="copied ? 'check' : glyph" />
    </PgIconButton>
  </span>
</template>

<style scoped>
.block-copy {
  display: inline-flex;
  align-items: center;
  /* Eight between the word and the tick, as the board draws it. */
  gap: 8px;
}

.block-copied {
  color: var(--pg-block-ok, var(--pg-success-text));
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  white-space: nowrap;
}

/* The tick keeps the success ink under the pointer too. */
.block-copy.is-copied :deep(.pg-iconbtn),
.block-copy.is-copied :deep(.pg-iconbtn:hover) {
  color: var(--pg-block-ok, var(--pg-success-text));
}
</style>
