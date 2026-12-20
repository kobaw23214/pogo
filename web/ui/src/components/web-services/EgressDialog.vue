<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { usePhoneLayout } from "@/agent/phoneLayout";
import { egressProblems, webEgressApi, type EgressSaved } from "@/api/webEgress";
import { failureText, serviceReason } from "@/api/webServiceErrors";
import { PgButton, toast } from "@/components/base";
import { Globe, Lock, ShieldCheck, Warning } from "@/components/icons/lineIcons";
import { draftOf, entriesOf, lineRange, PLATFORM_PORTS, problemsFor, problemsOnLines, problemsStill, readableRequests, replaceLine, withRequests, type EgressTarget, type LineProblem } from "./egress";

/**
 * What one service may reach outside, as an administrator decides it (docs/design/web-services-egress.md §4, §5):
 * nothing, the list only, or anywhere: the internet and local networks (since 2026-12-12), which needs no list, so
 * none is asked for or sent. Under the list and under anywhere alike, the ports of this machine it may reach, a port a
 * line (2026-12-12), with what that opens said beside them. The same dialog opens from the service's 配置 and from the
 * settings' card. What the server cannot take is answered line by line under its field, with the way to write a line
 * where there is one; saving restarts the service, if it runs and that is left ticked.
 */
const props = defineProps<{ target: EgressTarget | null }>();
const emit = defineEmits<{ close: []; saved: [result: EgressSaved] }>();
const { t } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, count?: number) => count === undefined ? t(`webServicePanel.reach.${key}`, params) : t(`webServicePanel.reach.${key}`, params, count);
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const uid = useId();

type Mode = "off" | "list" | "open";
const mode = ref<Mode>("list"), text = ref(""), ports = ref(""), restart = ref(true), busy = ref(false), error = ref("");
/** The lines the server refused, of the list and of the ports, and the two and the choice they were refused for. */
const refused = ref<LineProblem[]>([]), refusedPorts = ref<LineProblem[]>([]), sentText = ref(""), sentPorts = ref(""), sentMode = ref<Mode>("list");
const area = ref<HTMLTextAreaElement | null>(null), portArea = ref<HTMLTextAreaElement | null>(null);
const radios: Partial<Record<Mode, HTMLInputElement | null>> = {};
const setRadio = (value: Mode, el: unknown) => { radios[value] = el as HTMLInputElement | null; };

const shown = computed({ get: () => !!props.target, set: value => { if (!value) close(); } });
const requests = computed(() => props.target ? readableRequests(props.target.requested, props.target.unreadable) : []);
/** "按申请填入" has something to add. */
const fillAdds = computed(() => withRequests(text.value, requests.value) !== text.value);
// What was said of the whole holds while nothing it was about is changed: the list counts the ports among its 64.
const problems = computed(() => problemsStill(refused.value, text.value, text.value === sentText.value && ports.value === sentPorts.value && mode.value === sentMode.value));
const portProblems = computed(() => problemsStill(refusedPorts.value, ports.value, ports.value === sentPorts.value && mode.value === sentMode.value));
/** A port is written: what it opens is said under them. */
const hasPorts = computed(() => entriesOf(ports.value).entries.length > 0);
const platformPorts = computed(() => PLATFORM_PORTS.join(t("webServicePanel.listSeparator")));

// Each time it opens, for one service: what is approved, or what is asked for.
watch(() => props.target?.service_id ?? "", id => {
  const target = props.target;
  if (!id || !target) return;
  const draft = draftOf(target.approved, requests.value);
  mode.value = draft.mode; text.value = draft.text; ports.value = draft.ports; restart.value = target.running;
  busy.value = false; error.value = ""; refused.value = []; refusedPorts.value = []; sentText.value = ""; sentPorts.value = "";
}, { immediate: true });

const choices = computed(() => [
  { value: "off" as const, icon: Lock, title: say("dialog.off"), hint: say("dialog.offHint") },
  { value: "list" as const, icon: ShieldCheck, title: say("dialog.list"), hint: say("dialog.listHint") },
  { value: "open" as const, icon: Globe, title: say("dialog.open"), hint: say("dialog.openHint") },
]);
/** How a line is written (§3.3). The lines are the platform's own; what they mean is said in the reader's language. */
const EXAMPLES = [
  { text: "api.example.com:443", key: "port" },
  { text: "*.example.com:443", key: "suffix" },
  { text: "pay.example.com", key: "any" },
  { text: "93.184.215.14:8443", key: "ip" },
  { text: "10.20.0.0/16:5432", key: "range" },
  { text: "10.20.1.5:6000-6010", key: "ports" },
] as const;
const PROBLEMS = ["ENTRY_INVALID", "ENTRY_TOO_LONG", "ENTRY_SCHEME", "ENTRY_IPV6", "ENTRY_NOT_CANONICAL", "ENTRY_TOO_BROAD", "ENTRY_NOWHERE", "ENTRY_PORT", "ENTRY_WILDCARD", "TOO_MANY_ENTRIES", "LIST_EMPTY", "MODE_INVALID",
  "ENTRY_HOST_NAME", "HOST_PORT_INVALID", "HOST_PORT_RANGE", "HOST_PORT_OUT_OF_RANGE", "HOST_PORT_PLATFORM", "TOO_MANY_HOST_PORTS"];
