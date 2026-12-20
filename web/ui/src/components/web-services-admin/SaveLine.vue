<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { PreviewOverLimit, PreviewRestart, PreviewService } from "@/api/webServicesAdmin";
import { PgButton } from "@/components/base";
import { Warning } from "@/components/icons/lineIcons";
import { dependencyReason, serviceReason } from "./adminProblem";
import { sayAmount, sayNames } from "./amounts";
import { underWay } from "./saveImpact";
import { FIELD_NAMES, type RepositoryField } from "./repositoryDraft";
import type { WebServicesPageStore } from "./useWebServicesPage";

/**
 * The line under the page's name. It says what the page is for; while there are
 * edits a save would be felt by services, it says by which, and after a save,
 * how their restarts go. It stays in sight while the page scrolls: the fields
 * are far from the Save button, and what a save does has to be read before it
 * is pressed. Nothing to say means nothing here but the page's own line, so the
 * page under it never moves by itself.
 */
const props = defineProps<{ store: WebServicesPageStore }>();
const { t, locale } = useI18n();
const { changeCount, impact, previewProblem, held, askAgain, saveProblem, restarts } = props.store.policy;
const dependencies = props.store.dependencies;
/** Why a save did not go through. */
const failure = computed(() => saveProblem.value);

const open = ref(false);
const listId = useId();

