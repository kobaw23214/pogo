<script setup lang="ts">
import { computed, inject, onMounted, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { useI18n } from "vue-i18n";
import { announce } from "@/agent/announcer";
import type { TimelineCall } from "@/agent/timeline";
import { proposalEnd } from "@/agent/webServiceSteps";
import { failureCode, failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitOutcome, type UnitRequest } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import { swapLine, type SwapLine } from "./swapLine";
import { versionOf } from "@/components/web-services/versionLabel";

/**
 * What came of a proposal to put a version of a Web service into use
 * (ui-details 54): one line of the conversation, whether the work is folded or
 * not. A version left waiting can be decided from the line — in the card's
 * stead, which has gone — and the line follows what became of it, whoever
 * decided and wherever.
 */
const props = defineProps<{ call: TimelineCall }>();
const { t } = useI18n();
const panel = inject(webServicesPanelKey, null);
// The panel's place for what this names (ui-details 54); none where the page has no panel.
const show = inject(webServicesPanelKey, null)?.reveal ?? null;

const reply = computed(() => (props.call.result?.details ?? {}) as Record<string, unknown>);
/** What the version is called (versionLabel.ts): what the reply says, a reply from before labels its number. */
const label = computed(() => versionOf(reply.value.service_version));
const unitId = computed(() => typeof reply.value.service_id === "string" ? reply.value.service_id : props.call.service?.id ?? "");
const requestId = computed(() => typeof reply.value.request_id === "string" ? reply.value.request_id : "");
const failing = computed(() => {
  const tests = reply.value.tests as { failed?: number; state?: string } | undefined;
  return !!tests && ((tests.failed ?? 0) > 0 || !!tests.state && tests.state !== "succeeded");
});
/** The service as the viewer's panel has it: theirs to decide on. */
const item = computed(() => panel?.itemOf(`unit:${unitId.value}`));

const request = shallowRef<UnitRequest>();
const outcome = shallowRef<UnitOutcome>();
/** What the version it went back to is called, where it did. */
const restored = ref("");
/** Its number, for the service's pages: a reply from before labels gives it, else its request. */
const version = computed(() => typeof reply.value.service_version === "number" ? reply.value.service_version : request.value?.service_version ?? 0);
const busy = ref<"accept" | "decline" | "">("");
const failure = ref("");
const line = computed<SwapLine | undefined>(() => swapLine({ reply: reply.value, request: request.value, outcome: outcome.value, restored: restored.value, mine: !!item.value }));

// Only a line that is still open, or whose version's end the call did not see through, asks.
const asks = computed(() => { const end = proposalEnd(reply.value); return end === "pending" || end === "swapping" || end === "rolledBack"; });
let ticket = 0, controller: AbortController | undefined, gone = false;
async function look() {
  const id = unitId.value, mine = ++ticket;
  controller?.abort();
  if (gone || !item.value || !asks.value || !id.startsWith("wu_")) return;
  const abort = new AbortController(); controller = abort;
  try {
    // A reply names the version by what it is called: its request has the number the service's pages go by.
    if (reply.value.state === "pending" || !version.value) {
      const { requests } = await webUnitsApi.requests(id, abort.signal);
      if (gone || mine !== ticket) return;
      request.value = (requests ?? []).find(one => one.id === requestId.value) ?? request.value;
      if (reply.value.state === "pending" && request.value?.state !== "accepted" || !version.value) return;
    }
    // How the version that was put into use went.
    const detail = await webUnitsApi.version(id, version.value, abort.signal);
    if (gone || mine !== ticket) return;
    outcome.value = detail.outcome ?? outcome.value;
    restored.value = detail.restored_label ?? restored.value;
  } catch { /* The line says what the call answered; that is all there is then. */ }
}
onMounted(() => void look());
// Decided elsewhere, or the version on its way: the service says so.
const waiting = computed(() => (item.value?.unit as { pending_requests?: number } | undefined)?.pending_requests ?? 0);
watch(() => [waiting.value, item.value?.version ?? 0, item.value?.activation?.state ?? ""].join("/"), () => void look());
onBeforeUnmount(() => { gone = true; controller?.abort(); });

async function decide(accept: boolean) {
  if (busy.value || !item.value) return;
  busy.value = accept ? "accept" : "decline"; failure.value = "";
  const id = unitId.value;
  try {
    const answer = await webUnitsApi.decide(id, requestId.value, accept);
    if (answer.request) request.value = answer.request;
    const unit = { ...answer };
    delete unit.request;
    panel?.adopt(unit);
  } catch (cause) {
    // Decided meanwhile: say what it is now instead of what went wrong.
    if (failureCode(cause) !== "REQUEST_DECIDED") failure.value = t("webServiceSteps.after.failedAction", { reason: failureText(cause) });
  }
  if (gone) return;
  busy.value = "";
  await look();
  if (!failure.value && line.value) announce(line.value.text, { now: true });
}
function inPanel() {
  if (show && unitId.value && version.value) show({ kind: "unit", id: unitId.value, tab: "versions", version: version.value });
}
</script>

<template>
  <div v-if="line" class="swap-line" :class="`is-${line.tone}`" data-testid="swap-outcome" :data-mark="line.mark">
    <p class="swap-line-words">
      <svg class="swap-line-mark" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path v-if="line.mark === 'check'" d="M5 12.5l4.5 4.5L19 7.5" />
        <rect v-else-if="line.mark === 'square'" x="7" y="7" width="10" height="10" rx="1.5" />
        <template v-else-if="line.mark === 'warn'"><path d="M12 4l9 15.5H3z" /><path d="M12 10v4M12 17h.01" /></template>
        <path v-else d="M12 19V5M5 12l7-7 7 7" />
      </svg>
      <span class="swap-line-text">{{ line.text }}</span>
      <span v-if="line.aside" class="swap-line-aside">{{ line.aside }}</span>
    </p>
    <div v-if="line.open || (line.mark === 'wait' && show)" class="swap-line-acts">
      <template v-if="line.open">
        <PgButton size="sm" :danger="failing" :variant="failing ? 'outline' : 'solid'" :disabled="!!busy" :loading="busy === 'accept'" data-testid="swap-outcome-accept" @click="decide(true)">{{ failing ? t("webServiceSteps.card.acceptAnyway") : t("webServiceSteps.card.accept", { n: label }) }}</PgButton>
        <PgButton size="sm" :variant="failing ? 'solid' : 'outline'" :disabled="!!busy" :loading="busy === 'decline'" data-testid="swap-outcome-decline" @click="decide(false)">{{ t("webServiceSteps.card.decline") }}</PgButton>
      </template>
      <button v-if="show" type="button" class="swap-line-link" data-testid="swap-outcome-panel" @click="inPanel">{{ t("webServiceSteps.after.seeInPanel") }}</button>
    </div>
    <p v-if="failure" class="swap-line-failure" role="alert">{{ failure }}</p>
  </div>
</template>

<style scoped>
/* Board 54, "确认之后": a line of the conversation 32 high, 14/22; only the mark takes a colour, the rest of the news is the words. */
.swap-line { display: flex; flex-direction: column; min-width: 0; }
.swap-line-words { display: flex; flex-wrap: wrap; align-items: center; gap: 0 8px; min-height: 32px; margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); color: var(--el-text-color-primary); }
.swap-line-mark { flex: none; color: var(--el-text-color-secondary); }
.is-good .swap-line-mark { color: var(--pg-success-text); }
.is-wait .swap-line-mark { color: var(--pg-warning-text); }
.is-bad .swap-line-mark { color: var(--pg-danger-text); }
.swap-line-text { min-width: 0; overflow-wrap: anywhere; }
.swap-line-aside { min-width: 0; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.swap-line-acts { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 2px 0 4px 24px; }
.swap-line-link { min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.swap-line-link:hover { background: var(--el-fill-color-light); }
.swap-line-link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.swap-line-failure { margin: 0 0 4px 24px; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
@media (max-width: 600px) { .swap-line-link { min-height: 44px; } }
</style>
