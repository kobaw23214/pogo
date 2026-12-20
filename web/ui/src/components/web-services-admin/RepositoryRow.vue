<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { announce } from "@/a11y/announce";
import { formatRelativeTime } from "@/agent/timeText";
import type { RepositoryKind } from "@/api/webDependencies";
import { PgButton, PgField, PgIconButton } from "@/components/base";
import { Close, Key } from "@/components/icons/lineIcons";
import { IconChevronDown, IconChevronRight } from "../settings/icons";
import "../settings/configPanels.scss";
import RepositoryAccount from "./RepositoryAccount.vue";
import { dependencyReason } from "./adminProblem";
import { moveFocus } from "./moveFocus";
import { addressOf, REPOSITORY_EXAMPLES, shownAddress, SUMDB_EXAMPLE, type RepositoryField } from "./repositoryDraft";
import { checkWords, hostsToAllow, problemWords, type Tone } from "./repositoryWords";
import type { DependenciesStore } from "./useDependencies";

/**
 * One repository (ui-details 55, 62): what it is of, its address with what it
 * has (on the internal network, an account, Go's checksum database), whether
 * it answers and what that means, and a button to ask again. The row opens onto
 * its form (38), which is saved with the page (36).
 */
const props = defineProps<{ store: DependenciesStore; kind: RepositoryKind }>();
const { t } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.repos.${key}`, params);
const inForm = (key: string, params: Record<string, unknown> = {}) => say(`form.${key}`, params);

const uid = useId();
const formId = `${uid}-form`;
const moreId = `${uid}-more`;
const statusId = `${uid}-status`;
const row = ref<HTMLElement | null>(null);

const saved = computed(() => props.store.repositories.value.find((one) => one.kind === props.kind)!);
const draft = computed(() => props.store.draft(props.kind));
const name = computed(() => say(`name.${props.kind}`));
const address = computed(() => addressOf(draft.value));
const open = computed(() => props.store.opened.value.has(props.kind));
const changed = computed(() => props.store.isChanged(props.kind));
const testing = computed(() => props.store.isTesting(props.kind));
const check = computed(() => props.store.checkOf(props.kind));
/** Saving, or the proxy did not answer just now: nothing is asked or changed. */
const busy = computed(() => props.store.saving.value || props.store.stale.value);
const hasAccount = computed(() => (draft.value.account ? draft.value.account.type !== "none" : saved.value.account.saved));

const words = computed(() => (check.value ? checkWords(props.kind, check.value, { account: hasAccount.value, private: draft.value.allowPrivate }) : null));
const status = computed<{ tone: Tone; text: string }>(() => {
  const account = hasAccount.value ? say("accountSaved") : "";
  const joined = (...parts: string[]) => parts.filter(Boolean).join(" · ");
  if (testing.value) return { tone: "idle", text: say("testing") };
  const failed = props.store.testProblem(props.kind);
  if (failed) return { tone: "bad", text: say("testFailed", { reason: dependencyReason(failed) }) };
  if (!address.value) return { tone: "idle", text: joined(say("cacheOnly"), changed.value ? say("unsaved") : "") };
  if (!words.value) return { tone: "idle", text: changed.value ? say("edited") : joined(say("untested"), account) };
  const found = say(words.value.key, words.value.params);
  if (changed.value) return { tone: words.value.tone, text: joined(found, say("unsaved")) };
  return { tone: words.value.tone, text: joined(found, words.value.tone === "bad" ? "" : account) };
});
const missing = computed(() => hostsToAllow(check.value, draft.value.fileHosts));
/** What the state means, or what to do about it: under it, also while the row is closed (62). */
const more = computed(() => (words.value?.more && !testing.value ? say(words.value.more, words.value.params) : ""));
/** What the address has, as it is on the page: marks after it. */
const tags = computed(() => {
  if (!address.value) return [];
  const out: { key: string; text: string; account?: boolean }[] = [];
  if (draft.value.allowPrivate) out.push({ key: "private", text: say("tag.private") });
  if (hasAccount.value) out.push({ key: "account", text: say("tag.account"), account: true });
  if (props.kind === "go" && draft.value.sumdb) out.push({ key: "sumdb", text: say("tag.sumdb") });
  return out;
});
/** What a build did not get last, while that still is how things are. */
const lastProblem = computed(() => {
  const problem = changed.value ? undefined : saved.value.last_problem;
  const why = problemWords(problem);
  if (!problem || !why) return null;
  const lacks = problem.code === "file-host" && problem.host && ![...draft.value.fileHosts, ...missing.value].includes(problem.host);
  return {
    text: say("form.lastProblem", { when: formatRelativeTime(Date.parse(problem.at)), path: problem.path, why: say(why.key, why.params) }),
    hosts: lacks ? [problem.host!] : [],
  };
});

const fieldProblems = computed(() => props.store.problems(props.kind));
const problemText = (field: RepositoryField) => {
  const key = fieldProblems.value[field];
  return key ? say(`problem.${key}`) : "";
};
/** A refusal that is about no field of the form. */
const refusal = computed(() => {
  const refused = props.store.refusals.value.get(props.kind);
  return refused && !refused.about ? dependencyReason(refused) : "";
});

/** Open where something of it is saved, until it is opened or closed by hand:
 *  it does not close under what is being changed in it. */
const moreOpen = ref<boolean | null>(null);
const moreShown = computed(() => moreOpen.value ?? (saved.value.allow_private || !!saved.value.sumdb));
// What is wrong in it is not hidden.
watch(() => problemText("sumdb"), (wrong) => { if (wrong) moreOpen.value = true; });

const action = computed<"fill" | "test" | "retry">(() => (!address.value ? "fill" : status.value.tone === "bad" ? "retry" : "test"));

const toInvalid = () => moveFocus(() => row.value, ".pg-field.is-invalid :is(input, button)");
/** Says what a test that was asked for found; the ones the page makes by itself are only shown. */
function tell() {
  announce(say("about", { what: name.value, says: status.value.text }));
}
async function act() {
  if (action.value === "fill") {
    props.store.toggle(props.kind, true);
    moveFocus(() => row.value, "[data-testid=ws-admin-repo-url]");
    return;
  }
  if (await props.store.test(props.kind)) tell();
  else if (Object.keys(fieldProblems.value).length) toInvalid();
}
// What was pressed goes away with what it did: focus stays in the row.
async function allow(host: string) {
  const done = props.store.allowHost(props.kind, host);
  moveFocus(() => row.value, ".repo__act button");
  if (await done) tell();
}
function forbid(host: string) {
  props.store.edit(props.kind, { fileHosts: draft.value.fileHosts.filter((other) => other !== host) });
  moveFocus(() => row.value, ".repo__hostlist button", "[data-testid=ws-admin-repo-more]");
}
function clear() {
  props.store.edit(props.kind, { url: "" });
  moveFocus(() => row.value, "[data-testid=ws-admin-repo-url]");
}
// Save was pressed, and it is this form that has to be looked at.
watch(() => props.store.blocked.value, (kind) => { if (kind === props.kind) toInvalid(); });
</script>

<template>
  <li ref="row" class="repo" :data-kind="kind" :data-testid="`ws-admin-repo-${kind}`">
    <div class="repo__row" :class="{ 'has-allow': missing.length }">
      <button type="button" class="repo__open" :aria-expanded="open" :aria-controls="open ? formId : undefined" :data-testid="`ws-admin-repo-${kind}-open`" @click="store.toggle(kind)">
        <span class="repo__name"><component :is="open ? IconChevronDown : IconChevronRight" :size="14" class="repo__chevron" />{{ name }}</span>
        <span class="repo__where">
          <span class="repo__address" :class="{ 'is-empty': !address }">{{ address ? shownAddress(address) : say("empty") }}</span>
          <span v-for="tag in tags" :key="tag.key" class="repo__tag" :data-tag="tag.key"><Key v-if="tag.account" class="repo__tag-mark" aria-hidden="true" />{{ tag.text }}</span>
        </span>
      </button>
      <div class="repo__state">
        <span :id="statusId" class="repo__status" :class="`is-${status.tone}`" :data-testid="`ws-admin-repo-${kind}-status`"><span class="repo__dot" aria-hidden="true" /><span class="repo__words">{{ status.text }}</span></span>
      </div>
      <div class="repo__act">
        <PgButton size="sm" :loading="testing" :disabled="busy" :aria-describedby="statusId" :aria-label="say(action === 'fill' ? 'fillOf' : action === 'retry' ? 'retryOf' : 'testOf', { name })" :data-testid="`ws-admin-repo-${kind}-act`" @click="act">
          <template v-if="action === 'test'"><span class="repo__act-long">{{ say("test") }}</span><span class="repo__act-short">{{ say("testShort") }}</span></template>
          <template v-else>{{ action === "fill" ? say("fill") : t("common.retry") }}</template>
        </PgButton>
      </div>
      <p v-if="more" class="repo__more" :data-testid="`ws-admin-repo-${kind}-more`">{{ more }}</p>
      <div v-if="missing.length" class="repo__allows">
        <PgButton v-for="host in missing" :key="host" size="sm" class="repo__allow" :disabled="busy" @click="allow(host)">{{ say("allow", { host }) }}</PgButton>
      </div>
    </div>

    <div v-if="open" :id="formId" class="repo__form pg-form" :data-testid="`ws-admin-repo-${kind}-form`">
      <div class="cfg-grid">
        <PgField :label="inForm('url')" :hint="inForm('urlHint')" :error="problemText('url')">
          <template #default="{ id, describedby, invalid }">
            <el-input :id="id" :model-value="draft.url" class="is-code" :class="{ 'is-invalid': invalid }" :aria-describedby="describedby" :aria-invalid="invalid || undefined" :placeholder="REPOSITORY_EXAMPLES[kind]" :disabled="busy" spellcheck="false" autocapitalize="off" autocomplete="off" data-testid="ws-admin-repo-url" @update:model-value="store.edit(kind, { url: $event })" />
          </template>
        </PgField>
        <RepositoryAccount v-if="address" :saved="saved" :draft="draft" :disabled="busy" :error="problemText('account')" @change="store.edit(kind, { account: $event })" />
      </div>

      <template v-if="address">
        <PgField v-if="draft.fileHosts.length" :label="inForm('hosts')" :hint="inForm('hostsHint')" :error="problemText('file_hosts')" group class="repo__hosts">
          <ul class="repo__hostlist">
            <li v-for="host in draft.fileHosts" :key="host">
              <span class="repo__host">{{ host }}</span>
              <PgIconButton :size="28" :icon-size="14" :label="inForm('removeHost', { host })" :disabled="busy" @click="forbid(host)"><Close /></PgIconButton>
            </li>
          </ul>
        </PgField>

        <button type="button" class="cfg-fold" :aria-expanded="moreShown" :aria-controls="moreShown ? moreId : undefined" data-testid="ws-admin-repo-more" @click="moreOpen = !moreShown">
          <component :is="moreShown ? IconChevronDown : IconChevronRight" class="cfg-row__chevron" />
          <span class="cfg-fold__name">{{ inForm("more") }}</span>
          <span class="cfg-fold__note">{{ inForm(kind === "go" ? "moreNoteGo" : "moreNote") }}</span>
        </button>
        <div v-if="moreShown" :id="moreId" class="cfg-grid repo__more-fields">
          <div class="repo__check">
            <el-checkbox :model-value="draft.allowPrivate" :disabled="busy" data-testid="ws-admin-repo-private" @update:model-value="store.edit(kind, { allowPrivate: !!$event })">{{ inForm("private") }}</el-checkbox>
            <span class="repo__check-hint">{{ inForm("privateHint") }}</span>
          </div>
          <PgField v-if="kind === 'go'" :label="inForm('sumdb')" :hint="inForm('sumdbHint')" :error="problemText('sumdb')">
            <template #default="{ id, describedby, invalid }">
              <el-input :id="id" :model-value="draft.sumdb" class="is-code" :class="{ 'is-invalid': invalid }" :aria-describedby="describedby" :aria-invalid="invalid || undefined" :placeholder="SUMDB_EXAMPLE" :disabled="busy" spellcheck="false" autocapitalize="off" autocomplete="off" data-testid="ws-admin-repo-sumdb" @update:model-value="store.edit(kind, { sumdb: $event })" />
            </template>
          </PgField>
        </div>
      </template>

      <div v-if="lastProblem" class="repo__last">
        <span class="repo__note">{{ lastProblem.text }}</span>
        <PgButton v-for="host in lastProblem.hosts" :key="host" size="sm" class="repo__allow" :disabled="busy" @click="allow(host)">{{ say("allow", { host }) }}</PgButton>
      </div>
      <p v-if="refusal" class="repo__refusal" role="alert">{{ say("refused", { name, reason: refusal }) }}</p>
      <div v-if="saved.url && address" class="repo__foot">
        <PgButton variant="text" danger size="sm" :disabled="busy" data-testid="ws-admin-repo-clear" @click="clear">{{ inForm("clear") }}</PgButton>
      </div>
    </div>
  </li>
</template>

<style scoped>
.repo {
  border-bottom: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.repo:last-child {
  border-bottom: 0;
}

/* 62: name and address (opening the form), the state, the button; under them
   what the state means, and what may be allowed, also while it is closed. */
.repo__row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 250px 92px;
  grid-template-areas: "open state act" "more more ." "allow allow allow";
  align-items: center;
  column-gap: 12px;
  min-height: 51px;
}

.repo__row.has-allow {
  grid-template-areas: "open state act" "more allow allow";
}

/* 52 with the line under it; the last one has none. */
.repo:last-child .repo__row {
  min-height: 52px;
}

/* The name and the address open the form; the row reads as a row of a table. */
.repo__open {
  grid-area: open;
  display: flex;
  align-items: center;
  align-self: stretch;
  gap: 12px;
  min-width: 0;
  min-height: 51px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: start;
  cursor: pointer;
}

.repo__open:hover .repo__address {
  color: var(--el-text-color-primary);
  text-decoration: underline;
  text-decoration-color: var(--el-border-color-darker);
  text-underline-offset: 3px;
}

.repo__name {
  flex: 0 0 96px;
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-weight: 500;
}

.repo__chevron {
  flex: none;
  color: var(--el-text-color-secondary);
}

.repo__where {
  flex: 1 1 0;
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.repo__address {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-regular);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-note);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.repo__address.is-empty {
  color: var(--el-text-color-secondary);
  font-family: inherit;
  font-size: inherit;
}

/* In the internal network, an account, a checksum database: seen whole. */
.repo__tag {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 0 6px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-tag);
  background: var(--el-bg-color);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  white-space: nowrap;
}

.repo__tag-mark {
  width: 11px;
  height: 11px;
  color: var(--el-text-color-secondary);
}

@media (forced-colors: active) {
  .repo__dot {
    forced-color-adjust: none;
  }
}

.repo__state {
  grid-area: state;
  display: flex;
  align-items: center;
  min-width: 0;
  padding: 8px 0;
}

.repo__status {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  min-width: 0;
  color: var(--el-text-color-secondary);
}

.repo__words {
  min-width: 0;
  overflow-wrap: anywhere;
}

.repo__dot {
  flex: none;
  width: 8px;
  height: 8px;
  margin-top: 6px;
  border-radius: 50%;
  background: var(--pg-control-edge);
}

.repo__status.is-ok {
  color: var(--pg-success-text);
}

.repo__status.is-ok .repo__dot {
  background: var(--el-color-success);
}

.repo__status.is-warn {
  color: var(--pg-warning-text);
}

.repo__status.is-warn .repo__dot {
  background: var(--el-color-warning);
}

.repo__status.is-bad {
  color: var(--pg-danger-text);
}

.repo__status.is-bad .repo__dot {
  background: var(--el-color-danger);
}

.repo__act {
  grid-area: act;
  display: flex;
  justify-content: flex-end;
}

.repo__act-short {
  display: none;
}

/* Under the address: from where the address begins, as far as the state goes. */
.repo__more {
  grid-area: more;
  min-width: 0;
  margin: -8px 0 12px;
  padding-left: 108px;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
  user-select: text;
}

.repo__allows {
  grid-area: allow;
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 6px;
  min-width: 0;
  margin: -6px 0 12px;
}

/* A host may be long: it wraps rather than being cut. */
.repo__allow {
  max-width: 100%;
  height: auto;
  min-height: 1.75rem;
  text-align: start;
  white-space: normal;
  overflow-wrap: anywhere;
}

.cfg-fold__name {
  flex: none;
}

.cfg-fold__note {
  white-space: normal;
}

/* The form under an open row. */
.repo__form {
  display: flex;
  flex-direction: column;
  margin-bottom: 12px;
  padding: 16px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-extra-light);
}

.repo__note {
  min-width: 0;
  margin: 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
  user-select: text;
}

.repo__hosts {
  margin-top: 16px;
}

.repo__hostlist {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.repo__hostlist li {
  display: flex;
  align-items: center;
  min-width: 0;
  padding-left: 8px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
}

.repo__host {
  min-width: 0;
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  overflow-wrap: anywhere;
}

.repo__more-fields {
  margin-top: 8px;
}

.repo__check {
  display: flex;
  flex-direction: column;
}

.repo__check :deep(.el-checkbox) {
  height: 22px;
}

.repo__check-hint {
  padding-left: 24px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

/* What a build did not get last: a line set into the form (62). */
.repo__last {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 12px;
  margin-top: 16px;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.repo__refusal {
  margin: 12px 0 0;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.repo__foot {
  display: flex;
  margin-top: 12px;
}

/* The words of these languages are longer; the columns stay columns. */
.repo__name:not(:lang(zh)) {
  flex-basis: 128px;
}

.repo__more:not(:lang(zh)) {
  padding-left: 140px;
}

.repo__row:not(:lang(zh), :lang(ja), :lang(ko)) {
  grid-template-columns: minmax(0, 1fr) 250px 112px;
}

/* 62 at phone width: the name, the address and the state on three lines, the
   button beside them, 36 high; its words shortened ("Test"), its name not. */
@media (max-width: 720px) {
  .repo__row,
  .repo__row.has-allow,
  .repo__row:not(:lang(zh), :lang(ja), :lang(ko)) {
    grid-template-columns: minmax(0, 1fr) auto;
    grid-template-areas: "open act" "state act" "more more" "allow allow";
    row-gap: 2px;
    padding: 10px 0;
  }

  .repo__open {
    flex-direction: column;
    align-items: stretch;
    gap: 2px;
    min-height: 0;
  }

  .repo__row .repo__name {
    flex: none;
  }

  .repo__address {
    flex: 0 1 auto;
  }

  .repo__state {
    padding: 0;
  }

  .repo__act {
    align-self: center;
  }

  .repo__act :deep(.pg-btn) {
    height: 36px;
    padding: 0 14px;
  }

  .repo__act-long {
    display: none;
  }

  .repo__act-short {
    display: inline;
  }

  .repo__more,
  .repo__more:not(:lang(zh)) {
    margin: 4px 0 0;
    padding-left: 0;
  }

  .repo__allows {
    justify-content: flex-start;
    margin: 6px 0 0;
  }
}
</style>