/** A repository that could not be saved, or not yet. */
const repositoryProblem = computed(() => {
  const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.repos.${key}`, params);
  const about = (field: RepositoryField, key: string) => say("about", { what: say(`form.${FIELD_NAMES[field]}`), says: say(`problem.${key}`) });
  const waiting = dependencies.blocked.value;
  if (waiting) {
    const [field, key] = Object.entries(dependencies.problems(waiting))[0] ?? [];
    return field && key ? say("blocked", { name: say(`name.${waiting}`), problem: about(field as RepositoryField, key) }) : "";
  }
  const [kind, refusal] = [...dependencies.refusals.value][0] ?? [];
  if (!kind || !refusal) return "";
  return say("refused", { name: say(`name.${kind}`), reason: refusal.about ? about(refusal.about.field, refusal.about.key) : dependencyReason(refusal) });
});

type Say = "saveFailed" | "repository" | "previewFailed" | "impact" | "restarts" | "desc";
const say = computed<Say>(() => {
  if (failure.value) return "saveFailed";
  if (repositoryProblem.value) return "repository";
  if (changeCount.value && previewProblem.value) return "previewFailed";
  if (changeCount.value && impact.value) return "impact";
  if (restarts.value.length) return "restarts";
  return "desc";
});
// A list belongs to what it is the list of.
watch(say, () => { open.value = false; });
/** How the line is marked: as a warning, as something that went wrong, or not. */
const mark = computed<"" | "warn" | "bad">(() => {
  if (say.value === "saveFailed" || say.value === "repository") return "bad";
  if (say.value === "restarts") return restarts.value.some((row) => row.state === "failed") && !restarts.value.some(underWay) ? "bad" : "";
  return say.value === "desc" ? "" : "warn";
});

const names = (rows: readonly { name: string }[]) => sayNames(rows.map((row) => row.name), String(locale.value));
const counted = (key: string, rows: readonly { name: string }[]) =>
  t(`webServiceSettings.save.${key}`, { count: rows.length, names: names(rows) }, rows.length);

const sentences = computed<string[]>(() => {
  if (say.value === "restarts") {
    const going = restarts.value.filter(underWay);
    const failed = restarts.value.filter((row) => row.state === "failed");
    if (going.length) return [counted("restarting", going)];
    if (failed.length) return [counted("restartFailed", failed)];
    return [counted("restarted", restarts.value)];
  }
  if (say.value !== "impact" || !impact.value) return [];
  const { restarts: again, kept, overLimit } = impact.value;
  return [
    ...(again.length ? [counted("willRestart", again)] : []),
    ...(kept.length ? [counted("cannotRestart", kept)] : []),
    ...(overLimit.length ? [counted("overLimit", overLimit)] : []),
  ];
});

const amount = (field: string, value: number) => sayAmount(t, String(locale.value), field, value);
const what = (field: string) => t(`webServiceSettings.field.${field}`);
/** Changes are listed the way names are; sentences are set apart as sentences. */
const listed = (parts: string[]) => sayNames(parts, String(locale.value), parts.length);
const said = (parts: string[]) => parts.join(t("webServiceSettings.save.between"));

function changeText(row: PreviewRestart): string {
  return listed(row.changes.map((c) => t("webServiceSettings.save.change", { what: what(c.field), from: amount(c.field, c.from), to: amount(c.field, c.to) })));
}
function excessText(row: PreviewOverLimit): string {
  return said(row.excess.map((e) => {
    const key = e.own > e.limit ? (row.restarted ? "ownRestarted" : "own") : "running";
    return t(`webServiceSettings.save.${key}`, { what: what(e.field), has: amount(e.field, e.own > e.limit ? e.own : e.running), limit: amount(e.field, e.limit) });
  }));
}
/** Which kind it is and whose, where the server says whose. */
function kindText(row: PreviewService): string {
  const kind = t(row.unit ? "webServiceSettings.save.standing" : "webServiceSettings.save.inSession");
  return row.account ? `${kind} · ${row.account}` : kind;
}

const blocks = computed(() => {
  if (say.value === "restarts") {
    return [{
      id: "restarts", title: "",
      rows: restarts.value.map((row) => ({
        id: row.service_id, name: row.name, kind: "",
        text: t(`webServiceSettings.restart.${row.state}`) + (row.error ? ` · ${serviceReason(row.error)}` : ""),
        bad: row.state === "failed",
      })),
    }];
  }
  if (say.value !== "impact" || !impact.value) return [];
  const { restarts: again, kept, overLimit } = impact.value;
  return [
    { id: "again", title: t("webServiceSettings.save.listRestart"), rows: again.map((row) => ({ id: row.service_id, name: row.name, kind: kindText(row), text: changeText(row), bad: false })) },
    { id: "kept", title: t("webServiceSettings.save.listKept"), rows: kept.map((row) => ({ id: row.service_id, name: row.name, kind: kindText(row), text: serviceReason(row.error!), bad: false })) },
    { id: "over", title: t("webServiceSettings.save.listOver"), rows: overLimit.map((row) => ({ id: row.service_id, name: row.name, kind: kindText(row), text: excessText(row), bad: false })) },
  ].filter((block) => block.rows.length);
});
</script>

<template>
  <header class="save-line" data-testid="ws-admin-head">
    <div class="save-line__row">
      <h2 class="save-line__title">{{ t("webServiceSettings.title") }}</h2>
      <!-- One live region whatever it says, so that a change of it is spoken. -->
      <div class="save-line__say" role="status">
        <p v-if="say === 'desc'" class="save-line__desc">{{ t(dependencies.state.value ? "webServiceSettings.descDependencies" : "webServiceSettings.desc") }}</p>
        <template v-else>
          <Warning v-if="mark" class="save-line__mark" :class="{ 'is-bad': mark === 'bad' }" />
          <p class="save-line__text" :class="{ 'is-bad': mark === 'bad' && say !== 'restarts' }">
            <template v-if="say === 'saveFailed'">{{ t("webServiceSettings.save.failed", { reason: failure?.message ?? "" }) }}</template>
            <template v-else-if="say === 'repository'">{{ repositoryProblem }}</template>
            <template v-else-if="say === 'previewFailed'">{{ t(previewProblem?.status === 400 ? "webServiceSettings.save.refused" : "webServiceSettings.save.unknown", { reason: previewProblem?.message ?? "" }) }}</template>
            <template v-else>{{ said(sentences) }}</template>
            <strong v-if="held && say !== 'saveFailed' && say !== 'repository'" class="save-line__held">{{ t("webServiceSettings.save.held") }}</strong>
          </p>
        </template>
      </div>
      <PgButton v-if="say === 'previewFailed'" size="sm" @click="askAgain">{{ t("common.retry") }}</PgButton>
      <PgButton v-else-if="blocks.length" size="sm" :aria-expanded="open" :aria-controls="listId" data-testid="ws-admin-impact-toggle" @click="open = !open">
        {{ t(open ? "webServiceSettings.save.hide" : "webServiceSettings.save.show") }}
      </PgButton>
    </div>
    <div v-if="open && blocks.length" :id="listId" class="save-line__list" tabindex="0" role="region" :aria-label="t('webServiceSettings.save.list')" data-testid="ws-admin-impact">
      <div v-for="block in blocks" :key="block.id" class="save-line__block">
        <h3 v-if="block.title" class="save-line__head">{{ block.title }}</h3>
        <ul>
          <li v-for="row in block.rows" :key="row.id">
            <span class="save-line__name">{{ row.name }}</span>
            <span v-if="row.kind" class="save-line__kind">{{ row.kind }}</span>
            <span class="save-line__what" :class="{ 'is-bad': row.bad }">{{ row.text }}</span>
          </li>
        </ul>
      </div>
    </div>
  </header>
</template>

<style scoped>
.save-line {
  position: sticky;
  z-index: 2;
  top: 0;
  border-bottom: 1px solid var(--el-border-color-lighter);
  background: var(--el-bg-color);
}

/* It sticks at the edge of the pane's padding or of the pane, as the browser
   has it; what scrolls by above it does not show. */
.save-line::before {
  content: "";
  position: absolute;
  right: 0;
  bottom: 100%;
  left: 0;
  height: 24px;
  background: inherit;
}

.save-line__row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 40px;
  padding-bottom: 8px;
}

.save-line__title {
  flex: none;
  margin: 0;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-body);
  font-weight: 600;
  line-height: var(--pg-line-body);
}

.save-line__say {
  flex: 1 1 0;
  display: flex;
  align-items: flex-start;
  gap: 6px;
  min-width: 0;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.save-line__desc,
.save-line__text {
  min-width: 0;
  margin: 0;
  overflow-wrap: anywhere;
}

.save-line__desc {
  color: var(--el-text-color-secondary);
}

.save-line__text {
  color: var(--el-text-color-primary);
}

.save-line__text.is-bad,
.save-line__what.is-bad {
  color: var(--pg-danger-text);
}

.save-line__held {
  display: block;
  font-weight: 600;
}

.save-line__mark {
  flex: none;
  width: 16px;
  height: 16px;
  margin-top: 2px;
  color: var(--pg-warning-text);
}

.save-line__mark.is-bad {
  color: var(--pg-danger-text);
}

.save-line__list {
  max-height: 40vh;
  margin-bottom: 12px;
  padding: 10px 12px;
  overflow-y: auto;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-extra-light);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.save-line__block + .save-line__block {
  margin-top: 10px;
}

.save-line__head {
  margin: 0 0 2px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

.save-line__list ul {
  margin: 0;
  padding: 0;
  list-style: none;
}

.save-line__list li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  column-gap: 8px;
  padding: 4px 0;
}

.save-line__name {
  min-width: 0;
  overflow-wrap: anywhere;
  font-weight: 500;
}

.save-line__kind {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.save-line__what {
  flex: 1 1 260px;
  min-width: 0;
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}

@media (max-width: 720px) {
  .save-line__row {
    flex-wrap: wrap;
    gap: 2px 12px;
  }

  .save-line__title {
    flex: 1 0 100%;
  }
}
</style>
