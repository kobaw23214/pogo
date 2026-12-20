<script setup lang="ts">
import { ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import { copyPlainText } from "@/agent/copyText";
import type { FillSkipWhy, FillSource } from "@/api/webDependencies";
import { PgIconButton, toast } from "@/components/base";
import { Check, Close, Copy, Warning } from "@/components/icons/lineIcons";
import { IconChevronDown, IconChevronRight } from "../settings/icons";
import { sayNames } from "./amounts";
import { sayMachine } from "./fillMachine";
import { sourceWords } from "./fillWords";

/** A file given to a fill, and what it was read as. */
export interface FillRow {
  key: string;
  name: string;
  source?: FillSource;
}

/**
 * What the files of a fill were read as (ui-details 64 ②): a line of each, with
 * a mark, what it is and how many things it names, and of a list of misses the
 * machine it is of. What was skipped is one sentence by reasons, which opens
 * onto each reason with an example or two, those for another platform last;
 * pnpm 8's lock file says how to make it one that builds read.
 */
defineProps<{ rows: readonly FillRow[] }>();
const emit = defineEmits<{ remove: [row: FillRow] }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.fill.dialog.${key}`, params, n);
const count = (n: number) => new Intl.NumberFormat(String(locale.value)).format(n);
const uid = useId();

/** What makes pnpm 8's lock file one that the build's pnpm reads (of version 9, with the same versions). */
const PNPM_CONVERT = "npx pnpm@9 install --lockfile-only";
const opened = ref(new Set<string>());
const whole = ref(new Set<string>());
function flip(set: Set<string>, key: string): Set<string> {
  const next = new Set(set);
  if (!next.delete(key)) next.add(key);
  return next;
}
const toggleOpen = (key: string) => { opened.value = flip(opened.value, key); };
const toggleWhole = (key: string) => { whole.value = flip(whole.value, key); };

const markOf = (source: FillSource | undefined) => (!source ? "wait" : source.form === "unknown" ? "off" : source.form === "pnpm-lock-6" ? "warn" : "ok");
/** Of each reason, how many were skipped: as the proxy counted them, or of those it listed. */
function reasons(source: FillSource): { why: FillSkipWhy; count: number; examples: string[] }[] {
  const listed = source.skipped ?? [];
  const by = source.skipped_by ?? [...new Set(listed.map((skip) => skip.why))].map((why) => ({ why, count: listed.filter((skip) => skip.why === why).length }));
  return by.map((row) => ({ ...row, examples: listed.filter((skip) => skip.why === row.why).map((skip) => skip.what) }));
}
const skippedLine = (source: FillSource) => say("skippedBy", { n: count(source.skipped_count ?? 0), list: sayNames(reasons(source).map((row) => say("skipCount", { why: say(`why.${row.why}`), n: count(row.count) }, row.count)), String(locale.value), 3) }, source.skipped_count ?? 0);
const examples = (list: string[]) => (list.length > 2 ? say("examplesMore", { list: sayNames(list.slice(0, 2), String(locale.value), 2) }) : sayNames(list, String(locale.value), 2));
const aboutOf = (source: FillSource) => {
  const said = sourceWords(t, source);
  const machine = source.target ? sayMachine(t, String(locale.value), source.target) : "";
  return machine ? `${said} · ${say("listOf", { machine })}` : said;
};
async function copy() {
  toast((await copyPlainText(PNPM_CONVERT)) ? t("common.copied") : t("webServiceSettings.cache.importing.copyFailed"), { tone: "success" });
}
</script>

<template>
  <ul class="files" :aria-label="say('files')" data-testid="ws-admin-fill-files">
    <li v-for="row in rows" :key="row.key" class="file" :data-form="row.source?.form ?? ''">
      <span class="file__mark" :class="`is-${markOf(row.source)}`" aria-hidden="true">
        <Check v-if="markOf(row.source) === 'ok'" /><Warning v-else-if="markOf(row.source) === 'warn'" /><Close v-else-if="markOf(row.source) === 'off'" />
      </span>
      <div class="file__words">
        <span class="file__name">{{ row.name }}</span>
        <span class="file__about" :class="{ 'is-off': row.source?.form === 'unknown' }">{{ row.source ? aboutOf(row.source) : say("reading") }}</span>
        <template v-if="row.source?.form === 'pnpm-lock-6'">
          <span class="file__advice" data-testid="ws-admin-fill-convert">{{ say("convert") }}</span>
          <span class="file__command"><code>{{ PNPM_CONVERT }}</code><PgIconButton :size="28" :icon-size="14" :label="say('copyConvert')" @click="copy"><Copy /></PgIconButton></span>
        </template>
        <template v-if="row.source?.skipped_count">
          <button type="button" class="file__skipped" :aria-expanded="opened.has(row.key)" :aria-controls="`${uid}-${row.key}`" @click="toggleOpen(row.key)">
            <component :is="opened.has(row.key) ? IconChevronDown : IconChevronRight" class="file__chevron" />{{ skippedLine(row.source) }}
          </button>
          <div v-if="opened.has(row.key)" :id="`${uid}-${row.key}`" class="skips">
            <template v-if="!whole.has(row.key)">
              <div v-for="reason in reasons(row.source)" :key="reason.why" class="skips__row" :data-why="reason.why">
                <span class="skips__why">{{ say(`why.${reason.why}`) }}</span>
                <span class="skips__count">{{ say("count", { n: count(reason.count) }, reason.count) }}</span>
                <span class="skips__examples">{{ examples(reason.examples) }}</span>
              </div>
              <button type="button" class="skips__all" @click="toggleWhole(row.key)">{{ say("listAll", { n: count(row.source.skipped_count) }, row.source.skipped_count) }}</button>
            </template>
            <ul v-else class="skips__list">
              <li v-for="(skip, i) in row.source.skipped" :key="i"><span class="skips__what">{{ skip.what }}</span><span class="skips__why">{{ say(`why.${skip.why}`) }}</span></li>
              <li v-if="row.source.skipped_count > (row.source.skipped?.length ?? 0)" class="skips__more">{{ say("skippedMore", { n: count(row.source.skipped_count - (row.source.skipped?.length ?? 0)) }) }}</li>
            </ul>
          </div>
        </template>
      </div>
      <PgIconButton :label="say('remove', { name: row.name })" :size="28" :icon-size="14" @click="emit('remove', row)"><Close /></PgIconButton>
    </li>
  </ul>
</template>

<style scoped>
.files {
  margin: 12px 0 0;
  padding: 0;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  list-style: none;
}

.file {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 10px 8px 10px 12px;
  border-top: 1px solid var(--el-border-color-extra-light);
}

.file:first-child {
  border-top: 0;
}

.file__mark {
  flex: none;
  display: flex;
  width: 14px;
  height: 20px;
  align-items: center;
}

.file__mark svg {
  width: 14px;
  height: 14px;
}

.file__mark.is-ok {
  color: var(--pg-success-text);
}

.file__mark.is-warn {
  color: var(--pg-warning-text);
}

.file__mark.is-off {
  color: var(--pg-danger-text);
}

.file__words {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.file__name {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 500;
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}

.file__about,
.file__advice {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.file__about.is-off {
  color: var(--pg-danger-text);
}

.file__advice {
  margin-top: 4px;
  color: var(--pg-warning-text);
}

.file__command {
  display: inline-flex;
  align-items: center;
  align-self: flex-start;
  gap: 4px;
  margin-top: 4px;
  padding-left: 8px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.file__command code {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  user-select: all;
}

.file__skipped,
.skips__all {
  display: inline-flex;
  align-items: center;
  align-self: flex-start;
  gap: 4px;
  margin-top: 4px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  text-align: start;
  cursor: pointer;
}

.skips__all {
  color: var(--pg-accent-text);
}

.file__chevron {
  flex: none;
  width: 12px;
  height: 12px;
}

.skips {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 6px;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.skips__row {
  display: grid;
  grid-template-columns: minmax(0, 120px) auto minmax(0, 1fr);
  gap: 8px;
  align-items: baseline;
}

.skips__why {
  color: var(--el-text-color-primary);
}

.skips__count {
  color: var(--el-text-color-secondary);
  font-variant-numeric: tabular-nums;
}

.skips__examples,
.skips__what {
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-family: var(--pg-mono);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.skips__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.skips__list li {
  display: flex;
  justify-content: space-between;
  gap: 8px;
}

.skips__more {
  color: var(--el-text-color-secondary);
}
</style>
