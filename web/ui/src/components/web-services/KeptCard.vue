<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { askAnswers, askCreate, askFacts, askRisky, askSettingRows, askTitle, staleReason } from "@/agent/webServiceAsks";
import { swapFacts, swapTitle } from "@/agent/webServiceSteps";
import type { KeptVersion } from "@/agent/keptAsks";
import { formatDuration, formatSentTime } from "@/agent/timeText";
import { failureCode, failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type KeptAsk } from "@/api/webUnits";
import { PgButton, toast } from "@/components/base";
import { vTip } from "@/components/base/tip";
import { usePhoneLayout } from "@/agent/phoneLayout";
import { versionName } from "./versionLabel";

/**
 * A request an Agent made while nobody could be asked (board 60（二）H, 54):
 * one of what it asked for (`ask`) or a version it proposed (`version`). It is
 * asked in the words of its card in the conversation, with where it came from
 * and "那时你不在", and without a countdown; either answer decides it here, as
 * in the service's panel. One that is of no use any more says why, and only
 * "知道了" is left. `place` is where it is shown: the service's panel (a
 * smaller card, with "在对话里看") or above the composer of the conversation
 * it was asked in.
 */
const props = defineProps<{ ask?: KeptAsk; version?: KeptVersion; agentName: string; place: "panel" | "composer"; look?: () => void }>();
/** In the panel on a phone the buttons share a row, 44 high, and the way to the conversation is the line under them (66). */
const phoneWide = usePhoneLayout();
const phone = computed(() => phoneWide.value && props.place === "panel");
const emit = defineEmits<{ decided: [] }>();
const { t } = useI18n();

const card = computed(() => props.ask ? { ...props.ask.card, kind: props.ask.kind } : {});
const stale = computed(() => props.ask?.state === "stale");
const title = computed(() => props.ask ? askTitle(card.value) : props.version ? swapTitle({ ...props.version, name: props.version.name }) : "");
const message = computed(() => props.ask ? String(props.ask.card.message ?? "") : props.version?.message ?? "");
const at = computed(() => props.ask?.created_at ?? props.version?.created_at ?? "");
/** "代码讲解 · 03:20 在“扩线原料 · 停了，没有再拉起”里提出，那时你不在". */
const from = computed(() => {
  const place = props.ask?.place ?? props.version?.place ?? "";
  const time = formatSentTime(Date.parse(at.value));
  const key = props.version ? place ? "fromVersionPlace" : "fromVersion" : place ? "fromPlace" : "from";
  return t(`webServiceAsk.request.${key}`, { agent: props.agentName || t("webServiceAsk.fact.onThisAgent"), time, place });
});
const waited = computed(() => {
  const long = formatDuration(Date.now() - Date.parse(at.value));
  return long ? t("webServiceAsk.request.waited", { time: long }) : "";
});
const facts = computed<{ text: string; tone?: string }[]>(() => {
  if (stale.value && props.ask) {
    const when = props.ask.decided_at ? formatSentTime(Date.parse(props.ask.decided_at)) : "";
    return [{ text: [when, staleReason(props.ask.reason ?? "")].filter(Boolean).join(" ") }];
  }
  // A new service: what it is made of, and whose it is ("Java 17 · 从骨架新建", "挂在代码讲解上").
  const made = props.ask ? askCreate(card.value) : undefined;
  if (made) return [made.language, props.agentName ? t("webServiceAsk.fact.onAgent", { agent: props.agentName }) : t("webServiceAsk.fact.onThisAgent")].filter(Boolean).map(text => ({ text }));
  if (props.ask) return askFacts(card.value).map(fact => ({ text: fact.text, tone: fact.tone }));
  if (props.version) return swapFacts({ ...props.version }, true).map(fact => ({ text: fact.text, tone: fact.tone }));
  return [];
});
const settings = computed(() => props.ask?.kind === "configure" ? askSettingRows(card.value) : []);
const secret = computed(() => props.ask?.kind === "secret" && !stale.value ? String(props.ask.card.secret ?? "") : "");
const risky = computed(() => props.ask ? askRisky(card.value) : facts.value.some(fact => fact.tone === "bad"));
const words = computed(() => {
  if (props.ask) return askAnswers(card.value);
  const n = versionName(props.version?.service_version_label, props.version?.service_version);
  return { allow: t("webServiceAsk.answer.forward", { n }), allowAnyway: t("webServiceAsk.answer.anyway"), reject: t("webServiceAsk.decline.activate") };
});

const value = ref(""), shown = ref(false), problem = ref(""), busy = ref<"" | "accept" | "decline" | "seen">("");
const secretBox = ref<HTMLInputElement | null>(null);

