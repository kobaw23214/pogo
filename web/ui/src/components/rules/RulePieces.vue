<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { Check, Warning } from "@/components/icons/lineIcons";
import type { RuleGroupRead, RulePieceRead } from "@/api/types";
import RuleEffectPill from "./RuleEffectPill.vue";

/**
 * How one rule group reads a command it was tried with (board 67): the line
 * taken apart into the pieces the rules see, numbered; on each, the rule that
 * matched it — the one being written included — with the matched stretch
 * marked, or why none could (a risky piece, a program an allow rule never
 * covers); under a piece an ask or deny group read another way, that reading
 * ("也看作 git push origin main"). Last, what the group does with the command.
 */
const props = defineProps<{
  read: RuleGroupRead;
  allowAll: boolean;
  /** The text to name each rule by, by id: its pattern, or its command. */
  rules: Record<string, string>;
}>();
const { t } = useI18n();

const REASONS: Record<string, string> = {
  substitution: "substitution", "control-flow": "controlFlow", grouping: "grouping", background: "background",
  "here-document": "hereDocument", redirection: "redirection", expansion: "expansion", assignment: "assignment", syntax: "syntax",
};

/** The text a piece's rule matched, split around the match for the mark. */
function marked(piece: RulePieceRead, reading: number) {
  const text = reading > 0 ? piece.readings?.[reading - 1] ?? "" : piece.text;
  const start = piece.start ?? 0, end = piece.end ?? 0;
  if (!piece.rule || (piece.reading ?? 0) !== reading || end <= start) return { before: text, match: "", after: "" };
  return { before: text.slice(0, start), match: text.slice(start, end), after: text.slice(end) };
}

function status(piece: RulePieceRead): string {
  switch (piece.status) {
    case "match": return piece.rule === "draft" ? t("allowRules.pieces.matchDraft") : t("allowRules.pieces.match", { rule: props.rules[piece.rule ?? ""] ?? "" });
    case "danger": return t("allowRules.pieces.danger");
    case "never": return t("allowRules.pieces.never");
    default: return t("allowRules.pieces.none");
  }
}

const rows = computed(() => props.read.pieces.map(piece => ({
  piece,
  main: marked(piece, 0),
  view: piece.reading ? marked(piece, piece.reading) : null,
  status: status(piece),
})));
const reasons = computed(() => (props.read.reasons ?? []).map(kind => t(`allowRules.pieces.reasons.${REASONS[kind] ?? "syntax"}`)).join(t("allowRules.pieces.sep")));
const drafted = computed(() => props.read.pieces.some(piece => piece.rule === "draft"));
const result = computed(() => {
  const read = props.read;
  let text: string;
  if (read.effect !== "allow") text = read.result ? t(`allowRules.pieces.result.${read.effect}`) : t("allowRules.pieces.result.none");
  else if (read.result === "allow") text = t("allowRules.pieces.result.allow");
  else if (read.danger?.length) text = t("allowRules.pieces.result.allowDanger");
  else if (!read.plain) text = t("allowRules.pieces.result.notPlain");
  else {
    const missed = read.pieces.findIndex(piece => piece.status !== "match");
    text = missed >= 0 ? t("allowRules.pieces.result.allowNo", { n: missed + 1 }) : t("allowRules.pieces.result.none");
  }
  return drafted.value ? t("allowRules.pieces.withDraft", { result: text }) : text;
});
</script>

<template>
  <div class="rule-pieces" data-testid="rule-pieces">
    <p v-if="read.effect === 'allow' && !read.plain && reasons" class="note">{{ t("allowRules.pieces.notPlain", { reasons }) }}</p>
    <ol v-if="read.pieces.length" class="list" :aria-label="t('allowRules.pieces.parts', { n: read.pieces.length }, read.pieces.length)">
      <li v-for="(row, i) in rows" :key="i" class="piece" :data-status="row.piece.status" :data-effect="read.effect">
        <span class="n" aria-hidden="true">{{ i + 1 }}</span>
        <code class="text">{{ row.main.before }}<mark v-if="row.main.match">{{ row.main.match }}</mark>{{ row.main.after }}</code>
        <span class="res">
          <Check v-if="row.piece.status === 'match'" class="icon" />
          <Warning v-else-if="row.piece.status === 'danger' || row.piece.status === 'never'" class="icon" />
          {{ row.status }}
        </span>
        <span v-if="row.view" class="view">
          <i18n-t keypath="allowRules.pieces.alsoAs" tag="span" scope="global">
            <template #text><code>{{ row.view.before }}<mark v-if="row.view.match">{{ row.view.match }}</mark>{{ row.view.after }}</code></template>
          </i18n-t>
        </span>
      </li>
    </ol>
    <p v-if="read.builtin?.length" class="note builtin" data-testid="rule-pieces-builtin">
      <i18n-t keypath="allowRules.list.hitBuiltin" tag="span" scope="global"><template #part><code>{{ read.builtin.join(t("allowRules.pieces.sep")) }}</code></template></i18n-t>
    </p>
    <p class="result" role="status" data-testid="rule-pieces-result">
      <RuleEffectPill :effect="allowAll ? 'allow' : read.effect" />
      <span>{{ allowAll ? t("allowRules.allCommands.verdict") : result }}</span>
    </p>
  </div>
</template>

<style scoped>
.rule-pieces { display: grid; gap: 8px; min-width: 0; }
.note { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.note.builtin { color: var(--el-text-color-regular); }
.note code { font-family: var(--pg-mono); color: var(--el-text-color-primary); }
.list { display: grid; gap: 6px; margin: 0; padding: 0; list-style: none; min-width: 0; }
.piece {
  display: grid;
  grid-template-columns: 20px minmax(0, 1fr) auto;
  column-gap: 8px;
  row-gap: 2px;
  align-items: baseline;
  min-width: 0;
}
.n { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-variant-numeric: tabular-nums; text-align: right; }
.text { grid-column: 2; min-width: 0; color: var(--el-text-color-primary); font-family: var(--pg-mono); font-size: var(--pg-font-code); line-height: var(--pg-line-code); overflow-wrap: anywhere; }
.res {
  grid-column: 3;
  grid-row: 1;
  justify-self: end;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  white-space: nowrap;
}
.res .icon { width: 13px; height: 13px; flex: none; }
.piece[data-status="match"] .res { color: var(--pg-success-text); }
.piece[data-status="match"][data-effect="ask"] .res { color: var(--pg-warning-text); }
.piece[data-status="match"][data-effect="deny"] .res { color: var(--pg-danger-text); }
.piece[data-status="match"][data-effect="confirm"] .res { color: var(--el-text-color-regular); }
.piece[data-status="danger"] .res, .piece[data-status="never"] .res { color: var(--pg-danger-text); }
.view { grid-column: 2 / 4; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.view code { font-family: var(--pg-mono); color: var(--el-text-color-regular); }
mark {
  padding: 0 1px;
  border-radius: 3px;
  background: var(--pg-accent-wash);
  box-shadow: 0 0 0 1px var(--pg-accent-line);
  color: inherit;
}
.result { display: flex; align-items: baseline; gap: 8px; margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.result > :first-child { transform: translateY(-1px); }
@media (max-width: 479px) {
  .res { grid-column: 2; grid-row: auto; justify-self: start; white-space: normal; }
}
</style>
