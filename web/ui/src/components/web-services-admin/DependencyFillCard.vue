<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { formatDay, formatRelativeTime, formatSentTime } from "@/agent/timeText";
import { fillExportURL, missingListURL } from "@/api/webDependencies";
import type { CapabilityView } from "@/api/webServicesAdmin";
import { PgButton, toast, vTip } from "@/components/base";
import { Check, Download, Warning } from "@/components/icons/lineIcons";
import AdminCard from "./AdminCard.vue";
import DependencyFillDialog from "./DependencyFillDialog.vue";
import { adminProblem, dependencyReason } from "./adminProblem";
import { sayBytes, sayNames } from "./amounts";
import { sayMachine, thisMachine } from "./fillMachine";
import { missedThing } from "./fillWords";
import type { DependencyFillStore, MissedThing } from "./useDependencyFill";

/**
 * Filling in dependencies (ui-details 64): two machines, three steps. Over
 * all of it the three steps, the one of this machine marked. On the machine
 * without a network, what builds did not get, as a table and as a list to
 * download, which says what machine it is; what was filled in since stays
 * struck through until the next build. On the one that can reach the
 * repositories, the last fill and the file to take back. A fill goes on while
 * the page is closed.
 */
const props = defineProps<{ store: DependencyFillStore; types?: CapabilityView | null }>();
const { t, te, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.fill.${key}`, params, n);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const count = (n: number) => new Intl.NumberFormat(String(locale.value)).format(n);
const kindName = (kind: string) => t(`webServiceSettings.repos.name.${kind}`);

const deps = props.store.dependencies;
/** A machine without any repository is the one without a network: its step is the first. */
const offline = computed(() => deps.noRepositories.value);
const frozen = computed(() => deps.stale.value);
const route = computed(() => [say("route.missing"), say("route.fill"), say("route.import")]);
const here = computed(() => (offline.value ? 0 : 1));

const SHOWN = 8;
const missed = computed(() => props.store.missed.value);
const missing = computed(() => props.store.missing.value);
const listed = computed(() => missed.value.slice(0, SHOWN));
const kinds = computed(() => sayNames(props.store.missingKinds.value.map((row) => say("kindCount", { kind: kindName(row.kind), n: count(row.count) }, row.count)), String(locale.value), 4));
const why = (thing: MissedThing) => say(te(`webServiceSettings.fill.why.${thing.code}`) ? `why.${thing.code}` : "why.error");
const when = (at: string) => {
  const ts = Date.parse(at);
  return Date.now() - ts < 2 * 86_400_000 ? formatSentTime(ts) : formatDay(ts);
};
const machine = computed(() => sayMachine(t, String(locale.value), thisMachine(props.types)));

const fill = computed(() => props.store.fill.value);
const running = computed(() => fill.value?.state === "running");
const share = computed(() => (fill.value && fill.value.found ? Math.min(1, fill.value.done / fill.value.found) : 0));
const last = computed(() => {
  const now = fill.value;
  if (!now || running.value) return "";
  const whenDone = now.finished ? formatRelativeTime(Date.parse(now.finished)) : "";
  const n = now.fetched + now.present;
  let line = say(now.state === "stopped" ? "lastStopped" : "last", { n: count(n), size: size(now.bytes), when: whenDone }, n);
  // What was asked for once more: what then came is among what was got, the rest among what was not.
  if (now.retried) line += say("lastRetried", { n: count(now.retried) }, now.retried);
  if (now.failed) line += say("lastFailed", { n: count(now.failed) }, now.failed);
  return line;
});
const packageLine = computed(() => {
  const now = fill.value;
  if (!now?.entries || running.value) return "";
  const forWhat = sayMachine(t, String(locale.value), now.target);
  return [forWhat ? say("packageFor", { machine: forWhat }) : "", now.export_name ?? ""].filter(Boolean).join(" · ");
});

const dialog = ref<"" | "new" | "view">("");

/** A download, once the proxy answers: the browser says nothing of a refusal. */
async function download(url: string) {
  try {
    await props.store.api.state();
    const link = document.createElement("a");
    link.href = url;
    link.download = "";
    link.click();
  } catch (cause) {
    toast(dependencyReason(adminProblem(cause)), { tone: "error" });
  }
}
</script>

<template>
  <AdminCard :title="say('title')" :hint="say('hint')" :level="4" data-testid="ws-admin-fill">
    <ol class="route" :aria-label="say('route.label')" data-testid="ws-admin-fill-route">
      <li v-for="(step, i) in route" :key="step" class="route__step" :class="{ 'is-here': i === here }" :aria-current="i === here ? 'step' : undefined">
        <span class="route__n" aria-hidden="true">{{ i + 1 }}</span><span class="route__name">{{ step }}</span>
      </li>
    </ol>

    <section class="part" data-testid="ws-admin-fill-here">
      <div class="part__head">
        <div class="part__words">
          <h5 class="part__label">{{ say("missingLabel") }}</h5>
          <p class="part__text" data-testid="ws-admin-fill-missing">{{ missing.length ? say("missingSome", { n: count(missing.length), kinds }, missing.length) : say("missingNone") }}</p>
        </div>
        <PgButton v-if="missing.length" size="sm" class="part__act" :disabled="frozen" data-testid="ws-admin-fill-missing-download" @click="download(missingListURL())"><Download class="act__mark" aria-hidden="true" />{{ say("download") }}</PgButton>
      </div>
      <div v-if="missed.length" class="missed" role="table" :aria-label="say('missingLabel')" data-testid="ws-admin-fill-missing-list">
        <div class="missed__row is-head" role="row">
          <span role="columnheader">{{ say("col.kind") }}</span><span role="columnheader">{{ say("col.thing") }}</span><span role="columnheader">{{ say("col.why") }}</span><span role="columnheader" class="missed__times">{{ say("col.times") }}</span>
        </div>
        <div v-for="thing in listed" :key="`${thing.kind} ${thing.path}`" class="missed__row" :class="{ 'is-filled': thing.present }" role="row">
          <span class="missed__kind" role="cell">{{ kindName(thing.kind) }}</span>
          <span v-tip="missedThing(thing.kind, thing.path)" class="missed__thing" role="cell"><s v-if="thing.present">{{ missedThing(thing.kind, thing.path) }}</s><template v-else>{{ missedThing(thing.kind, thing.path) }}</template></span>
          <span class="missed__why" role="cell"><template v-if="thing.present"><Check class="missed__mark" aria-hidden="true" />{{ say("filled") }}</template><template v-else>{{ why(thing) }}</template></span>
          <span class="missed__times" role="cell">{{ say("timesAt", { n: count(thing.count), when: when(thing.at) }, thing.count) }}</span>
        </div>
      </div>
      <p v-if="missed.length > listed.length" class="part__note">{{ say("more", { n: count(missed.length - listed.length) }, missed.length - listed.length) }}</p>
      <p v-if="missing.length" class="part__note">{{ machine ? say("machine", { machine }) : say("machineUnknown") }}</p>
    </section>

    <section class="part is-for" data-testid="ws-admin-fill-for">
      <h5 class="part__label">{{ say("forLabel") }}</h5>
      <p v-if="!store.hasFill.value" class="old" data-testid="ws-admin-fill-old"><Warning class="old__mark" aria-hidden="true" /><span>{{ say("tooOld") }}</span></p>
      <template v-else-if="running && fill">
        <div class="part__head">
          <p class="part__text" data-testid="ws-admin-fill-running">{{ say("running", { done: count(fill.done), found: count(fill.found) }) }}</p>
          <PgButton size="sm" class="part__act" data-testid="ws-admin-fill-view" @click="dialog = 'view'">{{ say("view") }}</PgButton>
        </div>
        <div class="track" role="progressbar" :aria-valuenow="Math.round(share * 100)" aria-valuemin="0" aria-valuemax="100" :aria-label="say('runningLabel')" :aria-valuetext="say('running', { done: count(fill.done), found: count(fill.found) })"><span :style="{ width: `${share * 100}%` }" /></div>
        <p class="part__note">{{ say("runningNote") }}</p>
      </template>
      <div v-else-if="fill" class="part__head">
        <div class="part__words">
          <p class="part__text" data-testid="ws-admin-fill-last">{{ last }}</p>
          <p v-if="packageLine" class="part__package" data-testid="ws-admin-fill-package-line">{{ packageLine }}</p>
        </div>
        <div class="part__acts">
          <PgButton size="sm" data-testid="ws-admin-fill-view" @click="dialog = 'view'">{{ say("view") }}</PgButton>
          <PgButton v-if="!offline" size="sm" :disabled="frozen" data-testid="ws-admin-fill-open" @click="dialog = 'new'">{{ say("again") }}</PgButton>
          <PgButton v-if="fill.entries" size="sm" variant="solid" :disabled="frozen" data-testid="ws-admin-fill-package" @click="download(fillExportURL())"><Download class="act__mark" aria-hidden="true" />{{ say("package") }}</PgButton>
        </div>
      </div>
      <p v-else-if="offline" class="part__text" data-testid="ws-admin-fill-offline">{{ say("noRepos") }}</p>
      <div v-else class="part__head">
        <p class="part__text">{{ say("forNone") }}</p>
        <PgButton size="sm" class="part__act" :disabled="frozen" data-testid="ws-admin-fill-open" @click="dialog = 'new'">{{ say("open") }}</PgButton>
      </div>
    </section>
    <DependencyFillDialog :open="!!dialog" :view="dialog === 'view'" :store="store" :types="types" @close="dialog = ''" @download="download(fillExportURL())" />
  </AdminCard>
</template>

<style scoped>
/* Two machines, three steps: the one of this machine has the red mark. */
.route {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  margin: 0 16px 12px;
  padding: 8px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  list-style: none;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.route__step {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--el-text-color-regular);
}

.route__step + .route__step::before {
  content: "›";
  margin-right: 6px;
  color: var(--el-text-color-placeholder);
}

.route__n {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border: 1px solid var(--el-border-color-darker);
  border-radius: 50%;
  font-variant-numeric: tabular-nums;
}

.route__step.is-here {
  color: var(--el-text-color-primary);
  font-weight: 600;
}

.route__step.is-here .route__n {
  border-color: var(--el-color-danger);
  background: var(--el-color-danger);
  color: var(--el-color-white);
}

.part {
  padding: 4px 16px 14px;
}

.part.is-for {
  margin: 0 16px;
  padding: 12px 0 14px;
  border-top: 1px solid var(--el-border-color-light);
}

.part__head {
  display: flex;
  align-items: center;
  gap: 8px 16px;
}

.part__words {
  flex: 1 1 auto;
  min-width: 0;
}

.part__label {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 400;
  line-height: var(--pg-line-note);
}

.part__text {
  flex: 1 1 auto;
  min-width: 0;
  margin: 0;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}

.part__package {
  margin: 2px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.part__act,
.part__acts {
  flex: none;
}

.part__acts {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
}

.act__mark {
  width: 13px;
  height: 13px;
  margin-right: 4px;
}

.part__note {
  margin: 6px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

/* What this machine misses: a table of four columns. */
.missed {
  margin-top: 10px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.missed__row {
  display: grid;
  grid-template-columns: 68px minmax(0, 1fr) minmax(0, 220px) 132px;
  align-items: baseline;
  gap: 4px 12px;
  padding: 7px 12px;
  border-top: 1px solid var(--el-border-color-extra-light);
}

.missed__row.is-head {
  border-top: 0;
  color: var(--el-text-color-secondary);
  font-weight: 500;
}

.missed__kind {
  color: var(--el-text-color-regular);
}

.missed__thing {
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.missed__why {
  min-width: 0;
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}

.missed__times {
  color: var(--el-text-color-secondary);
  font-variant-numeric: tabular-nums;
  text-align: end;
}

.missed__row.is-filled .missed__thing,
.missed__row.is-filled .missed__kind {
  color: var(--el-text-color-secondary);
}

.missed__row.is-filled .missed__why {
  color: var(--pg-success-text);
}

.missed__mark {
  width: 12px;
  height: 12px;
  margin-right: 4px;
  vertical-align: -1px;
}

.old {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  margin: 6px 0 0;
  padding: 10px 12px;
  border: 1px solid var(--el-color-warning-light-7);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.old__mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 3px;
}

.track {
  height: 4px;
  margin-top: 8px;
  overflow: hidden;
  border-radius: 2px;
  background: var(--el-fill-color);
}

.track span {
  display: block;
  height: 4px;
  border-radius: 2px;
  background: var(--pg-solid);
  transition: width var(--pg-dur-mid) var(--pg-ease);
}

@media (prefers-reduced-motion: reduce) {
  .track span {
    transition: none;
  }
}

/* 64 at phone width: the steps one under the other; each miss on three lines;
   the button to download the list a row of its own, 48 high. */
@media (max-width: 720px) {
  .route {
    flex-direction: column;
    align-items: flex-start;
  }

  .route__step + .route__step::before {
    content: none;
  }

  .part__head {
    flex-wrap: wrap;
  }

  .part__head > .part__act,
  .part__acts {
    flex: 1 1 100%;
  }

  .part__head > .part__act {
    order: 9;
    height: 48px;
  }

  .part__acts {
    justify-content: flex-start;
  }

  .missed__row {
    grid-template-columns: minmax(0, 1fr) auto;
  }

  .missed__row.is-head {
    display: none;
  }

  .missed__thing {
    grid-column: 1 / -1;
    white-space: normal;
    overflow-wrap: anywhere;
  }

  .missed__why {
    grid-column: 1 / -1;
  }

  .missed__times {
    grid-row: 1;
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

  .route__step.is-here .route__n {
    forced-color-adjust: none;
    border-color: Highlight;
    background: Highlight;
    color: HighlightText;
  }
}
</style>
