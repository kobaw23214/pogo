<script setup lang="ts">
import { inject } from "vue";
import MarkdownView from "./MarkdownView.vue";
import { answerHeadingBaseKey } from "./answerHeadings";
import type { CiteSource } from "@/api/types";

/**
 * The assistant's prose answer, with the reading rules every answer shares.
 *
 * This used to live as scoped styles on TurnCard, until the work log needed
 * the identical block for the conclusion it keeps outside the fold — one
 * answer style, whether or not the work above it is folded. Markdown itself
 * stays in MarkdownView; this is only the typography around it.
 */
defineProps<{
  source: string;
  streaming?: boolean;
  /** See MarkdownView's prop of the same name; threaded straight through. */
  sources?: CiteSource[];
  /** Formatting for saved materials, without active Markdown integrations. */
  passive?: boolean;
  /** See MarkdownView's prop of the same name: text the server does not keep. */
  unsaved?: boolean;
}>();
// h3 inside a conversation's turn, as written elsewhere (answerHeadings.ts).
const headingBase = inject(answerHeadingBaseKey, 1);
</script>

<template>
  <MarkdownView class="answer" :source="source" :streaming="streaming ?? false" :sources="sources" :passive="passive" :unsaved="unsaved" :file-links="!passive" :heading-base="headingBase" />
</template>

