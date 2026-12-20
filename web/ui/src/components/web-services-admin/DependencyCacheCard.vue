<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { formatDay } from "@/agent/timeText";
import type { DependencySeed } from "@/api/webDependencies";
import { PgButton } from "@/components/base";
import { Check, Clock, Close } from "@/components/icons/lineIcons";
import AdminCard from "./AdminCard.vue";
import CacheCleanDialog from "./CacheCleanDialog.vue";
import CacheExportDialog from "./CacheExportDialog.vue";
import CacheImportDialog from "./CacheImportDialog.vue";
import { sayBytes } from "./amounts";
import { amountIn } from "./cacheScope";
import type { DependenciesStore } from "./useDependencies";
import { sayWhen } from "./whenWords";

/** What was fetched for builds and kept (ui-details 62). Two lines: the base
 *  library, which is not within the limit and which nothing removes to make
 *  room, and what else there is, which is within it and has the meter. An
 *  import that waits says until when; what the installation came with is a
 *  line of each file. Export, import and clean are beside the name. */
const props = defineProps<{ store: DependenciesStore }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.cache.${key}`, params, n);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const count = (n: number) => new Intl.NumberFormat(String(locale.value)).format(n);

const cache = computed(() => props.store.state.value!.cache);
const counting = computed(() => !!cache.value.counting);
/** The limit is of what is not in the base library. */
const own = computed(() => amountIn(cache.value, "cache").bytes);
const base = computed(() => (props.store.hasBase.value ? amountIn(cache.value, "base") : { bytes: 0, entries: 0 }));
/** A line of the base library where there is one, or one is being counted. */
const showBase = computed(() => props.store.hasBase.value && (base.value.entries > 0 || counting.value));
const share = computed(() => (cache.value.limit_bytes ? Math.min(1, own.value / cache.value.limit_bytes) : 0));
/** From nine tenths on the meter and its numbers are amber, and two ways out are said. */
const full = computed(() => !counting.value && share.value >= 0.9);
/** Nothing at all: there is nothing to export or clean. */
const empty = computed(() => !counting.value && !cache.value.entries);
const note = computed(() => (counting.value ? say("countingNote") : full.value ? say("fullNote") : empty.value ? say("empty") : ""));
/** "3.2 GB / 10 GB" read as a sentence. */
const meterText = computed(() => say("meter", { used: size(own.value), limit: size(cache.value.limit_bytes) }));
/** The proxy did not answer just now: nothing is changed meanwhile. */
const frozen = computed(() => props.store.stale.value);

/** What the installation came with, as far as it is there still. */
const seeds = computed(() => (props.store.state.value?.seeds ?? []).filter((seed) => !seed.gone));
function seedLine(seed: DependencySeed): { text: string; mark: "done" | "busy" | "wait" | "bad" } {
  switch (seed.state) {
    case "importing":
      return { text: say("seedState.importing"), mark: "busy" };
    case "pending":
      return { text: say("seedState.pending"), mark: "wait" };
    case "new":
      return { text: say("seedState.new"), mark: "wait" };
    case "failed": {
      const reason = seed.code === "INVALID_ARCHIVE" ? say("seed.invalid") : seed.code === "CACHE_LIMIT" ? say("seed.tooMany") : seed.error ?? "";
      return { text: say("seedState.failed", { reason }), mark: "bad" };
    }
    default: {
      const n = seed.result ? seed.result.added + (seed.result.merged ?? 0) : 0;
      return { text: say("seedState.done", { when: seed.at ? formatDay(Date.parse(seed.at)) : "", n: count(n) }, n), mark: "done" };
    }
  }
}

const dialog = ref<"" | "export" | "import" | "clean" | "review">("");
const waiting = computed(() => props.store.waiting.value);
/** What waits, and of how many files there is to choose. */
const waitingText = computed(() => {
  const now = waiting.value;
  if (!now) return "";
  const n = now.conflicts;
  const what = now.local ? "Local" : "";
  return n ? say(`waiting${what}`, { n }, n) : say(`waiting${what}None`);
});
const until = computed(() => (waiting.value ? say("waitingUntil", { when: sayWhen(t, Date.parse(waiting.value.expires)) }) : ""));
</script>

<template>
  <AdminCard :title="say('title')" :hint="say(store.hasLocal.value ? 'hintLocal' : 'hint')" :level="4" data-testid="ws-admin-cache">
    <template #actions>
      <PgButton size="sm" :disabled="frozen || empty" data-testid="ws-admin-cache-export" @click="dialog = 'export'">{{ say("exportOpen") }}</PgButton>
      <PgButton size="sm" :disabled="frozen" data-testid="ws-admin-cache-import" @click="dialog = 'import'">{{ say("importOpen") }}</PgButton>
      <PgButton size="sm" :disabled="frozen || empty" data-testid="ws-admin-cache-clean" @click="dialog = 'clean'">{{ say("cleanOpen") }}</PgButton>
    </template>

    <dl class="amounts" :class="{ 'is-counting': counting }">
      <div v-if="showBase" class="amount" data-testid="ws-admin-cache-base">
        <dt class="amount__label">{{ say("base") }}</dt>
        <dd class="amount__value">
          <span v-if="counting" class="amount__blank" aria-hidden="true" />
          <template v-else>{{ say("baseAmount", { n: count(base.entries), size: size(base.bytes) }, base.entries) }}</template>
        </dd>
        <dd class="amount__note">{{ counting ? say("countingShort") : say("baseNote") }}</dd>
      </div>
      <div class="amount" :class="{ 'is-full': full }" data-testid="ws-admin-cache-rest">
        <dt class="amount__label">{{ showBase ? say("rest") : say("used") }}</dt>
        <dd class="amount__value" data-testid="ws-admin-cache-used">
          <span v-if="counting" class="amount__blank" aria-hidden="true" />
          <template v-else>{{ size(own) }}</template><span class="amount__limit">{{ " / " }}{{ size(cache.limit_bytes) }}</span>
        </dd>
        <dd class="amount__meter">
          <div class="track" role="meter" :aria-valuenow="own" aria-valuemin="0" :aria-valuemax="cache.limit_bytes" :aria-label="showBase ? say('rest') : say('used')" :aria-valuetext="meterText"><span :style="{ width: `${share * 100}%` }" /></div>
          <span class="amount__note">{{ counting ? say("countingShort") : full ? say("fullShort") : say("restNote") }}</span>
        </dd>
      </div>
    </dl>
    <p v-if="note" class="cache__note" data-testid="ws-admin-cache-note">{{ note }}</p>

    <div v-if="waiting" class="waiting" role="status" data-testid="ws-admin-cache-waiting">
      <span class="waiting__dot" aria-hidden="true" />
      <div class="waiting__words">
        <span class="waiting__what">{{ waitingText }}</span>
        <span class="waiting__until">{{ until }}</span>
      </div>
      <PgButton size="sm" :disabled="frozen" data-testid="ws-admin-cache-waiting-open" @click="dialog = 'review'">{{ say("waitingOpen") }}</PgButton>
    </div>

    <section v-if="seeds.length" class="seeds" data-testid="ws-admin-cache-seeds">
      <h5 class="seeds__title">{{ say("seedsTitle") }}</h5>
      <ul class="seeds__list" role="status">
        <li v-for="seed in seeds" :key="seed.name" class="seed" :class="`is-${seedLine(seed).mark}`" :data-state="seed.state">
          <span class="seed__mark" aria-hidden="true">
            <Check v-if="seedLine(seed).mark === 'done'" />
            <span v-else-if="seedLine(seed).mark === 'busy'" class="seed__dot" />
            <Clock v-else-if="seedLine(seed).mark === 'wait'" />
            <Close v-else />
          </span>
          <span class="seed__name">{{ seed.name }}</span>
          <span class="seed__state">{{ seedLine(seed).text }}</span>
        </li>
      </ul>
    </section>

    <CacheExportDialog :open="dialog === 'export'" :store="store" @close="dialog = ''" />
    <CacheImportDialog :open="dialog === 'import' || dialog === 'review'" :resume="dialog === 'review'" :store="store" @close="dialog = ''" @clean="dialog = 'clean'" />
    <CacheCleanDialog :open="dialog === 'clean'" :store="store" @close="dialog = ''" />
  </AdminCard>
</template>

<style scoped>
/* Two lines of a table: what it is, how much, and what that means. */
.amounts {
  margin: 0;
  padding: 0 16px;
}

.amount {
  display: grid;
  grid-template-columns: 136px 196px minmax(0, 1fr);
  align-items: center;
  gap: 4px 0;
  min-height: 48px;
  padding: 8px 0;
  border-top: 1px solid var(--el-border-color-extra-light);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.amount:first-child {
  border-top: 0;
}

.amount__label {
  color: var(--el-text-color-primary);
  font-weight: 600;
}

.amount dd {
  margin: 0;
  min-width: 0;
}

.amount__value {
  color: var(--el-text-color-primary);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.amount__limit {
  color: var(--el-text-color-secondary);
}

.amount__note {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.amount__meter {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

/* Counted still: the place of a number, drawn. */
.amount__blank {
  display: inline-block;
  width: 64px;
  height: 10px;
  border-radius: var(--pg-radius-full);
  background: var(--el-fill-color);
  vertical-align: middle;
}

/* A full cache is nothing to warn of: what was not used for longest goes. From
   nine tenths on, there are two ways out to be said. */
.track {
  height: 4px;
  overflow: hidden;
  border-radius: 2px;
  background: var(--el-fill-color);
}

.track span {
  display: block;
  height: 4px;
  border-radius: 2px;
  background: var(--pg-solid);
}

.amount.is-full .amount__value,
.amount.is-full .amount__note {
  color: var(--pg-warning-text);
}

.amount.is-full .track span {
  background: var(--el-color-warning);
}

.cache__note {
  margin: 0;
  padding: 2px 16px 12px;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

/* An import that waits: set apart, in the accent's wash, with until when. */
.waiting {
  display: flex;
  align-items: center;
  gap: 10px;
  margin: 4px 16px 12px;
  padding: 10px 12px;
  border: 1px solid var(--pg-accent-line);
  border-radius: var(--pg-radius-control);
  background: var(--pg-accent-wash);
}

.waiting__dot {
  flex: none;
  align-self: flex-start;
  width: 8px;
  height: 8px;
  margin-top: 6px;
  border-radius: 50%;
  background: var(--el-color-primary);
}

.waiting__words {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.waiting__what {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}

.waiting__until {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.waiting :deep(.pg-btn) {
  flex: none;
}

/* What the installation came with: a line of each file. */
.seeds {
  padding: 0 16px 12px;
}

.seeds__title {
  margin: 4px 0 2px;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.seeds__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.seed {
  display: grid;
  grid-template-columns: 16px minmax(0, 252px) minmax(0, 1fr);
  align-items: baseline;
  gap: 4px 10px;
  padding: 8px 0;
  border-top: 1px solid var(--el-border-color-extra-light);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.seed:first-child {
  border-top: 0;
}

.seed__mark {
  display: flex;
  align-self: center;
  color: var(--el-text-color-secondary);
}

.seed__mark svg {
  width: 13px;
  height: 13px;
}

.seed.is-done .seed__mark {
  color: var(--pg-success-text);
}

.seed.is-bad .seed__mark,
.seed.is-bad .seed__state {
  color: var(--pg-danger-text);
}

.seed__dot {
  width: 8px;
  height: 8px;
  margin: 2px;
  border-radius: 50%;
  background: var(--el-color-primary);
}

.seed__name {
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-note);
  overflow-wrap: anywhere;
}

.seed__state {
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}

@media (max-width: 720px) {
  .amount {
    grid-template-columns: minmax(0, 1fr) auto;
  }

  .amount__label {
    grid-column: 1;
  }

  .amount__value {
    grid-column: 2;
    text-align: end;
  }

  .amount__note,
  .amount__meter {
    grid-column: 1 / -1;
  }

  .seed {
    grid-template-columns: 16px minmax(0, 1fr);
  }

  .seed__state {
    grid-column: 2;
  }
}

@media (forced-colors: active) {
  .track {
    outline: 1px solid CanvasText;
  }

  .track span {
    forced-color-adjust: none;
    background: CanvasText;
  }
}
</style>