async function decide(how: "accept" | "decline" | "seen") {
  if (busy.value) return;
  problem.value = "";
  if (how === "accept" && secret.value && !value.value) {
    problem.value = t("webServiceAsk.secret.empty");
    secretBox.value?.focus();
    return;
  }
  busy.value = how;
  try {
    if (props.ask) await webUnitsApi.decideAsk(props.ask.id, how, how === "accept" && secret.value ? { value: value.value } : {});
    else if (props.version) await webUnitsApi.decide(props.version.service_id, props.version.id, how === "accept");
    value.value = "";
    if (how === "decline") toast(t("webServiceAsk.request.decided"));
  } catch (cause) {
    // Decided meanwhile, or of no use any more: the list says what it is now.
    if (failureCode(cause) !== "REQUEST_DECIDED") {
      problem.value = failureText(cause);
      busy.value = "";
      return;
    }
  }
  busy.value = "";
  emit("decided");
}
</script>

<template>
  <section class="kept" :class="[place, { stale }]" :aria-label="title" data-testid="web-service-kept" :data-kind="ask?.kind ?? 'activate'">
    <div class="top">
      <h4>{{ title }}</h4>
      <span v-if="place === 'panel'" class="tag" :class="{ quiet: stale }">{{ stale ? t("webServiceAsk.request.stale") : t("webServiceAsk.outcome.waiting") }}</span>
    </div>
    <p class="from">{{ from }}<template v-if="!stale && waited"> · {{ waited }}</template></p>
    <p v-if="message" class="what">{{ message }}</p>
    <p v-if="facts.length" class="facts"><span v-for="(fact, index) in facts" :key="index" class="fact" :class="fact.tone">{{ fact.text }}</span></p>
    <div v-if="settings.length" class="settings" role="table" :aria-label="t('webServiceAsk.table.label')">
      <div v-for="row in settings" :key="row.label" class="setting" role="row">
        <span role="cell" class="name">{{ row.label }}</span>
        <span role="cell" class="before">{{ row.before }}<template v-if="row.beforeDefault">{{ t("webServiceAsk.value.defaultMark") }}</template></span>
        <span aria-hidden="true" class="arrow">→</span>
        <span role="cell" class="after" :class="{ removed: row.removed }">{{ row.after }}</span>
      </div>
    </div>
    <div v-if="secret" class="secret">
      <label :for="`kept-${ask?.id}`" class="mono">{{ secret }}</label>
      <div class="box" :class="{ invalid: !!problem }">
        <input :id="`kept-${ask?.id}`" ref="secretBox" v-model="value" :type="shown ? 'text' : 'password'" autocomplete="new-password" spellcheck="false"
          :placeholder="t('webServiceAsk.secret.placeholder')" :aria-label="t('webServiceAsk.secret.label', { secret })" :aria-invalid="!!problem" data-testid="web-service-kept-secret"
          @input="problem = ''" @keydown.enter.prevent="decide('accept')" />
        <button type="button" class="show" :aria-pressed="shown" :aria-label="t('webServiceAsk.secret.show')" v-tip="t('webServiceAsk.secret.show')" @click="shown = !shown">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <template v-if="shown"><path d="M3 3l18 18" /><path d="M10.6 5.2A10.5 10.5 0 0 1 12 5c6.5 0 10 7 10 7a17 17 0 0 1-3.1 3.9" /><path d="M6.6 6.6C3.8 8.4 2 12 2 12s3.5 7 10 7a9.8 9.8 0 0 0 5.4-1.6" /><path d="M9.9 9.9a3 3 0 0 0 4.2 4.2" /></template>
            <template v-else><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z" /><circle cx="12" cy="12" r="3" /></template>
          </svg>
        </button>
      </div>
    </div>
    <p v-if="problem" class="problem" role="alert">{{ problem }}</p>
    <p v-else-if="ask?.failure && !stale" class="problem">{{ t("webServiceAsk.request.failed", { reason: ask.failure }) }}</p>
    <div class="acts" :class="{ phone }">
      <template v-if="!phone">
        <button v-if="look" type="button" class="link" data-testid="web-service-kept-look" @click="look">{{ place === "panel" ? t("webServiceAsk.request.look") : t("webServiceAsk.outcome.look") }}</button>
        <span class="gap" />
      </template>
      <PgButton v-if="stale" :size="place === 'panel' ? 'sm' : 'md'" :loading="busy === 'seen'" data-testid="web-service-kept-seen" @click="decide('seen')">{{ t("webServiceAsk.request.seen") }}</PgButton>
      <template v-else-if="risky">
        <PgButton :size="place === 'panel' ? 'sm' : 'md'" danger :disabled="!!busy" :loading="busy === 'accept'" data-testid="web-service-kept-accept" @click="decide('accept')">{{ words.allowAnyway }}</PgButton>
        <PgButton :size="place === 'panel' ? 'sm' : 'md'" variant="solid" :disabled="!!busy" :loading="busy === 'decline'" data-testid="web-service-kept-decline" @click="decide('decline')">{{ words.reject }}</PgButton>
      </template>
      <template v-else>
        <PgButton :size="place === 'panel' ? 'sm' : 'md'" :disabled="!!busy" :loading="busy === 'decline'" data-testid="web-service-kept-decline" @click="decide('decline')">{{ words.reject }}</PgButton>
        <PgButton :size="place === 'panel' ? 'sm' : 'md'" variant="solid" :disabled="!!busy" :loading="busy === 'accept'" data-testid="web-service-kept-accept" @click="decide('accept')">{{ words.allow }}</PgButton>
      </template>
      <button v-if="phone && look" type="button" class="link below" data-testid="web-service-kept-look" @click="look">{{ t("webServiceAsk.request.look") }}</button>
    </div>
  </section>
