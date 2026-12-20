<script setup lang="ts">
import { computed, nextTick, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import type { NetworkService } from "@/api/webServicesAdmin";
import { PgButton } from "@/components/base";
import { Warning } from "@/components/icons/lineIcons";
import { IconChevronDown, IconChevronRight } from "../settings/icons";
import StopNetworkDialog from "./StopNetworkDialog.vue";
import { serviceReason } from "./adminProblem";
import { sayNames } from "./amounts";
import type { NetworkServicesStore } from "./useNetworkServices";

/** What is seldom needed, closed until it is: stopping the services that a
 *  gateway or a runner from before Web services cannot manage. */
const props = defineProps<{ store: NetworkServicesStore }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.maintenance.${key}`, params);
const counted = (key: string, n: number) => t(`webServiceSettings.maintenance.${key}`, { n }, n);

const { services, problem, loading, load, stopping, stopProblem, outcome } = props.store;
const uid = useId();
const open = ref(false);
const asking = ref(false);
const rows = computed<NetworkService[]>(() => services.value ?? []);

/** It is the last thing on the page: what opens, or comes, is below the edge. */
const root = ref<HTMLElement | null>(null);
const reveal = () => nextTick(() => root.value?.scrollIntoView?.({ block: "nearest" }));

async function toggle() {
  open.value = !open.value;
  if (!open.value) return;
  void reveal();
  if (loading.value || stopping.value) return;
  await load();
  void reveal();
}
async function stop() {
  asking.value = false;
  await props.store.stop();
  // It may have taken a while; who went elsewhere meanwhile is left there.
  if (root.value?.contains?.(document.activeElement)) void reveal();
}

/** "报表 · 张三、工作台": the names, and whose they are where the server says so. */
const summary = computed(() => sayNames(rows.value.map((row) => (row.account ? `${row.name} · ${row.account}` : row.name)), String(locale.value), 4));
const left = computed(() => (outcome.value?.failed ?? []).map((row) => ({
  id: row.service_id, name: row.name, account: row.account ?? "", reason: serviceReason(row),
})));
</script>

<template>
  <section ref="root" class="care" :aria-labelledby="`${uid}-title`" data-testid="ws-admin-maintenance">
    <button type="button" class="care__head" :aria-expanded="open" :aria-controls="open ? `${uid}-body` : undefined" data-testid="ws-admin-maintenance-open" @click="toggle">
      <component :is="open ? IconChevronDown : IconChevronRight" class="care__chevron" />
      <span :id="`${uid}-title`" class="care__title">{{ say("title") }}</span>
      <span class="care__hint">{{ say("hint") }}</span>
    </button>
    <div v-if="open" :id="`${uid}-body`" class="care__body">
      <p v-if="!services && loading" class="care__line" role="status">{{ t("common.loading") }}</p>
      <div v-else-if="!services" class="care__row">
        <span class="care__bad" role="alert">{{ say("failed", { reason: problem?.message ?? "" }) }}</span>
        <PgButton size="sm" :loading="loading" @click="load">{{ t("common.retry") }}</PgButton>
      </div>
      <p v-else-if="!rows.length && !outcome" class="care__line" data-testid="ws-admin-network-none">{{ say("none") }}</p>
      <template v-else>
        <div class="care__row">
          <div class="care__text">
            <h4 class="care__name">{{ say("network") }}</h4>
            <p class="care__note">{{ say("networkHint") }}</p>
            <p v-if="rows.length" class="care__now">{{ counted("count", rows.length) }}{{ " " }}<span class="care__names">{{ summary }}</span></p>
          </div>
          <PgButton v-if="rows.length" size="sm" danger :loading="stopping" data-testid="ws-admin-network-stop" @click="asking = true">{{ stopping ? say("stopping") : counted("stop", rows.length) }}</PgButton>
        </div>
      </template>
      <!-- Always in the tree, so that what a stop came to is spoken. -->
      <div class="care__outcome" role="status" data-testid="ws-admin-network-outcome">
        <template v-if="outcome">
          <p class="care__line">{{ outcome.stopped ? counted("stopped", outcome.stopped) : left.length ? "" : say("none") }}<template v-if="outcome.stopped && left.length">{{ t("webServiceSettings.save.between") }}</template><span v-if="left.length" class="care__bad">{{ counted("left", left.length) }}</span></p>
          <ul v-if="left.length" class="care__left" :aria-label="say('leftList')">
            <li v-for="row in left" :key="row.id"><Warning class="care__mark" /><span class="care__who">{{ row.name }}</span><span v-if="row.account" class="care__account">{{ row.account }}</span><span class="care__why">{{ row.reason }}</span></li>
          </ul>
        </template>
      </div>
      <p v-if="stopProblem" class="care__line care__bad" role="alert">{{ say("stopFailed", { reason: serviceReason(stopProblem) }) }}</p>
    </div>
    <StopNetworkDialog :open="asking" :services="rows" @close="asking = false" @confirm="stop" />
  </section>
</template>

<style scoped>
.care {
  min-width: 0;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.care__head {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 48px;
  padding: 0 16px;
  border: 0;
  border-radius: var(--pg-radius-card);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: start;
  cursor: pointer;
}

.care__head:hover {
  background: var(--el-fill-color-extra-light);
}

.care__head:focus-visible {
  outline-offset: -2px;
}

.care__chevron {
  flex: none;
}

.care__title {
  flex: none;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}

.care__hint {
  min-width: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.care__body {
  padding: 2px 16px 14px 40px;
}

.care__row {
  display: flex;
  align-items: flex-start;
  gap: 16px;
}

.care__text {
  flex: 1 1 0;
  min-width: 0;
}

.care__name {
  margin: 0;
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.care__note,
.care__line {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.care__now {
  margin: 8px 0 0;
  overflow-wrap: anywhere;
}

.care__names {
  margin-inline-start: 8px;
  color: var(--el-text-color-secondary);
}

.care__bad {
  color: var(--pg-danger-text);
  overflow-wrap: anywhere;
}

.care__outcome:not(:empty) {
  margin-top: 8px;
}

.care__left {
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
}

.care__left li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 2px 8px;
  padding: 4px 0;
}

.care__mark {
  flex: none;
  align-self: center;
  width: 14px;
  height: 14px;
  color: var(--pg-danger-text);
}

.care__who {
  font-weight: 500;
  overflow-wrap: anywhere;
}

.care__account {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
}

.care__why {
  flex: 1 1 240px;
  min-width: 0;
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}

@media (max-width: 720px) {
  .care__head {
    flex-wrap: wrap;
    gap: 2px 8px;
    padding-block: 10px;
  }

  .care__hint {
    flex: 1 0 100%;
    padding-inline-start: 24px;
  }

  .care__body {
    padding-inline-start: 16px;
  }

  .care__row {
    flex-direction: column;
    gap: 10px;
  }
}
</style>
