<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { observeActivityNudges } from "@/agent/activityNudges";
import { announce } from "@/agent/announcer";
import { formatClock, formatRelativeShort } from "@/agent/timeText";
import { failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitNotice } from "@/api/webUnits";
import { PgButton, PgIconButton, toast } from "@/components/base";
import { Bell, Chat, Check, Close, Fail, Wand, Warning } from "@/components/icons/lineIcons";
import type { ServiceItem } from "./model";
import { troubleHeadline, troubleLines, wakeBusy, wakeLine, wakeOffered } from "./troubleWords";
import { useServiceActions } from "./useServiceActions";
import { useServiceWords } from "./useServiceWords";
import { versionName } from "./versionLabel";

/**
 * What happened to a service lately (ui-details 58 "最近的事", 61 F): at the
 * top of its overview, under the cards that wait, above how it is now. One
 * item a thing: when, what and why, whether its Agent looks into it or why
 * not, and what can be done. Its owner puts an item away ("知道了"), unless the
 * Agent is at work on it still; a week on it goes by itself (the server's).
 */
const props = defineProps<{ item: ServiceItem }>();
const { say, locale } = useServiceWords();
const { panel } = useServiceActions();
const notices = ref<UnitNotice[]>([]);
const busy = ref<Record<string, "wake" | "dismiss">>({});
const agent = computed(() => panel.agentName.value);

let controller: AbortController | undefined, timer: ReturnType<typeof setTimeout> | undefined, ticket = 0;
/** Seen already: what is new is announced once, without taking the focus. */
const seen = new Set<string>();
let primed = false;
async function load() {
  clearTimeout(timer);
  if (props.item.kind !== "unit" || !panel.shown.value) return;
  const mine = ++ticket, abort = new AbortController();
  controller?.abort(); controller = abort;
  try {
    const answer = await webUnitsApi.recent(props.item.id, abort.signal);
    if (mine !== ticket) return;
    const list = answer.notices ?? [];
    for (const notice of list) {
      if (primed && !seen.has(notice.id)) announce(`${props.item.name} · ${headline(notice)}`);
      seen.add(notice.id);
    }
    primed = true;
    notices.value = list;
  } catch {
    // An older server has no recent events for a service: nothing to show.
    if (mine === ticket && !abort.signal.aborted) notices.value = [];
  }
}
/** Nudges come in bursts: one look for each. */
function soon() { clearTimeout(timer); timer = setTimeout(() => void load(), 300); }
watch(() => [props.item.id, panel.shown.value] as const, () => { seen.clear(); primed = false; notices.value = []; void load(); }, { immediate: true });
const stopNudges = observeActivityNudges(nudge => { if (nudge.kind === "web_unit" && (!nudge.unit_id || nudge.unit_id === props.item.id)) soon(); });
onBeforeUnmount(() => { ticket++; clearTimeout(timer); controller?.abort(); stopNudges(); });

/** What a notice is about, with its versions by what they are called (versionLabel.ts). */
const facts = (notice: UnitNotice) => ({ event: notice.kind, version: versionName(notice.version_label, notice.version) || undefined, running: versionName(notice.restored_version_label, notice.restored_version) || undefined, reason: notice.reason });
const headline = (notice: UnitNotice) => troubleHeadline(facts(notice));
const reason = (notice: UnitNotice) => troubleLines(facts(notice)).join("");
/** 11:42 today; 昨天, a weekday or a date before. */
function clock(stamp: string): string {
  const at = Date.parse(stamp), now = Date.now();
  return new Date(at).toDateString() === new Date(now).toDateString() ? formatClock(at, locale.value) : formatRelativeShort(at, now, locale.value);
}
const stopped = (notice: UnitNotice) => notice.kind === "gave-up" || notice.kind === "restore-interrupted";
const line = (notice: UnitNotice) => wakeLine(notice.wake, agent.value, stamp => formatClock(Date.parse(stamp), locale.value));
/** Where its Agent looks into it, while it does and after. */
const conversation = (notice: UnitNotice) => notice.wake?.state === "asked" || notice.wake?.state === "looking" || notice.wake?.state === "done" ? notice.wake.session ?? "" : "";
/** The second way: the version it is about, or its log. */
const look = (notice: UnitNotice) => (notice.kind === "rolled-back" || notice.kind === "not-used") && notice.version
  ? { label: say("recent.version", { n: versionName(notice.version_label, notice.version) }), go: () => panel.go({ kind: "unit", id: props.item.id, tab: "versions", version: notice.version! }) }
  : { label: say("recent.logs"), go: () => panel.go({ kind: "unit", id: props.item.id, tab: "logs" }) };
/** Its owner may have the Agent look into it: nothing did, or it could not then. */
const offered = (notice: UnitNotice) => !!props.item.unit?.agent && (notice.wake ? wakeOffered(notice.wake) : ["gave-up", "rolled-back", "not-used", "restore-interrupted"].includes(notice.kind));