</template>

<style scoped>
/* The panel's (51): a light well with a chip; above the composer (54): the confirm card's look, without a countdown. */
.kept { display: flex; flex-direction: column; min-width: 0; padding: 12px 12px 12px 14px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-fill-color-lighter); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.kept.composer { padding: 16px; border-color: var(--el-border-color-light); border-radius: var(--pg-radius-bubble); background: var(--el-bg-color-overlay); box-shadow: var(--pg-shadow-float); font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); }
.kept.stale { background: var(--el-fill-color-light); }
.top { display: flex; align-items: flex-start; gap: 8px; min-width: 0; }
.top h4 { flex: 1 1 auto; min-width: 0; margin: 0; font-size: inherit; line-height: inherit; font-weight: 600; overflow-wrap: anywhere; }
.tag { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-color-primary-light-9); color: var(--pg-accent-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; white-space: nowrap; }
.tag.quiet { background: var(--el-fill-color); color: var(--el-text-color-secondary); }
.from { margin: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.what { margin: 4px 0 0; color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.facts { display: flex; flex-wrap: wrap; gap: 2px 12px; margin: 2px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.fact.bad { color: var(--pg-danger-text); }
.settings { display: flex; flex-direction: column; margin-top: 8px; border-radius: var(--pg-radius-card); background: var(--pg-float-well); }
.setting { display: grid; grid-template-columns: minmax(0, 9em) minmax(0, 1fr) 16px minmax(0, 1fr); gap: 0 8px; align-items: center; min-height: 32px; padding: 6px 12px; border-top: 1px solid var(--el-border-color-light); }
.setting:first-child { border-top: 0; }
.name { color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.before, .arrow { color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.after { font-weight: 600; overflow-wrap: anywhere; }
.after.removed { color: var(--pg-danger-text); }
.secret { display: flex; flex-direction: column; gap: 6px; margin-top: 8px; }
.secret label { font-weight: 500; }
.mono { font-family: var(--pg-mono); }
.box { display: flex; align-items: center; gap: 8px; height: 32px; padding: 0 4px 0 10px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); }
.box:focus-within { border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.box.invalid { border-color: var(--pg-danger-text); }
.box input { flex: 1 1 auto; min-width: 0; height: 100%; padding: 0; border: 0; outline: none; background: none; color: inherit; font: inherit; font-family: var(--pg-mono); }
.show { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 28px; height: 28px; padding: 0; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); cursor: pointer; }
.show:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.problem { margin: 6px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.acts { display: flex; align-items: center; gap: 8px; margin-top: 10px; }
.composer .acts { margin-top: 14px; }
.gap { flex: 1 1 auto; }
.link { flex: none; min-height: 24px; margin-left: -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.link:hover { background: var(--el-fill-color-light); }
.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
/* On a phone the two answers share the row, 44 high (board 60, 手机宽度). */
@media (max-width: 599px) {
  .acts { flex-wrap: wrap; }
  .acts .gap { display: none; }
  .acts :deep(.pg-btn) { flex: 1 1 0; min-height: 44px; justify-content: center; }
  /* In the panel, the way to the conversation is the line under the two (66). */
  .acts.phone { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px 8px; }
  .acts.phone > :deep(.pg-btn) { min-width: 0; }
  .stale .acts.phone > :deep(.pg-btn) { grid-column: 1 / -1; }
  .acts.phone > .below { grid-column: 1 / -1; justify-self: center; min-height: 32px; margin: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
  .setting { grid-template-columns: auto 16px minmax(0, 1fr); }
  .name { grid-column: 1 / -1; }
  .box { height: 44px; }
  .box input { font-size: 1rem; }
}
</style>
