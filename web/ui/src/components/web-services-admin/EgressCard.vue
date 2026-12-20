<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import { webEgressApi, type EgressAdminService } from "@/api/webEgress";
import { PgButton } from "@/components/base";
import { Warning } from "@/components/icons/lineIcons";
import EgressDialog from "@/components/web-services/EgressDialog.vue";
import EgressLog from "@/components/web-services/EgressLog.vue";
import { hostPortsOf, reachOf, serviceUp, type EgressTarget } from "@/components/web-services/egress";
import AdminCard from "./AdminCard.vue";
import EgressSwitchDialog from "./EgressSwitchDialog.vue";
import { serviceReason } from "./adminProblem";
import type { EgressAdminStore } from "./useEgressAdmin";

/**
 * Web services reaching outside, for the administrator (docs/design/web-services-egress.md §4, §5): whether this
 * platform can, the main switch, which is off until it is turned on, the services that wait for an approval and
 * those that have one. Each is decided in the dialog of its own page; its log opens under its row.
 */
const props = defineProps<{ store: EgressAdminStore }>();
const { t } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.reach.${key}`, params);
const counted = (key: string, n: number) => t(`webServiceSettings.reach.${key}`, { n }, n);
const { state, problem, loading, load, switching, switchProblem, outcome, restartedBySwitch } = props.store;
const uid = useId();

/** It cannot be done here: no egress gateway, or a runner from before. */
const setupNeeded = computed(() => !!state.value && (state.value.gateway === "unconfigured" || (!state.value.available && state.value.gateway !== "down")));
const down = computed(() => state.value?.gateway === "down");
/** Where whoever installed Pogo looks when the gateway to the outside does not run (managed-web/compose.egress.yml). */
const LOGS = "docker logs --tail 100 pogo-web-egress";

interface Row { service: EgressAdminService; waiting: number; unreadable: number; hostPorts: number[]; parts: { text: string; tone: "" | "warn" | "bad" }[] }
/**
 * A row says what the service may reach as approved, and the ports of this machine (one with those alone says only
 * them), then what waits, what cannot be read, and whether a restart is due; under them, what the ports open.
 */
const rows = computed<Row[]>(() => (state.value?.services ?? []).map((service) => {
  const reach = reachOf(service.approved, true), hostPorts = hostPortsOf(service.approved, true);
  const waiting = service.pending.filter((text) => !service.unreadable.includes(text)).length, unreadable = service.unreadable.length;
  return {
    service, waiting, unreadable, hostPorts,
    parts: [
      ...(reach.key === "hostOnly" ? [] : [{ text: t(`webServiceSettings.reach.status.${reach.key}`, { n: reach.n }, reach.n), tone: "" as const }]),
      ...(hostPorts.length ? [{ text: t("webServiceSettings.reach.hostPorts", { n: hostPorts.length, ports: hostPorts.join(t("webServicePanel.listSeparator")) }, hostPorts.length), tone: "warn" as const }] : []),
      ...(waiting ? [{ text: counted("waiting", waiting), tone: "warn" as const }] : []),
      ...(unreadable ? [{ text: counted("unreadable", unreadable), tone: "bad" as const }] : []),
      ...(service.restart_required ? [{ text: say("restartNeeded"), tone: "warn" as const }] : []),
    ],
  };
}));
/** Those with something to decide come first; a service is in one group only. */
const groups = computed(() => {
  const pending = rows.value.filter((row) => row.waiting > 0 || (!row.service.approved && row.unreadable > 0));
  const approved = rows.value.filter((row) => !pending.includes(row) && !!row.service.approved);
  return [
    { id: "pending", title: say("pending"), rows: pending },
    { id: "approved", title: say("approved"), rows: approved },
  ].filter((group) => group.rows.length);
});

// ── the main switch ─────────────────────────────────────────────────────────
/** Which way it is asked to go, while that is being confirmed. */
const asking = ref<boolean | null>(null);
function ask(on: boolean) { if (!switching.value) asking.value = on; }
async function confirm() {
  const on = asking.value;
  asking.value = null;
  if (on !== null) await props.store.setEnabled(on);
}
const left = computed(() => (outcome.value?.failed ?? []).map((row) => ({ id: row.service_id, name: row.name, account: row.account ?? "", reason: serviceReason(row) })));

// ── one service ─────────────────────────────────────────────────────────────
const editing = ref<EgressTarget | null>(null);
function handle(service: EgressAdminService) {
  editing.value = { service_id: service.service_id, name: service.name, running: serviceUp(service.state), requested: service.requested, unreadable: service.unreadable, approved: service.approved };
}
const logs = ref<Record<string, boolean>>({});
const toggleLog = (id: string) => { logs.value = { ...logs.value, [id]: !logs.value[id] }; };
const readLog = (id: string) => (signal: AbortSignal) => webEgressApi.serviceLog(id, signal);
</script>

<template>
  <AdminCard :title="say('title')" :hint="say('hint')" data-testid="ws-admin-reach">
    <div class="reach">
      <p v-if="!state && !problem" class="reach__line" role="status">{{ t("common.loading") }}</p>
      <div v-else-if="!state" class="reach__failed">
        <span class="reach__bad" role="alert">{{ say("failed", { reason: problem?.message ?? "" }) }}</span>
        <PgButton size="sm" :loading="loading" @click="load">{{ t("common.retry") }}</PgButton>
      </div>
      <p v-else-if="setupNeeded" class="reach__line" data-testid="ws-admin-reach-unconfigured">{{ say("unconfigured") }}</p>
      <template v-else>
        <div v-if="down" class="reach__warn" data-testid="ws-admin-reach-down">
          <Warning class="reach__mark" />
          <div class="reach__warn-words">
            <p>{{ say("down") }}</p>
            <p class="reach__logs">{{ say("logs") }}<code>{{ LOGS }}</code></p>
          </div>
        </div>
        <div class="reach__switch">
          <label class="reach__switch-name" :for="`${uid}-switch`">{{ say("switch") }}</label>
          <el-switch :id="`${uid}-switch`" :model-value="state.enabled" :loading="switching" :disabled="switching" :aria-describedby="`${uid}-switch-note`" data-testid="ws-admin-reach-switch" @update:model-value="ask(!!$event)" />
        </div>
        <p :id="`${uid}-switch-note`" class="reach__note">{{ say(state.enabled ? "on" : "off") }}</p>
        <!-- Always in the tree, so that what a turn of the switch came to is spoken. -->
        <div class="reach__outcome" role="status" data-testid="ws-admin-reach-outcome">
          <template v-if="outcome">
            <p class="reach__line">{{ say(outcome.enabled ? "turnedOn" : "turnedOff") }}<template v-if="outcome.restarted">{{ t("webServiceSettings.save.between") }}{{ counted("restarted", outcome.restarted) }}</template><template v-if="left.length">{{ t("webServiceSettings.save.between") }}<span class="reach__bad">{{ counted("left", left.length) }}</span></template></p>
            <ul v-if="left.length" class="reach__left" :aria-label="say('leftList')">
              <li v-for="row in left" :key="row.id"><Warning class="reach__left-mark" /><span class="reach__who">{{ row.name }}</span><span v-if="row.account" class="reach__account">{{ row.account }}</span><span class="reach__why">{{ row.reason }}</span></li>
            </ul>
          </template>
        </div>
        <p v-if="switchProblem" class="reach__line reach__bad" role="alert">{{ say("switchFailed", { reason: switchProblem.message }) }}</p>

        <p v-if="!rows.length" class="reach__line reach__none" data-testid="ws-admin-reach-none">{{ say("none") }}</p>
        <section v-for="group in groups" :key="group.id" class="reach__group" :aria-labelledby="`${uid}-${group.id}`" :data-testid="`ws-admin-reach-${group.id}`">
          <h4 :id="`${uid}-${group.id}`" class="reach__group-title">{{ group.title }}<span class="reach__count">{{ group.rows.length }}</span></h4>
          <ul class="reach__rows">
            <li v-for="row in group.rows" :key="row.service.service_id" class="reach__item" data-testid="ws-admin-reach-row" :data-service="row.service.service_id">
              <div class="reach__row">
                <div class="reach__words">
                  <p class="reach__title"><span class="reach__name">{{ row.service.name }}</span><template v-if="row.service.account">{{ " · " }}<span class="reach__account">{{ row.service.account }}</span></template></p>
                  <p class="reach__about"><template v-for="(part, index) in row.parts" :key="index">{{ index ? " · " : "" }}<span :class="part.tone ? `is-${part.tone}` : undefined">{{ part.text }}</span></template></p>
                  <p v-if="row.hostPorts.length" class="reach__host" data-testid="ws-admin-reach-host"><Warning class="reach__host-mark" /><span>{{ say("hostPortsNote") }}</span></p>
                </div>
                <div class="reach__actions">
                  <PgButton size="sm" :aria-label="say('handleNamed', { name: row.service.name })" data-testid="ws-admin-reach-handle" @click="handle(row.service)">{{ say("handle") }}</PgButton>
                  <PgButton size="sm" variant="text" :aria-expanded="!!logs[row.service.service_id]" :aria-controls="logs[row.service.service_id] ? `${uid}-log-${row.service.service_id}` : undefined" :aria-label="say('logNamed', { name: row.service.name })" data-testid="ws-admin-reach-log" @click="toggleLog(row.service.service_id)">{{ say("log") }}</PgButton>
                </div>
              </div>
              <div v-if="logs[row.service.service_id]" :id="`${uid}-log-${row.service.service_id}`" class="reach__log">
                <EgressLog :read="readLog(row.service.service_id)" />
              </div>
            </li>
          </ul>
        </section>
      </template>
    </div>
    <EgressSwitchDialog :open="asking !== null" :on="!!asking" :services="restartedBySwitch" @close="asking = null" @confirm="confirm" />
    <EgressDialog :target="editing" @close="editing = null" @saved="store.saved($event)" />
  </AdminCard>
</template>

<style scoped>
.reach {
  padding: 0 16px 14px;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.reach__line,
.reach__note {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.reach__failed {
  display: flex;
  align-items: center;
  gap: 12px;
}

.reach__bad {
  color: var(--pg-danger-text);
  overflow-wrap: anywhere;
}

.reach__warn {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin: 0 0 8px;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.reach__mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 2px;
}

.reach__warn-words {
  flex: 1 1 auto;
  min-width: 0;
}

.reach__warn-words p {
  margin: 0;
  overflow-wrap: anywhere;
}

.reach__logs {
  color: var(--el-text-color-regular);
}

.reach__logs code {
  font-family: var(--pg-mono);
  user-select: all;
}

.reach__switch {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 44px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}

.reach__switch-name {
  flex: 1 1 auto;
  min-width: 0;
}

.reach__note {
  margin-top: 8px;
}

.reach__outcome:not(:empty) {
  margin-top: 8px;
}

.reach__left {
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
}

.reach__left li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 2px 8px;
  padding: 4px 0;
}

.reach__left-mark {
  flex: none;
  align-self: center;
  width: 14px;
  height: 14px;
  color: var(--pg-danger-text);
}

.reach__who {
  font-weight: 500;
  overflow-wrap: anywhere;
}

.reach__why {
  flex: 1 1 240px;
  min-width: 0;
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}

.reach__none {
  margin-top: 12px;
}

.reach__group {
  margin-top: 16px;
}

.reach__group-title {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 24px;
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

.reach__count {
  padding: 0 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-weight: 500;
  font-variant-numeric: tabular-nums;
}

.reach__rows {
  margin: 0;
  padding: 0;
  list-style: none;
}

.reach__item {
  border-bottom: 1px solid var(--el-border-color-extra-light);
}

.reach__item:last-child {
  border-bottom: 0;
}

.reach__row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 56px;
  padding: 6px 0;
}

.reach__words {
  flex: 1 1 auto;
  min-width: 0;
}

.reach__title,
.reach__about {
  margin: 0;
  overflow-wrap: anywhere;
}

.reach__name {
  font-weight: 500;
}

.reach__account {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.reach__about {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.reach__about .is-warn {
  color: var(--pg-warning-text);
}

.reach__about .is-bad {
  color: var(--pg-danger-text);
}

.reach__host {
  display: flex;
  align-items: flex-start;
  gap: 4px;
  margin: 2px 0 0;
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.reach__host-mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 2px;
}

.reach__actions {
  flex: none;
  display: flex;
  gap: 4px;
}

.reach__log {
  padding: 0 0 10px 16px;
}

@media (max-width: 720px) {
  .reach__row {
    flex-direction: column;
    align-items: stretch;
    gap: 6px;
    padding: 10px 0;
  }

  .reach__actions > :deep(*) {
    flex: 1 1 0;
    min-width: 0;
  }

  .reach__log {
    padding-left: 0;
  }
}

@media (max-width: 599px) {
  .reach__actions > :deep(*) {
    min-height: 44px;
  }
}
</style>
