<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { announce } from "@/a11y/announce";
import { formatDay } from "@/agent/timeText";
import type { ConflictChoice, ReviewConflict, ReviewDiff } from "@/api/webDependencies";
import { PgIconButton, PgSegmented } from "@/components/base";
import { ChevronLeft, ChevronRight } from "@/components/icons/lineIcons";
import { sayBytes } from "./amounts";
import { changePlaces, diffLines } from "./diffLines";
import { fileNames } from "./reviewNames";

/** What is known of the comparison of one file: nothing yet, its lines, or why there are none. */
export type Compared = ReviewDiff | { problem: string } | null | undefined;

/**
 * Each of the files that are different, one by one (ui-details 63 二): the
 * list, with this side's or the import's chosen in each line, and beside it
 * what is different in the one that is gone to. Text is compared by lines,
 * with only what changed and two lines around it; anything else by size, time
 * and checksum. The list is one stop: up and down go along it, left and right
 * choose. At phone width the list and the comparison are two layers.
 */
const props = defineProps<{
  files: readonly ReviewConflict[];
  /** Of all of them: more than are listed (the proxy lists the first 1,000). */
  total: number;
  choiceOf: (key: string) => ConflictChoice;
  /** What those that are not listed get. */
  rest: ConflictChoice;
  compared: (key: string) => Compared;
  phone?: boolean;
}>();
const emit = defineEmits<{ choose: [key: string, choice: ConflictChoice]; look: [key: string] }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.cache.reviewing.${key}`, params, n);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const count = (n: number) => new Intl.NumberFormat(String(locale.value)).format(n);
const uid = useId();

const selected = ref(props.files[0]?.key ?? "");
/** At phone width: the comparison is open over the list. */
const opened = ref(false);
const list = ref<HTMLElement | null>(null);
const index = computed(() => props.files.findIndex((file) => file.key === selected.value));
const file = computed(() => props.files[index.value]);
const names = (one: ReviewConflict) => fileNames(one.kind, one.key);
const kindName = (one: ReviewConflict) => t(`webServiceSettings.repos.name.${one.kind}`);
const sides = (one: ReviewConflict) => ({ here: say("sideLine", { size: size(one.here.size), when: formatDay(Date.parse(one.here.fetched)) }), import: say("sideLine", { size: size(one.import.size), when: formatDay(Date.parse(one.import.fetched)) }) });
const choiceWord = (choice: ConflictChoice) => say(choice);
/** A line of the list as a sentence: name, kind, both sides, and which is chosen. */
const rowSays = (one: ReviewConflict) => say("rowSays", { name: names(one).name, kind: kindName(one), here: sides(one).here, import: sides(one).import, choice: choiceWord(props.choiceOf(one.key)) });
const rowId = (key: string) => `${uid}-${props.files.findIndex((one) => one.key === key)}`;
const short = (sha: string) => (sha.length > 8 ? `${sha.slice(0, 4)}…${sha.slice(-4)}` : sha);

watch(selected, (key) => { if (key) emit("look", key); }, { immediate: true });

function go(to: number) {
  const next = props.files[Math.max(0, Math.min(props.files.length - 1, to))];
  if (!next) return;
  selected.value = next.key;
  if (typeof document !== "undefined") void nextTick(() => document.getElementById(rowId(next.key))?.scrollIntoView?.({ block: "nearest" }));
}
function choose(one: ReviewConflict, choice: ConflictChoice) {
  if (props.choiceOf(one.key) === choice) return;
  emit("choose", one.key, choice);
  announce(say("chose", { name: names(one).name, choice: choiceWord(choice) }));
}
function onKey(event: KeyboardEvent) {
  const now = file.value;
  switch (event.key) {
    case "ArrowDown":
      go(index.value + 1);
      break;
    case "ArrowUp":
      go(index.value - 1);
      break;
    case "Home":
      go(0);
      break;
    case "End":
      go(props.files.length - 1);
      break;
    case "ArrowLeft":
      if (now) choose(now, "keep");
      break;
    case "ArrowRight":
      if (now) choose(now, "take");
      break;
    case "Enter":
      if (props.phone && now) open(now);
      break;
    default:
      return;
  }
  event.preventDefault();
}
function open(one: ReviewConflict) {
  selected.value = one.key;
  opened.value = true;
}
function back() {
  opened.value = false;
  void nextTick(() => list.value?.focus());
}

const lines = computed(() => {
  const found = file.value ? props.compared(file.value.key) : undefined;
  return found && "diff" in found ? diffLines(found.diff) : [];
});
const places = computed(() => changePlaces(lines.value));
const problem = computed(() => {
  const found = file.value ? props.compared(file.value.key) : undefined;
  return found && "problem" in found ? found.problem : "";
});
const lineSays = (line: ReturnType<typeof diffLines>[number]) =>
  line.kind === "gap" ? say("gap", { n: line.skipped ?? 0 }, line.skipped ?? 0) : say(line.kind === "-" ? "lineRemoved" : line.kind === "+" ? "lineAdded" : "lineSame", { n: line.number, text: line.text });
const listed = computed(() => (props.total > props.files.length ? say("listSome", { n: count(props.total), shown: count(props.files.length), choice: say(`${props.rest}All`) }) : say("listAll", { n: count(props.total) }, props.total)));
const choiceOptions = computed(() => [
  { value: "keep" as const, label: say("keep") },
  { value: "take" as const, label: say("take") },
]);
const phoneChoice = computed({
  get: () => (file.value ? props.choiceOf(file.value.key) : "keep"),
  set: (choice: ConflictChoice) => { if (file.value) choose(file.value, choice); },
});
</script>

<template>
  <div class="each" :class="{ 'is-open': phone && opened }" data-testid="ws-admin-cache-review-each">
    <div class="list-side">
      <p v-if="phone" class="list-side__hint">{{ say("phoneHint") }}</p>
      <div ref="list" class="files" role="listbox" tabindex="0" :aria-label="say('files')" :aria-activedescendant="file ? rowId(file.key) : undefined" data-testid="ws-admin-cache-review-files" @keydown="onKey">
        <div v-for="one in files" :id="rowId(one.key)" :key="one.key" role="option" class="row" :class="{ 'is-on': one.key === selected }" :aria-selected="one.key === selected" :aria-label="rowSays(one)" :data-key="one.key" @click="phone ? open(one) : (selected = one.key)">
          <span class="row__head"><span class="row__kind">{{ kindName(one) }}</span><span class="row__name">{{ names(one).name }}</span></span>
          <span v-if="names(one).folder" class="row__folder">{{ names(one).folder }}</span>
          <span class="row__foot" aria-hidden="true">
            <span class="row__choice">
              <span class="row__pick" :class="{ 'is-on': choiceOf(one.key) === 'keep' }" data-choice="keep" @click.stop="choose(one, 'keep')">{{ say("keepShort") }}</span>
              <span class="row__pick" :class="{ 'is-on': choiceOf(one.key) === 'take' }" data-choice="take" @click.stop="choose(one, 'take')">{{ say("takeShort") }}</span>
            </span>
            <span class="row__sizes">{{ size(one.here.size) }} → {{ size(one.import.size) }}</span>
          </span>
        </div>
      </div>
      <p class="list-side__note">{{ listed }}</p>
    </div>

    <section v-if="file" class="compare" :aria-label="names(file).name" data-testid="ws-admin-cache-review-compare">
      <header v-if="phone" class="compare__bar">
        <PgIconButton :size="32" :icon-size="16" :label="say('back')" @click="back"><ChevronLeft /></PgIconButton>
        <span class="compare__title">{{ names(file).name }}</span>
        <PgIconButton v-if="index < files.length - 1" :size="32" :icon-size="16" :label="say('next', { name: names(files[index + 1]!).name })" @click="go(index + 1)"><ChevronRight /></PgIconButton>
      </header>
      <p class="compare__path">{{ names(file).folder }}{{ names(file).name }}</p>
      <div class="compare__sides">
        <div class="compare__side">
          <span class="compare__label">{{ say("here") }}</span>
          <span>{{ sides(file).here }}</span>
          <span>{{ file.here.base ? say("inBase") : `sha256 ${short(file.here.sha256)}` }}</span>
        </div>
        <div class="compare__side">
          <span class="compare__label">{{ say("imported") }}</span>
          <span>{{ sides(file).import }}</span>
          <span>sha256 {{ short(file.import.sha256) }}</span>
        </div>
      </div>
      <template v-if="file.text">
        <p v-if="!lines.length && !problem" class="compare__note" role="status">{{ say("comparing") }}</p>
        <p v-else-if="problem" class="compare__note">{{ problem }}</p>
        <template v-else>
          <p class="legend"><span class="legend__minus">− {{ say("here") }}</span><span class="legend__plus">+ {{ say("imported") }}</span><span>{{ say("places", { n: places }, places) }}</span></p>
          <ol class="lines" :aria-label="say('linesOf', { name: names(file).name })" data-testid="ws-admin-cache-review-lines">
            <li v-for="(line, i) in lines" :key="i" class="line" :class="`is-${line.kind === '-' ? 'minus' : line.kind === '+' ? 'plus' : line.kind === 'gap' ? 'gap' : 'same'}`" :aria-label="lineSays(line)">
              <span class="line__n" aria-hidden="true">{{ line.kind === "gap" ? "…" : line.number }}</span>
              <span class="line__sign" aria-hidden="true">{{ line.kind === "-" ? "−" : line.kind === "+" ? "+" : "" }}</span>
              <span class="line__text" aria-hidden="true">{{ line.text }}</span>
            </li>
          </ol>
        </template>
      </template>
      <template v-else>
        <table class="table" data-testid="ws-admin-cache-review-table">
          <thead>
            <tr><th scope="col"><span class="sr-only">{{ say("what") }}</span></th><th scope="col">{{ say("here") }}</th><th scope="col">{{ say("imported") }}</th></tr>
          </thead>
          <tbody>
            <tr><th scope="row">{{ say("size") }}</th><td>{{ size(file.here.size) }}</td><td>{{ size(file.import.size) }}</td></tr>
            <tr><th scope="row">{{ say("fetched") }}</th><td>{{ formatDay(Date.parse(file.here.fetched)) }}</td><td>{{ formatDay(Date.parse(file.import.fetched)) }}</td></tr>
            <tr><th scope="row">sha256</th><td><code>{{ short(file.here.sha256) }}</code></td><td><code>{{ short(file.import.sha256) }}</code></td></tr>
            <tr><th scope="row">{{ say("whereIs") }}</th><td>{{ file.here.base ? say("whereBase") : say("whereCache") }}</td><td>—</td></tr>
          </tbody>
        </table>
        <p class="compare__note">{{ say("binaryNote") }}</p>
      </template>
      <footer v-if="phone" class="compare__foot">
        <PgSegmented v-model="phoneChoice" :options="choiceOptions" :label="say('choiceOf', { name: names(file).name })" />
        <span class="compare__where">{{ say("position", { n: index + 1, of: files.length }) }}</span>
      </footer>
    </section>
  </div>
</template>

<style scoped>
.each {
  display: grid;
  grid-template-columns: minmax(0, 290px) minmax(0, 1fr);
  gap: 16px;
  margin-top: 12px;
}

.list-side {
  display: flex;
  flex-direction: column;
  min-width: 0;
  padding-right: 16px;
  border-right: 1px solid var(--el-border-color-light);
}

.files {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 380px;
  overflow-y: auto;
  border-radius: var(--pg-radius-control);
}

.files:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}

.row {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  cursor: pointer;
}

.row:hover {
  background: var(--el-fill-color-extra-light);
}

.row.is-on {
  background: var(--el-fill-color);
}

.row__head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.row__kind {
  flex: none;
  padding: 0 5px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-dark);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.row__name {
  min-width: 0;
  color: var(--el-text-color-primary);
  font-weight: 500;
  overflow-wrap: anywhere;
}

.row__folder {
  color: var(--el-text-color-secondary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.row__foot {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-top: 4px;
}

.row__choice {
  display: inline-flex;
  padding: 2px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color);
}

.row__pick {
  padding: 1px 10px;
  border-radius: var(--pg-radius-tag);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  cursor: pointer;
}

.row__pick.is-on {
  background: var(--pg-segment-thumb);
  box-shadow: var(--pg-shadow-raised);
  color: var(--el-text-color-primary);
  font-weight: 600;
}

.row__sizes {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
}

.list-side__note,
.list-side__hint {
  margin: 10px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.list-side__hint {
  margin: 0 0 8px;
}

.compare {
  min-width: 0;
}

.compare__path {
  margin: 0 0 10px;
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  line-height: var(--pg-line-code);
  overflow-wrap: anywhere;
}

.compare__sides {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  margin-bottom: 10px;
}

.compare__side {
  display: flex;
  flex-direction: column;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.compare__label {
  color: var(--el-text-color-primary);
  font-weight: 600;
}

.compare__note {
  margin: 8px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.legend {
  display: flex;
  gap: 14px;
  margin: 0 0 6px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.legend__minus {
  color: var(--pg-danger-text);
}

.legend__plus {
  color: var(--pg-success-text);
}

.lines {
  max-height: 320px;
  margin: 0;
  padding: 4px 0;
  overflow: auto;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  list-style: none;
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  line-height: var(--pg-line-code);
}

.line {
  display: grid;
  grid-template-columns: 3.2em 1.4em minmax(0, 1fr);
  padding: 0 8px 0 0;
}

.line__n {
  padding-right: 8px;
  color: var(--el-text-color-secondary);
  text-align: end;
  user-select: none;
}

.line__sign {
  user-select: none;
}

.line__text {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.line.is-minus {
  background: var(--el-color-danger-light-9);
}

.line.is-minus .line__sign {
  color: var(--pg-danger-text);
}

.line.is-plus {
  background: var(--el-color-success-light-9);
}

.line.is-plus .line__sign {
  color: var(--pg-success-text);
}

.table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.table th,
.table td {
  padding: 6px 8px 6px 0;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  text-align: start;
}

.table th {
  color: var(--el-text-color-secondary);
  font-weight: 500;
}

.table code {
  font-family: var(--pg-mono);
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}

/* 63 二 at phone width: the list, and over it the comparison of one. */
@media (max-width: 600px) {
  .each {
    grid-template-columns: minmax(0, 1fr);
  }

  .list-side {
    padding-right: 0;
    border-right: 0;
  }

  .files {
    max-height: none;
  }

  .each:not(.is-open) .compare,
  .each.is-open .list-side {
    display: none;
  }

  .compare__bar {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-bottom: 8px;
  }

  .compare__title {
    flex: 1 1 auto;
    min-width: 0;
    font-weight: 600;
    overflow-wrap: anywhere;
  }

  .compare__foot {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: 6px;
    margin-top: 12px;
  }

  .compare__foot :deep(.pg-seg) {
    width: 100%;
  }

  .compare__where {
    color: var(--el-text-color-secondary);
    font-size: var(--pg-font-note);
    line-height: var(--pg-line-note);
    text-align: center;
  }
}
</style>
