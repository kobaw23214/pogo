<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import type { DependencyReview } from "@/api/webDependencies";
import { PgSegmented } from "@/components/base";
import { Archive } from "@/components/icons/lineIcons";
import LocalFound from "./LocalFound.vue";
import { sayBytes, sayNames } from "./amounts";

/** How many more the base library takes, and how many more bytes the cache. */
export interface Room {
  base?: number;
  cache?: number;
}

/**
 * The second step of an import (ui-details 63 ②): which file it is and what;
 * of a local repository what was found in it; the numbers; where it goes, as
 * two cards, one of them grey where it does not fit; and what becomes of the
 * files that are here with other content. Choosing each of them opens in the
 * slot under the choice (63 二), and then what is above it is one line.
 */
const props = defineProps<{
  review: DependencyReview;
  /** Of what was just sent; an import that waited has none. */
  fileName?: string;
  fileSize?: number;
  room: Room;
  /** The cache's limit of bytes. */
  limit: number;
  /** Where it goes can be chosen (a proxy with summaries). */
  placeable: boolean;
  /** The files that are different are chosen one by one: the rest is one line. */
  each: boolean;
  phone?: boolean;
  /** Of the files that are different, how many stay as they are here and how many are taken. */
  counts: { keep: number; take: number };
}>();
const base = defineModel<boolean>("base", { required: true });
const choice = defineModel<"keep" | "take" | "each">("choice", { required: true });
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.cache.reviewing.${key}`, params, n);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const count = (n: number) => new Intl.NumberFormat(String(locale.value)).format(n);
const uid = useId();

const kindLine = computed(() => {
  const local = props.review.local;
  if (!local) return say("kindExport");
  const kinds = local.forms.map((form) => t(`webServiceSettings.repos.name.${form.kind}`));
  return say("kindLocal", { kinds: sayNames([...new Set(kinds)], String(locale.value), 4) });
});
const fits = computed(() => props.review.fits ?? { base: true, cache: true });
const cards = computed(() => [
  { base: true, name: say("place.base"), note: say(props.phone ? "place.baseNoteShort" : "place.baseNote"), fits: fits.value.base, why: say("place.noBase") },
  { base: false, name: say("place.cache"), note: say("place.cacheNote"), fits: fits.value.cache, why: say("place.onlyBase", { limit: size(props.limit) }) },
]);
const roomLine = computed(() => {
  const { base: entries, cache: bytes } = props.room;
  if (entries === undefined || bytes === undefined) return "";
  const room = say("place.room", { n: count(Math.max(0, entries)), size: size(Math.max(0, bytes)) }, Math.max(0, entries));
  return fits.value.base && fits.value.cache ? `${room}${say("place.both")}` : room;
});
const inputs = ref<HTMLInputElement[]>([]);
/** A card that does not fit stays where Tab and the arrows reach it, and is not chosen. */
function pickCard(event: Event, card: { base: boolean; fits: boolean }) {
  if (card.fits) {
    base.value = card.base;
    return;
  }
  (event.target as HTMLInputElement).checked = false;
  for (const input of inputs.value) if (input.value === String(base.value)) input.checked = true;
}
const placing = ref(false);
const choices = computed(() => [
  { value: "keep" as const, label: say("keepAll") },
  { value: "take" as const, label: say("takeAll") },
  ...(props.review.files?.length ? [{ value: "each" as const, label: say("eachOne") }] : []),
]);
const tiles = computed(() => {
  const out = [
    { key: "new", n: props.review.new, label: say("tile.new") },
    { key: "same", n: props.review.same, label: say("tile.same") },
    { key: "differ", n: props.review.conflicts, label: say("tile.differ") },
  ];
  if (!props.review.local && props.review.documents) out.push({ key: "lists", n: props.review.documents, label: say("tile.lists") });
  return out;
});
const tilesSay = computed(() => say("tilesSay", { new: count(props.review.new), same: count(props.review.same), differ: count(props.review.conflicts) }));
</script>

<template>
  <div class="check" data-testid="ws-admin-cache-review">
    <template v-if="each && !placing">
      <p class="brief" data-testid="ws-admin-cache-review-brief">
        <code v-if="fileName" class="brief__file">{{ fileName }}</code>
        <span class="brief__what">{{ say("brief", { where: say(base ? "place.base" : "place.cache"), new: count(review.new), same: count(review.same) }) }}</span>
        <button v-if="placeable" type="button" class="brief__change" data-testid="ws-admin-cache-review-replace" @click="placing = true">{{ say("changePlace") }}</button>
      </p>
    </template>
    <template v-else>
      <div class="file" data-testid="ws-admin-cache-review-file">
        <Archive class="file__mark" aria-hidden="true" />
        <div class="file__words">
          <span class="file__name">{{ fileName || kindLine }}</span>
          <span v-if="fileName" class="file__kind">{{ kindLine }}</span>
        </div>
        <span class="file__size">{{ size(fileSize ?? review.bytes) }}</span>
      </div>

      <LocalFound v-if="review.local" :local="review.local" :folded="phone" />

      <ul class="tiles" :class="`has-${tiles.length}`" :aria-label="tilesSay" data-testid="ws-admin-cache-review-tiles">
        <li v-for="tile in tiles" :key="tile.key" class="tile" :class="{ 'is-warn': tile.key === 'differ' && tile.n > 0 }" :data-tile="tile.key" aria-hidden="true">
          <span class="tile__n">{{ count(tile.n) }}</span>
          <span class="tile__label">{{ tile.label }}</span>
        </li>
      </ul>

      <fieldset v-if="placeable" class="place" :aria-describedby="roomLine ? `${uid}-room` : undefined" data-testid="ws-admin-cache-review-place">
        <legend class="section">{{ say("place.title") }}</legend>
        <div class="place__cards">
          <label v-for="card in cards" :key="String(card.base)" class="card" :class="{ 'is-on': base === card.base, 'is-off': !card.fits }" :data-place="card.base ? 'base' : 'cache'">
            <input ref="inputs" type="radio" class="card__input" :name="`${uid}-place`" :value="String(card.base)" :checked="base === card.base" :aria-disabled="!card.fits || undefined" :aria-describedby="!card.fits ? `${uid}-why-${card.base}` : undefined" @change="pickCard($event, card)" />
            <span class="card__words">
              <span class="card__name">{{ card.name }}</span>
              <span class="card__note">{{ card.note }}</span>
              <span v-if="!card.fits" :id="`${uid}-why-${card.base}`" class="card__why">{{ card.why }}</span>
            </span>
          </label>
        </div>
        <p v-if="roomLine" :id="`${uid}-room`" class="place__room">{{ roomLine }}</p>
      </fieldset>
      <p v-else class="fixed">{{ say(base ? "intoBase" : "intoCache") }}</p>
    </template>

    <section v-if="review.conflicts" class="differ" data-testid="ws-admin-cache-review-differ">
      <h5 class="section">{{ say("differTitle", { n: count(review.conflicts) }, review.conflicts) }}</h5>
      <div class="differ__row">
        <PgSegmented v-model="choice" :options="choices" :label="say('differLabel')" size="sm" data-testid="ws-admin-cache-review-all" />
        <span v-if="choice === 'each'" class="differ__counts" role="status">{{ say("counts", { keep: count(counts.keep), take: count(counts.take) }) }}</span>
      </div>
      <p class="hint">{{ say("differHint") }}</p>
      <slot name="each" />
    </section>
    <p v-else class="none" data-testid="ws-admin-cache-review-none">{{ say("none") }}</p>
  </div>
</template>

<style scoped>
.check {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.file {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 12px;
  padding: 10px 14px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
}

.file__mark {
  flex: none;
  width: 16px;
  height: 16px;
  color: var(--el-text-color-secondary);
}

.file__words {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.file__name {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  overflow-wrap: anywhere;
}

.file__kind,
.file__size {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.file__size {
  flex: none;
  font-variant-numeric: tabular-nums;
}

.brief {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 12px;
  margin: 0 0 14px;
  padding: 10px 14px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.brief__file {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  overflow-wrap: anywhere;
}

.brief__what {
  flex: 1 1 auto;
  color: var(--el-text-color-regular);
}

.brief__change {
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-weight: 500;
  cursor: pointer;
}

.brief__change:hover {
  text-decoration: underline;
}

.tiles {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
  margin: 0 0 16px;
  padding: 0;
  list-style: none;
}

.tiles.has-4 {
  grid-template-columns: repeat(4, minmax(0, 1fr));
}

.tile {
  display: flex;
  flex-direction: column;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.tile__n {
  font-size: var(--pg-font-body);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  line-height: var(--pg-line-ui);
}

.tile__label {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.tile.is-warn .tile__n {
  color: var(--pg-warning-text);
}

.section {
  margin: 0 0 8px;
  padding: 0;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.place {
  margin: 0 0 16px;
  padding: 0;
  border: 0;
}

.place__cards {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}

.card {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 12px 14px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  cursor: pointer;
}

.card.is-on {
  border: 2px solid var(--pg-solid);
  padding: 11px 13px;
}

.card.is-off {
  background: var(--el-fill-color-extra-light);
  color: var(--el-text-color-secondary);
  cursor: default;
}

.card__input {
  flex: none;
  width: 16px;
  height: 16px;
  margin: 3px 0 0;
  accent-color: var(--pg-solid);
}

.card__input:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}

.card__words {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.card__name {
  font-weight: 600;
}

.card__note {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.card.is-off .card__name {
  font-weight: 500;
}

.card__why {
  margin-top: 6px;
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.place__room,
.hint,
.fixed {
  margin: 6px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.fixed {
  margin: 0 0 14px;
  color: var(--el-text-color-regular);
}

.differ {
  margin-bottom: 4px;
}

.differ__row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 14px;
}

.differ__counts {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.none {
  margin: 0;
  color: var(--el-text-color-regular);
}

/* 63 at phone width: the cards one above the other; what was found folded. */
@media (max-width: 600px) {
  .place__cards {
    grid-template-columns: minmax(0, 1fr);
  }

  .tiles.has-4 {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .differ__row :deep(.pg-seg) {
    width: 100%;
  }
}
</style>