<style scoped lang="scss">
/* Board 04: body 16/28 in the page's ink, twelve between paragraphs. */
.answer {
  margin-top: 8px;
  font-size: 1rem;
  line-height: 1.75rem;
  color: var(--el-text-color-primary);
  overflow-wrap: anywhere;

  :deep(p) {
    margin: 12px 0;
  }

  /* The first and last block sit flush: the space around an answer belongs to
     what surrounds it, not to whichever element happens to open it. */
  > :deep(.markdown-content:first-child > :first-child) {
    margin-top: 0;
  }

  > :deep(.markdown-content:last-child > :last-child) {
    margin-bottom: 0;
  }

  /* Headings inside an answer are section markers in a conversation, not page
     titles: two sizes, both 600, with the room above them doing most of the
     work — 24 above, 8 below. A second-level heading is 20/30, a third 17/26;
     anything deeper is body size in the heading weight. */
  :deep(h1),
  :deep(h2),
  :deep(h3),
  :deep(h4),
  :deep(h5),
  :deep(h6) {
    margin: 24px 0 8px;
    font-size: 1rem;
    font-weight: 600;
    line-height: 1.75rem;
  }

  /* Sized by the level that was written: in the page's outline an answer's
     "#" is an h3, under its turn's h2 (ui-details 46). */
  :deep(.md-h1),
  :deep(.md-h2) {
    font-size: 1.25rem;
    line-height: 1.875rem;
  }

  :deep(.md-h3) {
    font-size: 1.0625rem;
    line-height: 1.625rem;
  }

  /* A phone (ui-details 13): the larger heading a step smaller, twenty above a heading. */
  @media (max-width: 600px) {
    :deep(h1),
    :deep(h2),
    :deep(h3),
    :deep(h4),
    :deep(h5),
    :deep(h6) {
      margin-top: 20px;
    }

    :deep(.md-h1),
    :deep(.md-h2) {
      font-size: 1.1875rem;
      line-height: 1.75rem;
    }
  }

  /* Eight under a heading, whatever follows: the paragraph's or the list's own
     twelve would otherwise win and push its section away from its title. */
  :deep(:is(h1, h2, h3, h4, h5, h6) + *) {
    margin-top: 0;
  }

  /* Emphasis in the heading weight, not the browser's 700: at 16px on this
     ink the heavier cut reads as a different typeface. */
  :deep(strong),
  :deep(b) {
    font-weight: 600;
  }

  /* A fence inside a list or a quote stays in the prose (MarkdownView keeps
     it there with its container); a top-level one is a CodeBlock in its own
     frame, which these rules must not reach. */
  :deep(.markdown-content pre) {
    background: var(--el-fill-color-lighter);
    border: 1px solid var(--el-border-color-extra-light);
    padding: 12px 14px;
    border-radius: var(--pg-radius-card);
    overflow-x: auto;
    font: 0.8125rem/1.25rem var(--pg-mono);
  }

  :deep(code) {
    font-family: var(--pg-mono);
    font-size: 0.875em;
  }

  :deep(pre code) {
    font-size: inherit;
  }

  /* Inline code only: a tinted tile inside a code block would draw a second box
     around every line. Monospace at 0.875em on the bubble's fill, in the text's
     own ink — a file name in a sentence is not a link and should not look like
     one. */
  :deep(:not(pre) > code) {
    padding: 1px 5px;
    border-radius: 4px;
    background: var(--el-fill-color-light);
  }

  :deep(a) {
    color: var(--el-color-primary-dark-2);
    text-decoration-color: var(--pg-accent-line);
    text-underline-offset: 2px;
  }

  /* A citation's number is a tag, not a link in the sentence: the tag's own
     ink (board 19), which the rule for links above would otherwise replace
     with the accent. */
  :deep(.cite a) {
    color: var(--el-text-color-regular);
  }

  :deep(.cite a:hover),
  :deep(.cite a[aria-expanded="true"]) {
    color: var(--pg-on-solid);
  }

  :deep(.cite-unavailable a) {
    color: var(--el-text-color-secondary);
  }

  /* A quoted aside: a step smaller and quieter than the body (15/26). */
  :deep(blockquote:not(.callout)) {
    margin: 12px 0;
    padding: 0 0 0 14px;
    border-left: 2px solid var(--el-border-color);
    color: var(--el-text-color-secondary);
    font-size: 0.9375rem;
    line-height: 1.625rem;
  }

  :deep(hr) {
    margin: 24px 0;
    border: 0;
    border-top: 1px solid var(--el-border-color-extra-light);
  }

  /* Lists: four between items, the number or bullet in the secondary ink so
     the eye lands on the words. */
  :deep(ul),
  :deep(ol) {
    padding-left: 28px;
    margin: 12px 0;
  }

  /* A numbered list's numbers start at the column's edge, under the headings
     (board 04): twenty for the number and eight to the words. A list of ten
     or more, or one that starts somewhere else, needs a second digit's room,
     and a hundred a third. */
  :deep(ol) {
    padding-left: 20px;
  }

  :deep(ol > li) {
    padding-left: 8px;
  }

  :deep(ol:has(> li:nth-child(10))),
  :deep(ol[start]) {
    padding-left: 29px;
  }

  :deep(ol:has(> li:nth-child(100))) {
    padding-left: 38px;
  }

  :deep(li) {
    margin: 4px 0;
  }

  :deep(li::marker) {
    color: var(--el-text-color-secondary);
    font-variant-numeric: tabular-nums;
  }

  :deep(li > p) {
    margin: 4px 0;
  }

  :deep(li > ul),
  :deep(li > ol) {
    margin: 4px 0;
  }

  /* A table that stays in the prose — one inside a list or a quote, or any
     table in saved material — is set like the framed one (ui-details 06):
     a 13/20 header in the heavier weight, 14/22 cells, rules between rows
     only, numbers flush right. A top-level table in an answer is a
     MarkdownTable in its own frame, which these rules do not reach. */
  :deep(.markdown-content table) {
    border-collapse: collapse;
    margin: 12px 0;
    font-size: 0.875rem;
    line-height: 1.375rem;
    /* GitHub's pattern: let a wide table scroll instead of blowing out the
       column, without stretching narrow ones. */
    display: block;
    width: max-content;
    max-width: 100%;
    overflow-x: auto;
  }

  :deep(.markdown-content th),
  :deep(.markdown-content td) {
    min-width: 112px;
    padding: 8px 14px;
    border: 0;
    border-top: 1px solid var(--el-border-color-extra-light);
    text-align: left;
    vertical-align: top;
  }

  :deep(.markdown-content th) {
    border-top: 0;
    color: var(--el-text-color-regular);
    font-size: 0.8125rem;
    font-weight: 600;
    line-height: 1.25rem;
  }

  :deep(.markdown-content .num) {
    text-align: right;
    font-variant-numeric: tabular-nums;
  }
}
</style>
