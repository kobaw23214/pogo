<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import type { DependencyFill, FillFailure } from "@/api/webDependencies";
import { vTip } from "@/components/base";
import { Archive, Check, Clock, Refresh, Warning } from "@/components/icons/lineIcons";
import { IconChevronDown, IconChevronRight } from "../settings/icons";
import { sayBytes, sayNames } from "./amounts";
import { sayMachine } from "./fillMachine";
import { failureThing } from "./fillWords";

/**
 * What a fill came to (ui-details 64 ④): first whether it is done, stopped, or
 * got nothing; what was got, what was there, and what was not got by reasons
 * in one sentence, which opens onto each reason with what to do about it and
 * what it was about; then the file to take back, and where it goes.
 */
const props = defineProps<{ fill: DependencyFill }>();
const { t, te, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.fill.dialog.${key}`, params, n);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const count = (n: number) => new Intl.NumberFormat(String(locale.value)).format(n);
const kindName = (kind: string) => t(`webServiceSettings.repos.name.${kind}`);
const uid = useId();
const open = ref(false);

const got = computed(() => props.fill.fetched + props.fill.present);
const state = computed(() => (props.fill.state === "stopped" ? "stopped" : !got.value && props.fill.failed ? "nothing" : "done"));
const failures = computed(() => props.fill.failures ?? []);
/** The reasons, the most common first, with what each was about. */
const groups = computed(() => {
  const by = new Map<string, FillFailure[]>();
  for (const failure of failures.value) by.set(failure.code, [...(by.get(failure.code) ?? []), failure]);
  return [...by.entries()].sort((a, b) => b[1].length - a[1].length).map(([code, list]) => ({ code, list }));
});
const reasonOf = (code: string) => t(`webServiceSettings.fill.why.${te(`webServiceSettings.fill.why.${code}`) ? code : "error"}`);
/** What to do about a reason, where there is something. */
const doOf = (code: string) => (te(`webServiceSettings.fill.do.${code}`) ? t(`webServiceSettings.fill.do.${code}`) : "");
const failedLine = computed(() => {
  const each = groups.value.map((group) => say("reasonCount", { why: reasonOf(group.code), n: count(group.list.length) }, group.list.length));
  return say("failedBy", { n: count(props.fill.failed), list: sayNames(each, String(locale.value), 3) }, props.fill.failed);
});
/** The kinds that this machine has no repository of, which were not got for that reason. */
const unconfigured = computed(() => sayNames([...new Set(failures.value.filter((failure) => failure.code === "not-configured").map((failure) => kindName(failure.kind)))], String(locale.value), 4));
const packageAbout = computed(() => {
  const parts = [say("packageWord"), size(props.fill.bytes)];
  const machine = sayMachine(t, String(locale.value), props.fill.target);
  if (machine) parts.push(say("packageFor", { machine }));
  const kinds = (props.fill.kinds ?? []).map((row) => `${kindName(row.kind)} ${count(row.count)}`);
  if (kinds.length) parts.push(sayNames(kinds, String(locale.value), 4));
  return parts.join(" · ");
});
</script>

<template>
  <div class="outcome" data-testid="ws-admin-fill-result">
    <p class="outcome__head" role="status" :class="`is-${state}`">
      <component :is="state === 'stopped' ? Clock : state === 'nothing' ? Warning : Check" class="outcome__mark" aria-hidden="true" />{{ say(`${state}Title`) }}
    </p>
    <ul class="lines">
      <li v-if="got || state !== 'nothing'"><Check class="mark" aria-hidden="true" /><span>{{ say("fetched", { n: count(fill.fetched), size: size(fill.bytes) }, fill.fetched) }}</span></li>
      <li v-if="fill.present"><Check class="mark" aria-hidden="true" /><span>{{ say("present", { n: count(fill.present) }, fill.present) }}</span></li>
      <!-- Asked for once more: what then came is among what was got, the rest among what was not. -->
      <li v-if="fill.retried" class="is-again" data-testid="ws-admin-fill-retried"><Refresh class="mark" aria-hidden="true" /><span>{{ say("retried", { n: count(fill.retried) }, fill.retried) }}</span></li>
      <li v-if="fill.failed" class="is-warn"><Warning class="mark" aria-hidden="true" /><span>{{ failedLine }}</span></li>
    </ul>
    <template v-if="failures.length">
      <button type="button" class="fold" :aria-expanded="open" :aria-controls="`${uid}-failures`" data-testid="ws-admin-fill-failures-show" @click="open = !open">
        <component :is="open ? IconChevronDown : IconChevronRight" class="fold__chevron" />{{ say("showFailures") }}
      </button>
      <div v-if="open" :id="`${uid}-failures`" class="groups" data-testid="ws-admin-fill-failures">
        <section v-for="group in groups" :key="group.code" class="group" :data-code="group.code">
          <h6 class="group__title">{{ say("reasonTitle", { why: reasonOf(group.code), n: count(group.list.length) }, group.list.length) }}</h6>
          <p v-if="doOf(group.code)" class="group__do">{{ doOf(group.code) }}</p>
          <ul class="group__list">
            <li v-for="(failure, i) in group.list" :key="i"><span class="group__kind">{{ kindName(failure.kind) }}</span><span v-tip="failureThing(failure)" class="group__thing">{{ failureThing(failure) }}</span></li>
          </ul>
        </section>
        <p v-if="fill.failed > failures.length" class="more">{{ say("failuresMore", { n: count(fill.failed - failures.length) }) }}</p>
      </div>
    </template>

    <div v-if="fill.entries" class="package" data-testid="ws-admin-fill-package-block">
      <Archive class="package__mark" aria-hidden="true" />
      <div class="package__words">
        <span class="package__name">{{ fill.export_name || say("packageWord") }}</span>
        <span class="package__about">{{ packageAbout }}</span>
      </div>
    </div>
    <p v-if="state === 'stopped'" class="note">{{ say("stoppedNote") }}</p>
    <p v-if="fill.entries && state !== 'stopped'" class="next">{{ say("next") }}</p>
    <p v-if="!fill.entries" class="note">{{ unconfigured ? say("emptyFill", { kinds: unconfigured }) : say("empty") }}</p>
  </div>
</template>

<style scoped>
.outcome {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.outcome__head {
  display: flex;
  align-items: center;
  gap: 10px;
  margin: 0 0 10px;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}

.outcome__mark {
  flex: none;
  width: 16px;
  height: 16px;
  color: var(--pg-success-text);
}

.outcome__head.is-stopped .outcome__mark {
  color: var(--el-text-color-secondary);
}

.outcome__head.is-nothing .outcome__mark {
  color: var(--pg-warning-text);
}

.lines {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.lines li {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.lines li.is-warn {
  color: var(--pg-warning-text);
}

.mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 3px;
  color: var(--pg-success-text);
}

.is-warn .mark {
  color: var(--pg-warning-text);
}

.lines li.is-again {
  color: var(--el-text-color-regular);
}

.is-again .mark {
  color: var(--el-text-color-secondary);
}

.fold {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin: 8px 0 0 22px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: var(--pg-font-note);
  cursor: pointer;
}

.fold__chevron {
  width: 12px;
  height: 12px;
}

.groups {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin: 6px 0 0 22px;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.group__title {
  margin: 0;
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

.group__do {
  margin: 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.group__list {
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.group__list li {
  display: flex;
  gap: 10px;
  min-width: 0;
}

.group__kind {
  flex: none;
  min-width: 48px;
  color: var(--el-text-color-secondary);
}

.group__thing {
  min-width: 0;
  overflow: hidden;
  font-family: var(--pg-mono);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.more,
.note {
  margin: 8px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.package {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-top: 14px;
  padding: 10px 14px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
}

.package__mark {
  flex: none;
  width: 16px;
  height: 16px;
  color: var(--el-text-color-secondary);
}

.package__words {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.package__name {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  overflow-wrap: anywhere;
}

.package__about {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.next {
  margin: 10px 0 0;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
</style>