/** What is wrong with a line, by its code; one the page has no words for, as the server put it. */
const reasonOf = (problem: LineProblem) => PROBLEMS.includes(problem.code) ? say(`problem.${problem.code}`, { ports: platformPorts.value }) : problem.message || say("problem.ENTRY_INVALID");
const describedBy = computed(() => [`${uid}-hint`, problems.value.length ? `${uid}-problems` : ""].filter(Boolean).join(" "));
const portsDescribedBy = computed(() => [`${uid}-ports-hint`, portProblems.value.length ? `${uid}-port-problems` : "", hasPorts.value && mode.value !== "off" ? `${uid}-ports-note` : ""].filter(Boolean).join(" "));

/** Focus on the choice made, the first thing in it. */
function opened() { radios[mode.value]?.focus?.(); }
/** Puts the caret on a line of the list, or of the ports, selecting it; line 0 is the end of it. */
function selectLine(line: number, of: "list" | "ports" = "list") {
  const el = of === "ports" ? portArea.value : area.value;
  if (!el) return;
  el.focus?.();
  const [start, end] = lineRange(of === "ports" ? ports.value : text.value, line);
  el.setSelectionRange?.(start, end);
}
function fill() {
  text.value = withRequests(text.value, requests.value);
  if (mode.value === "off") mode.value = "list";
}
/** The way the server would write a line, in its place; the caret goes to it, as the button it was on is gone. */
function use(problem: LineProblem) {
  text.value = replaceLine(text.value, problem.line, problem.suggestion);
  void nextTick(() => selectLine(problem.line));
}
function onKey(event: KeyboardEvent) {
  if (event.isComposing) return;
  if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) { event.preventDefault(); void save(); }
}
function close() { if (!busy.value) emit("close"); }

async function save() {
  const target = props.target;
  if (!target || busy.value) return;
  const before = text.value, portsBefore = ports.value, chosen = mode.value, sent = entriesOf(before), sentPortLines = entriesOf(portsBefore);
  busy.value = true; error.value = ""; refused.value = []; refusedPorts.value = [];
  try {
    const result = await webEgressApi.setService(target.service_id, {
      mode: chosen, entries: chosen === "list" ? sent.entries : [], host_ports: chosen === "off" ? [] : sentPortLines.entries, restart: target.running && restart.value,
    });
    if (result.restart_error) toast(say("dialog.savedNotRestarted", { reason: serviceReason(result.restart_error) }), { tone: "error" });
    else toast(say(result.restarted ? "dialog.savedRestarting" : "dialog.saved"));
    busy.value = false;
    emit("saved", result);
    emit("close");
  } catch (cause) {
    const lines = egressProblems(cause);
    if (lines?.length) {
      refused.value = problemsOnLines(problemsFor(lines, "list"), sent); refusedPorts.value = problemsOnLines(problemsFor(lines, "host_ports"), sentPortLines);
      sentText.value = before; sentPorts.value = portsBefore; sentMode.value = chosen;
      const first = refused.value.find(problem => problem.line > 0), firstPort = refusedPorts.value.find(problem => problem.line > 0);
      if (first) void nextTick(() => selectLine(first.line));
      else if (firstPort) void nextTick(() => selectLine(firstPort.line, "ports"));
    } else error.value = failureText(cause);
  } finally { busy.value = false; }
}
</script>