async function wake(notice: UnitNotice) {
  if (busy.value[notice.id]) return;
  busy.value = { ...busy.value, [notice.id]: "wake" };
  try {
    const answer = await webUnitsApi.wakeAgent(props.item.id, notice.id);
    notices.value = notices.value.map(n => n.id === notice.id ? { ...n, wake: answer.wake } : n);
  } catch (cause) {
    toast(say("recent.wakeFailed", { reason: failureText(cause) }), { tone: "error" });
  } finally {
    const { [notice.id]: _, ...rest } = busy.value;
    busy.value = rest;
    soon();
  }
}
async function dismiss(notice: UnitNotice) {
  if (busy.value[notice.id]) return;
  busy.value = { ...busy.value, [notice.id]: "dismiss" };
  try {
    await webUnitsApi.dismissNotice(props.item.id, notice.id);
    notices.value = notices.value.filter(n => n.id !== notice.id);
  } catch (cause) {
    toast(say("recent.dismissFailed", { reason: failureText(cause) }), { tone: "error" });
  } finally {
    const { [notice.id]: _, ...rest } = busy.value;
    busy.value = rest;
  }
}
</script>

<template>
  <section v-if="item.kind === 'unit' && notices.length" class="recent" :aria-label="say('recent.title')" data-testid="web-service-recent">
    <h4>{{ say('recent.title') }}</h4>
    <ul>
      <li v-for="notice in notices" :key="notice.id" class="event" :class="{ stopped: stopped(notice) }" :data-notice="notice.id" :data-kind="notice.kind" :data-wake="notice.wake?.state ?? ''">
        <div class="top">
          <Fail v-if="stopped(notice)" class="mark" aria-hidden="true" />
          <Warning v-else class="mark" aria-hidden="true" />
          <strong class="what">{{ headline(notice) }}</strong>
          <time class="when" :datetime="notice.at">{{ clock(notice.at) }}</time>
          <PgIconButton v-if="!wakeBusy(notice.wake)" class="dismiss" :size="28" :label="say('recent.dismiss', { what: headline(notice) })" :disabled="!!busy[notice.id]" data-testid="web-service-recent-dismiss" @click="dismiss(notice)"><Close /></PgIconButton>
        </div>
        <p v-if="reason(notice)" class="why">{{ reason(notice) }}</p>
        <p v-if="line(notice)" class="agent" :class="line(notice)!.tone">
          <span v-if="line(notice)!.tone === 'busy'" class="dot" aria-hidden="true" />
          <Check v-else-if="line(notice)!.tone === 'done'" class="tick" aria-hidden="true" />
          <Bell v-else class="tick" aria-hidden="true" />
          <span>{{ line(notice)!.text }}</span>
        </p>
        <div class="ways">
          <PgButton v-if="conversation(notice)" size="sm" data-testid="web-service-recent-conversation" @click="panel.openConversation(conversation(notice))"><template #icon><Chat /></template>{{ say('recent.inConversation') }}</PgButton>
          <PgButton v-else-if="offered(notice)" size="sm" :loading="busy[notice.id] === 'wake'" data-testid="web-service-recent-wake" @click="wake(notice)"><template #icon><Wand /></template>{{ say('recent.wake') }}</PgButton>
          <PgButton v-if="notice.wake?.state === 'off'" variant="text" size="sm" data-testid="web-service-recent-settings" @click="panel.go({ kind: 'unit', id: item.id, tab: 'config' })">{{ say('recent.settings') }}</PgButton>
          <PgButton v-else variant="text" size="sm" data-testid="web-service-recent-look" @click="look(notice).go()">{{ look(notice).label }}</PgButton>
        </div>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.recent { display: flex; flex-direction: column; gap: 8px; min-width: 0; }
.recent h4 { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.recent ul { display: flex; flex-direction: column; gap: 8px; margin: 0; padding: 0; list-style: none; }
.event { display: flex; flex-direction: column; gap: 4px; min-width: 0; padding: 12px 12px 12px 14px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-bg-color); }
.top { display: flex; align-items: center; gap: 8px; min-width: 0; min-height: 24px; }
.mark { flex: none; width: 16px; height: 16px; color: var(--pg-warning-text); }
.event.stopped .mark { color: var(--pg-danger-text); }
.what { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-primary); font-weight: 600; overflow-wrap: anywhere; }
.when { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.dismiss { flex: none; margin: -4px -6px -4px 0; }
.why, .agent { margin: 0 0 0 24px; overflow-wrap: anywhere; }
.why { color: var(--el-text-color-regular); }
.agent { display: flex; align-items: flex-start; gap: 6px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.agent .tick { flex: none; width: 14px; height: 14px; margin-top: 2px; }
.agent.done .tick { color: var(--pg-success-text); }
.agent .dot { flex: none; width: 8px; height: 8px; margin: 5px 3px 0; border-radius: 50%; background: var(--el-color-primary); box-shadow: 0 0 0 3px color-mix(in srgb, var(--el-color-primary) 20%, transparent); }
.ways { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 4px 0 0 24px; }
/* The breathing dot that means "in progress" (ui-details 31): the shared one. */
.agent.busy .dot { animation: var(--pg-breathe); }
@media (max-width: 599px) {
  /* A phone: buttons a finger can take (13), 32 high as 58 draws them. */
  .ways :deep(.pg-btn) { min-height: 32px; }
}
</style>
