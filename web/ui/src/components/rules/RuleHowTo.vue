<script setup lang="ts">
import { useI18n } from "vue-i18n";

/**
 * How rules match (board 67 ③), opened from the hint under the pattern field:
 * how a line is taken apart, how a piece is written, what deny and ask match
 * and what allow does, and four patterns people write most. The patterns are
 * code here, not words in the messages: vue-i18n reads | and braces itself.
 */
const { t } = useI18n();
const EXAMPLES = [
  { pattern: "^git push( |$)", key: "push" },
  { pattern: "^kubectl( .*)? delete( |$)", key: "kubectl" },
  { pattern: "^(go|npm) test( |$)", key: "two" },
  { pattern: "--force", key: "force" },
] as const;
</script>

<template>
  <div class="how" data-testid="rule-how-page">
    <p class="intro">{{ t("allowRules.how.intro") }}</p>
    <ol class="steps">
      <li>
        <i18n-t keypath="allowRules.how.split" tag="span" scope="global">
          <template #ops><code>&amp;&amp;</code> <code>||</code> <code>;</code> <code>|</code></template>
        </i18n-t>
      </li>
      <li>
        <i18n-t keypath="allowRules.how.words" tag="span" scope="global">
          <template #example><code>git commit -m 'fix bug'</code></template>
          <template #redirect><code>echo x &gt; .git/config</code></template>
        </i18n-t>
      </li>
      <li>
        <i18n-t keypath="allowRules.how.restrict" tag="span" scope="global">
          <template #path><code>/usr/bin/git</code> → <code>git</code></template>
          <template #options><code>git -C app push</code> → <code>git push</code></template>
        </i18n-t>
      </li>
      <li>
        <i18n-t keypath="allowRules.how.allow" tag="span" scope="global">
          <template #start><code>^</code></template>
        </i18n-t>
      </li>
    </ol>
    <div class="examples">
      <h3>{{ t("allowRules.how.examples") }}</h3>
      <dl>
        <template v-for="example in EXAMPLES" :key="example.key">
          <dt><code>{{ example.pattern }}</code></dt>
          <dd>{{ t(`allowRules.how.ex.${example.key}`) }}</dd>
        </template>
      </dl>
    </div>
  </div>
</template>

<style scoped>
.how { display: grid; gap: 14px; min-width: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.intro { margin: 0; }
.steps { display: grid; gap: 10px; margin: 0; padding-left: 22px; }
.steps li::marker { color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; }
code { font-family: var(--pg-mono); font-size: var(--pg-font-code); color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.examples { display: grid; gap: 8px; padding: 12px 14px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); background: var(--el-fill-color-lighter); }
.examples h3 { margin: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 6px 14px; margin: 0; }
dt, dd { margin: 0; }
@media (max-width: 479px) {
  dl { grid-template-columns: minmax(0, 1fr); gap: 2px; }
  dd { margin-bottom: 6px; }
}
</style>
