<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import BlockCopy from "./blocks/BlockCopy.vue";
import BlockFrame from "./blocks/BlockFrame.vue";
import BlockRepair from "./blocks/BlockRepair.vue";
import { useBlockRepair, type BlockCheck } from "./blocks/blockRepair";
import { mathCandidates } from "./blocks/mathFixes";
import CodeBlock from "./CodeBlock.vue";
import { loadMath, MAX_MATH_SOURCE_LENGTH, renderMath } from "./markdownMath";

// A ```math block — or a displayed $$…$$ formula KaTeX refused, which
// MarkdownView lifts out of an answer's prose to be mended here — in the frame
// every content block shares (ui-details 06): "公式" in the header and a copy
// icon beside it. How the formula is typeset, and when KaTeX is fetched, is
// markdownMath's business; what is typeset is decided as for every drawn block
// (blocks/blockRepair.ts): the formula as written, the formula out of the
// delimiters a model put around it (mathFixes), or the formula a model wrote
// again once the answer was complete.
const props = defineProps<{
  source: string;
  /** The answer is complete: a broken formula may be sent to be written again. */
  settled?: boolean;
  /** The conversation the formula belongs to; absent where nothing is sent. */
  conversation?: string | null;
  /** The answer stopped inside the block: its fence was never closed. */
  cut?: boolean;
}>();
const { t } = useI18n();

/** KaTeX's verdict: the typeset formula, or its message. A null formula: KaTeX could not be fetched, and the source stands in. */
function typeset(text: string): BlockCheck<string | null> {
  try {
    return { ok: true, value: renderMath(text, true) };
  } catch (cause) {
    const message = cause instanceof Error ? cause.message : String(cause);
    return { ok: false, error: message, detail: message };
  }
}
function checkFormula(text: string): BlockCheck<string | null> | Promise<BlockCheck<string | null>> {
  // Nothing to mend, or more than markdownMath will typeset at all.
  if (!text.trim() || text.length > MAX_MATH_SOURCE_LENGTH) return { ok: false, error: "", final: true };
  const verdict = typeset(text);
  // KaTeX is on its way: the verdict waits for it.
  return verdict.ok && verdict.value === null ? loadMath().then(() => typeset(text)) : verdict;
}
const repair = useBlockRepair({
  kind: "math",
  source: () => props.source,
  settled: () => props.settled ?? true,
  conversation: () => props.conversation,
  check: checkFormula,
  fixes: mathCandidates,
  cut: () => !!props.cut,
});

// Typeset again whenever KaTeX arrives: renderMath reads the engine, so this
// runs once more when it comes.
const html = computed(() => {
  if (repair.phase !== "drawn") return null;
  try {
    return renderMath(repair.text, true);
  } catch {
    return null;
  }
});
</script>

<template>
  <!-- A formula KaTeX refuses holds its place while a model writes it again,
       and is otherwise shown as what it is: the reason, and the source. No
       frame around a frame. -->
  <BlockRepair
    v-if="repair.phase === 'waiting' || repair.phase === 'failed'"
    v-model:open="repair.sourceOpen"
    class="math-card"
    :state="repair.phase"
    :label="t('contentBlock.formula')"
    :source="source"
    lang="latex"
    :hint="t(repair.waitsForAnswer ? 'blockRepair.afterAnswer.math' : 'blockRepair.hint.math')"
    :reason="t('mathBlock.failed')"
    :detail="repair.error"
    :retryable="repair.canRetry"
    :unavailable="repair.unavailable"
    :cut="cut"
    @retry="repair.retry()"
  />
  <BlockFrame v-else class="math-card" :label="t('contentBlock.formula')" :aria-label="t('mathBlock.label')">
    <template v-if="repair.phase === 'drawn' && repair.how !== 'source'" #status>
      <BlockRepair v-model:open="repair.sourceOpen" :state="repair.how === 'model' ? 'redrawn' : 'fixed'" />
    </template>
    <template #actions>
      <!-- What is typeset, which is what a corrected formula now is. -->
      <BlockCopy :content="() => repair.text" :label="t('mathBlock.copy')" />
    </template>
    <div v-if="html === null" class="math-content math-pending" aria-busy="true"><code>{{ repair.text || source }}</code></div>
    <div v-else class="math-content" tabindex="0" :aria-label="t('mathBlock.scrollLabel')" v-html="html" />
    <CodeBlock v-if="repair.sourceOpen" class="original-source" :code="source" lang="latex" :collapsed-height="240" />
  </BlockFrame>
</template>

<style scoped>
.math-content {
  overflow-x: auto;
  overflow-y: hidden;
  padding: 24px;
  color: var(--el-text-color-primary);
  line-height: 1.7;
  text-align: center;
  scrollbar-width: thin;
}
/* The frame clips, so the ring is drawn inside it. */
.math-content:focus-visible { outline-offset: -2px; }
.math-pending { white-space: pre-wrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-code); }
.math-content :deep(.katex-display) { margin: 0; }
.math-content :deep(.katex) { font-size: 1.08em; }
/* What was written, under a formula typeset from a corrected source: part of
   the frame, so the code block drops its own. */
.original-source { border: 0; border-top: 1px solid var(--el-border-color-extra-light); border-radius: 0; }
.original-source :deep(.bar) { display: none; }
@media (max-width: 600px) {
  .math-content { padding: 16px 14px; text-align: left; }
}
</style>
