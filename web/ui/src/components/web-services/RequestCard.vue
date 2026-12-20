<script setup lang="ts">
import { computed } from "vue";
import type { UnitRequest } from "@/api/webUnits";
import { swapFacts, swapTitle } from "@/agent/webServiceSteps";
import { Check, Document, Fail } from "@/components/icons/lineIcons";
import { PgButton } from "@/components/base";
import { gt } from "@/i18n";
import { formatDuration, formatSentTime } from "@/agent/timeText";
import type { ServiceItem } from "./model";
import { usePhoneLayout } from "@/agent/phoneLayout";
import { useServiceWords } from "./useServiceWords";
import type { UnitRequests } from "./useUnitRequests";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { versionName } from "./versionLabel";

/**
 * A version an Agent made, waiting for the owner (ui-details 51): on top of the
 * overview. It is asked in the words of its card in the conversation (board 54,
 * agent/webServiceSteps.ts), and either answers it. Tests that did not pass
 * turn it round: "先不换" is the one to press, and putting it into use takes
 * "仍然换上".
 */
const props = defineProps<{ item: ServiceItem; request: UnitRequest; requests: UnitRequests; variant?: "versions"; note?: string }>();
const panel = useWebServicesPanelState();
const { say } = useServiceWords();
/** On a phone the two buttons share a row, 44 high, and 查看改动 is the line under them (66). */
const phone = usePhoneLayout();
/** What the conversation's card is asked with: the request's own fields, under the service's name. */
const asked = computed(() => ({ ...props.request, name: props.item.name }));
// On the versions tab a version is named by what it is called (versionLabel.ts) and what it says of itself (board 52).
const label = computed(() => versionName(props.request.service_version_label, props.request.service_version));
const title = computed(() => props.variant === "versions" ? gt("webServiceAsk.request.versionTitle", { n: label.value, note: props.note || props.request.message }) : swapTitle(asked.value));
/** Where it came from, for one proposed while nobody could be asked: "代码讲解 · 03:12 在“…”里提交，那时你不在 · 等了 6 小时". */
const from = computed(() => {
  if (!props.request.away) return "";
  const time = formatSentTime(Date.parse(props.request.created_at)), place = props.request.place ?? "";
  const line = gt(`webServiceAsk.request.${place ? "fromVersionPlace" : "fromVersion"}`, { agent: panel.agentName.value || gt("webServiceAsk.fact.onThisAgent"), time, place });
  const long = formatDuration(Date.now() - Date.parse(props.request.created_at));
  return long ? `${line} · ${gt("webServiceAsk.request.waited", { time: long })}` : line;
});
// A test that passed ran on what was built, where the service builds.
const facts = computed(() => swapFacts(asked.value, !!props.item.unit?.builds));
const risky = computed(() => facts.value.some(fact => fact.tone === "bad"));
const deciding = computed(() => props.requests.deciding.value);
const free = computed(() => !deciding.value && !props.item.activation && props.item.state !== "deleting");
const look = () => panel.go({ kind: "unit", id: props.item.id, tab: "versions", version: props.request.service_version, ...(props.request.current_version ? { against: props.request.current_version } : {}) });
</script>

<template>
  <section class="request" data-testid="web-service-request" :aria-label="title">
    <div class="top"><h4>{{ title }}</h4><span class="tag">{{ say('state.confirm') }}</span></div>
    <p v-if="from" class="from">{{ from }}</p>
    <p v-if="request.message && variant !== 'versions'" class="what">{{ request.message }}</p>
    <p class="facts"><span v-for="(fact, index) in facts" :key="index" class="fact" :class="fact.tone"><Document v-if="fact.mark === 'files'" aria-hidden="true" /><Check v-else-if="fact.mark === 'pass'" aria-hidden="true" /><Fail v-else-if="fact.mark === 'fail'" />{{ fact.text }}</span></p>
    <div class="acts" :class="{ phone }">
      <template v-if="!phone">
        <button type="button" class="link" data-testid="web-service-request-changes" @click="look">{{ gt('webServiceSteps.card.seeChanges') }}</button>
        <span class="gap" />
      </template>
      <template v-if="risky">
        <PgButton size="sm" danger :disabled="!free" :loading="deciding === 'accept'" data-testid="web-service-request-accept" @click="requests.decide(request, true)">{{ gt('webServiceSteps.card.acceptAnyway') }}</PgButton>
        <PgButton size="sm" variant="solid" :disabled="!free" :loading="deciding === 'decline'" data-testid="web-service-request-decline" @click="requests.decide(request, false)">{{ gt('webServiceSteps.card.decline') }}</PgButton>
      </template>
      <template v-else>
        <PgButton size="sm" :disabled="!free" :loading="deciding === 'decline'" data-testid="web-service-request-decline" @click="requests.decide(request, false)">{{ gt('webServiceSteps.card.decline') }}</PgButton>
        <PgButton size="sm" variant="solid" :disabled="!free" :loading="deciding === 'accept'" data-testid="web-service-request-accept" @click="requests.decide(request, true)">{{ gt('webServiceSteps.card.accept', { n: label }) }}</PgButton>
      </template>
      <button v-if="phone" type="button" class="link below" data-testid="web-service-request-changes" @click="look">{{ gt('webServiceSteps.card.seeChanges') }}</button>
    </div>
  </section>
</template>

<style scoped>
.request { display: flex; flex-direction: column; padding: 12px 12px 12px 14px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-fill-color-lighter); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.top { display: flex; align-items: center; gap: 8px; min-width: 0; }
.top h4 { flex: 1 1 auto; min-width: 0; margin: 0; font-size: inherit; line-height: inherit; font-weight: 600; overflow-wrap: anywhere; }
.tag { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-color-primary-light-9); color: var(--pg-accent-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; white-space: nowrap; }
.what { margin: 2px 0 0; color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.from { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.facts { display: flex; flex-wrap: wrap; gap: 2px 12px; margin: 2px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.fact { display: inline-flex; align-items: center; gap: 4px; }
.fact svg { flex: none; width: 14px; height: 14px; }
.fact.good svg { color: var(--pg-success-text); }
.fact.bad { color: var(--pg-danger-text); }
.acts { display: flex; align-items: center; gap: 8px; margin-top: 10px; }
.gap { flex: 1 1 auto; }
.link { flex: none; min-height: 24px; margin-left: -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.link:hover { background: var(--el-fill-color-light); }
.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
/* A phone (66): the buttons share a row, 44 high; 查看改动 the line under them. */
.acts.phone { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px 8px; }
.acts.phone > :deep(.pg-btn) { min-width: 0; height: 44px; }
.acts.phone > .below { grid-column: 1 / -1; justify-self: center; min-height: 32px; margin: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
</style>