<template>
  <el-dialog v-model="shown" :title="say('dialog.title', { name: target?.name ?? '' })" width="min(520px, calc(100vw - 32px))" top="6vh" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" :close-on-click-modal="false" :close-on-press-escape="!busy" data-testid="web-service-reach-dialog" @opened="opened">
    <form novalidate @submit.prevent="save">
      <div class="kinds" role="radiogroup" :aria-label="say('dialog.how')">
        <label v-for="choice in choices" :key="choice.value" class="card" :class="{ on: mode === choice.value }">
          <input :ref="el => setRadio(choice.value, el)" type="radio" class="pg-sr-only" :name="`${uid}-mode`" :value="choice.value" :checked="mode === choice.value" :disabled="busy" :data-testid="`web-service-reach-mode-${choice.value}`" @change="mode = choice.value" />
          <component :is="choice.icon" class="card-icon" />
          <span class="card-text"><strong>{{ choice.title }}</strong><span>{{ choice.hint }}</span></span>
        </label>
      </div>
      <p v-if="mode === 'open'" class="open-note" data-testid="web-service-reach-open-note"><Warning class="open-mark" /><span>{{ say('dialog.openNote') }}</span></p>
      <template v-else>
        <!-- Open reaches anywhere without a list: none is asked for. What was typed stays, for a list chosen again. -->
        <div class="entries-head">
          <label class="label" :for="`${uid}-entries`">{{ say('dialog.entries') }}</label>
          <button v-if="requests.length" type="button" class="text-button" :disabled="busy || !fillAdds" data-testid="web-service-reach-fill" @click="fill">{{ say('dialog.fromRequests') }}</button>
        </div>
        <textarea :id="`${uid}-entries`" ref="area" :value="text" class="entries" rows="6" :disabled="busy || mode === 'off'" :aria-invalid="problems.length ? 'true' : undefined" :aria-describedby="describedBy" spellcheck="false" autocapitalize="off" autocomplete="off" data-testid="web-service-reach-entries" @input="text = ($event.target as HTMLTextAreaElement).value" @keydown="onKey" />
        <div v-if="problems.length" :id="`${uid}-problems`" class="problems" role="alert" data-testid="web-service-reach-problems">
          <p class="problems-head">{{ say('dialog.problems', { n: problems.length }, problems.length) }}</p>
          <ul>
            <li v-for="problem in problems" :key="problem.key" data-testid="web-service-reach-problem">
              <span v-if="problem.line" class="where">{{ say('dialog.line', { n: problem.line }) }}{{ problem.text ? ' ' : '' }}<code v-if="problem.text" class="was">{{ problem.text }}</code>{{ t('webServicePanel.colon') }}</span>
              <span class="why">{{ reasonOf(problem) }}</span>
              <span v-if="problem.suggestion && problem.line" class="suggest">{{ say('dialog.suggest') }}<button type="button" class="use" :aria-label="say('dialog.use', { text: problem.suggestion })" data-testid="web-service-reach-suggestion" @click="use(problem)"><code>{{ problem.suggestion }}</code></button></span>
            </li>
          </ul>
        </div>
        <p :id="`${uid}-hint`" class="hint">{{ say('dialog.entriesHint') }}</p>
        <p class="examples-head">{{ say('dialog.examples') }}</p>
        <dl class="examples" data-testid="web-service-reach-examples">
          <div v-for="example in EXAMPLES" :key="example.text"><dt><code>{{ example.text }}</code></dt><dd>{{ say(`dialog.example.${example.key}`) }}</dd></div>
        </dl>
      </template>
      <!-- The ports of this machine, under the list and under anywhere alike (2026-12-12): none by default. -->
      <div class="entries-head ports-head">
        <label class="label" :for="`${uid}-ports`">{{ say('dialog.hostPorts') }}</label>
      </div>
      <textarea :id="`${uid}-ports`" ref="portArea" :value="ports" class="entries ports" rows="3" :disabled="busy || mode === 'off'" :aria-invalid="portProblems.length ? 'true' : undefined" :aria-describedby="portsDescribedBy" spellcheck="false" autocapitalize="off" autocomplete="off" data-testid="web-service-reach-ports" @input="ports = ($event.target as HTMLTextAreaElement).value" @keydown="onKey" />
      <div v-if="portProblems.length" :id="`${uid}-port-problems`" class="problems" role="alert" data-testid="web-service-reach-port-problems">
        <p class="problems-head">{{ say('dialog.portProblems', { n: portProblems.length }, portProblems.length) }}</p>
        <ul>
          <li v-for="problem in portProblems" :key="problem.key" data-testid="web-service-reach-port-problem">
            <span v-if="problem.line" class="where">{{ say('dialog.line', { n: problem.line }) }}{{ problem.text ? ' ' : '' }}<code v-if="problem.text" class="was">{{ problem.text }}</code>{{ t('webServicePanel.colon') }}</span>
            <span class="why">{{ reasonOf(problem) }}</span>
          </li>
        </ul>
      </div>
      <p :id="`${uid}-ports-hint`" class="hint">{{ say('dialog.hostPortsHint', { ports: platformPorts }) }}</p>
      <p v-if="hasPorts && mode !== 'off'" :id="`${uid}-ports-note`" class="open-note ports-note" data-testid="web-service-reach-ports-note"><Warning class="open-mark" /><span>{{ say('hostPortsNote') }}</span></p>
      <template v-if="target?.running">
        <label class="check"><input type="checkbox" :checked="restart" :disabled="busy" data-testid="web-service-reach-restart" @change="restart = ($event.target as HTMLInputElement).checked" /><span>{{ say('dialog.restart') }}</span></label>
        <p v-if="!restart" class="hint">{{ say('dialog.restartLater') }}</p>
      </template>
      <p v-if="error" class="error" role="alert" data-testid="web-service-reach-error">{{ error }}</p>
    </form>
    <template #footer>
      <PgButton v-if="!phone" :disabled="busy" @click="close">{{ t('webServicePanel.cancel') }}</PgButton>
      <PgButton variant="solid" :loading="busy" data-testid="web-service-reach-save" @click="save">{{ say('dialog.save') }}</PgButton>
      <PgButton v-if="phone" variant="text" :disabled="busy" @click="close">{{ t('webServicePanel.cancel') }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.kinds { display: flex; flex-direction: column; gap: 8px; }
.card { display: flex; align-items: flex-start; gap: 10px; min-height: 56px; padding: 10px 12px; box-sizing: border-box; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); cursor: pointer; }
.card.on { border-color: var(--el-color-primary); box-shadow: inset 0 0 0 1px var(--el-color-primary); }
.card:has(input:focus-visible) { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.card:has(input:disabled) { cursor: default; }
.card-icon { flex: none; width: 16px; height: 16px; margin-top: 2px; color: var(--el-text-color-regular); }
.card-text { flex: 1 1 auto; min-width: 0; display: flex; flex-direction: column; font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); }
.card-text strong { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.open-note { display: flex; align-items: flex-start; gap: 6px; margin: 10px 0 0; padding: 8px 10px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--pg-warning-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.open-mark { flex: none; width: 14px; height: 14px; margin-top: 2px; }
.ports-note { margin-top: 8px; }
.entries-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 28px; margin-top: 14px; }
.ports-head { margin-top: 16px; }
.label { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.text-button { flex: none; min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; white-space: nowrap; }
.text-button:hover:not(:disabled) { background: var(--el-fill-color-light); }
.text-button:disabled { color: var(--el-text-color-placeholder); cursor: default; }
.text-button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.entries { display: block; width: 100%; min-height: 120px; margin-top: 6px; padding: 6px 8px; box-sizing: border-box; resize: vertical; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: var(--el-text-color-primary); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-aux); outline: none; }
.entries.ports { min-height: 76px; }
.entries:focus { border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.entries:disabled { background: var(--el-fill-color-light); color: var(--el-text-color-placeholder); cursor: not-allowed; }
.entries[aria-invalid="true"] { border-color: var(--pg-danger-text); }
.problems { margin-top: 8px; padding: 8px 10px; border-radius: var(--pg-radius-control); background: var(--el-color-danger-light-9); color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.problems-head { margin: 0 0 2px; font-weight: 600; }
.problems ul { margin: 0; padding: 0; list-style: none; }
.problems li { display: flex; flex-wrap: wrap; align-items: baseline; gap: 0 6px; padding: 2px 0; overflow-wrap: anywhere; }
.where { font-weight: 500; }
.was { font-family: var(--pg-mono); color: var(--el-text-color-primary); }
.why { min-width: 0; }
.suggest { display: inline-flex; align-items: baseline; gap: 4px; color: var(--el-text-color-regular); }
.use { padding: 0 4px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-tag); background: var(--el-bg-color); color: var(--el-text-color-primary); font: inherit; cursor: pointer; }
.use:hover { border-color: var(--el-color-primary); }
.use:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.use code { font-family: var(--pg-mono); }
.hint { margin: 6px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.examples-head { margin: 12px 0 2px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.examples { margin: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.examples > div { display: flex; align-items: baseline; gap: 12px; padding: 1px 0; }
.examples dt { flex: 0 0 168px; min-width: 0; }
.examples dt code { font-family: var(--pg-mono); color: var(--el-text-color-primary); white-space: nowrap; }
.examples dd { flex: 1 1 auto; min-width: 0; margin: 0; color: var(--el-text-color-secondary); }
.check { display: flex; align-items: center; gap: 8px; margin-top: 14px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); cursor: pointer; }
.check input { flex: none; width: 16px; height: 16px; margin: 0; accent-color: var(--pg-solid); }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
@media (max-width: 599px) {
  .examples > div { flex-direction: column; gap: 0; padding: 3px 0; }
  .examples dt { flex: none; }
  .text-button, .use { min-height: 44px; }
  .check { min-height: 44px; }
}
</style>
