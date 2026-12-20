<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { copyPlainText } from "@/agent/copyText";
import { formatSentTime } from "@/agent/timeText";
import { failureText, serviceReason } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitConfig, type UnitConfigPatch, type UnitVariable } from "@/api/webUnits";
import { PgButton, PgIconButton, PgMenu, toast, type PgMenuEntry } from "@/components/base";
import { Copy, Delete, Edit, Fail, Key, More, Undo, Warning } from "@/components/icons/lineIcons";
import { nameProblem, platformWord, valueTooLong } from "./configModel";
import EgressSection from "./EgressSection.vue";
import { serviceRuns, type ServiceItem } from "./model";
import { useServiceDialogs } from "./useServiceActions";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * A service's settings (ui-details 51): its variables, a line each, and its
 * secrets, which are written and never read. A change waits at the foot of the
 * page until it is saved, and saving restarts the service, this one only. What
 * it may use is on its 资源 tab, beside its curves (the user's word on 11-27).
 */
const props = defineProps<{ item: ServiceItem }>();
const panel = useWebServicesPanelState(), dialogs = useServiceDialogs();
const { say, day, locale } = useServiceWords();
const { t } = useI18n();
const uid = useId();
const config = shallowRef<UnitConfig | null>(null), error = ref("");
let ticket = 0, controller: AbortController | undefined;
async function load() {
  const mine = ++ticket, abort = new AbortController();
  controller?.abort(); controller = abort;
  try { const answer = await webUnitsApi.config(props.item.id, abort.signal); if (mine === ticket) { config.value = answer; error.value = ""; } }
  catch (cause) { if (mine === ticket && !abort.signal.aborted) error.value = failureText(cause); }
}
watch(() => [props.item.id, props.item.version, props.item.generation, props.item.state, props.item.unit?.updated_at ?? ""].join("\n"), (now, before) => {
  if (before !== undefined && now.split("\n")[0] !== before.split("\n")[0]) { config.value = null; reset(); }
  void load();
}, { immediate: true });
onBeforeUnmount(() => { ticket++; controller?.abort(); });

// ── what was changed and is not saved ───────────────────────────────────────
const env = ref<Record<string, string | null>>({}), secrets = ref<Record<string, string | null>>({});
const changes = computed(() => Object.keys(env.value).length + Object.keys(secrets.value).length);
function reset() { env.value = {}; secrets.value = {}; editing.value = ""; adding.value = ""; problem.value = ""; }
function without<T>(record: Record<string, T>, key: string): Record<string, T> { const { [key]: _gone, ...rest } = record; return rest; }

// ── variables ───────────────────────────────────────────────────────────────
interface Row { name: string; value: string; own: boolean; manifest?: string; changed: boolean; gone: boolean; added: boolean }
const rows = computed<Row[]>(() => {
  const known = config.value?.env ?? [], out: Row[] = known.map((entry: UnitVariable) => {
    const edit = env.value[entry.name];
    return { name: entry.name, value: edit === null ? entry.manifest ?? "" : edit ?? entry.value, own: entry.own, manifest: entry.manifest, changed: edit !== undefined, gone: edit === null && entry.manifest === undefined, added: false };
  });
  for (const [name, value] of Object.entries(env.value)) if (value !== null && !known.some(entry => entry.name === name)) out.push({ name, value, own: true, changed: true, gone: false, added: true });
  return out;
});
const secretRows = computed(() => {
  const known = config.value?.secrets ?? [];
  const out = known.map(entry => ({ ...entry, edit: secrets.value[entry.name] as string | null | undefined, added: false }));
  for (const [name, value] of Object.entries(secrets.value)) if (value !== null && !known.some(entry => entry.name === name)) out.push({ name, set: false, declared: false, edit: value, added: true });
  return out;
});
const platformRows = computed(() => config.value?.platform_env ?? []);

/** The row that is being typed in: a variable's, or a secret's. */
const editing = ref(""), draft = ref(""), editor = ref<HTMLInputElement | null>(null);
function setEditor(value: unknown) { editor.value = value as HTMLInputElement | null; }
function editValue(row: Row) { editing.value = `env:${row.name}`; draft.value = row.value; void nextTick(() => editor.value?.select()); }
function editSecret(name: string) { editing.value = `secret:${name}`; draft.value = ""; void nextTick(() => editor.value?.focus()); }
function settle(keep = true) {
  const [kind, ...parts] = editing.value.split(":"), name = parts.join(":");
  if (!kind || !name) return;
  if (keep && !valueTooLong(draft.value)) {
    if (kind === "env") {
      const row = config.value?.env.find(entry => entry.name === name);
      env.value = row && row.value === draft.value ? without(env.value, name) : { ...env.value, [name]: draft.value };
    } else if (draft.value) secrets.value = { ...secrets.value, [name]: draft.value };
  }
  editing.value = ""; draft.value = "";
}
function onEditKey(event: KeyboardEvent) {
  if (event.isComposing) return;
  if (event.key === "Enter") { event.preventDefault(); settle(); }
  else if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); settle(false); }
}
function rowMenu(row: Row): PgMenuEntry[] {
  return [
    { key: "edit", label: say("config.edit"), icon: Edit },
    { key: "copy", label: say("config.copyValue"), icon: Copy, disabled: !row.value },
    ...(row.changed && !row.added ? [{ key: "undo", label: say("config.undo"), icon: Undo }] : []),
    ...(row.own && row.manifest !== undefined && !row.changed ? [{ key: "manifest", label: say("config.useManifest"), icon: Undo, description: row.manifest || say("config.emptyValue") }] : []),
    ...(row.own && row.manifest === undefined && !row.gone ? [{ separator: true as const }, { key: "remove", label: say("config.removeVariable"), icon: Delete, danger: true }] : []),
  ];
}
async function chooseRow(row: Row, key: string) {
  if (key === "edit") editValue(row);
  else if (key === "copy") toast(say(await copyPlainText(row.value) ? "config.valueCopied" : "action.copyFailed"));
  else if (key === "undo") env.value = without(env.value, row.name);
  else if (key === "manifest") env.value = { ...env.value, [row.name]: null };
  else if (key === "remove") env.value = row.added ? without(env.value, row.name) : { ...env.value, [row.name]: null };
}

// ── one more ────────────────────────────────────────────────────────────────
const adding = ref<"" | "env" | "secret">(""), newName = ref(""), newValue = ref(""), nameInput = ref<HTMLInputElement | null>(null), addTried = ref(false);
const addMenu = computed<PgMenuEntry[]>(() => [
  { key: "env", label: say("config.variable"), icon: Edit },
  { key: "secret", label: say("config.secret"), icon: Key, description: say("config.secretHint") },
]);
function add(kind: string) { adding.value = kind as "env" | "secret"; newName.value = ""; newValue.value = ""; addTried.value = false; void nextTick(() => nameInput.value?.focus()); }
const taken = computed(() => [...(config.value?.env ?? []).map(entry => entry.name), ...(config.value?.secrets ?? []).map(entry => entry.name), ...Object.keys(env.value), ...Object.keys(secrets.value)]);
const addProblem = computed(() => {
  const issue = nameProblem(newName.value.trim(), taken.value, config.value?.platform_env ?? []);
  if (issue) return say(`config.${issue}`);
  if (adding.value === "secret" && !newValue.value) return say("config.valueMissing");
  return valueTooLong(newValue.value) ? say("config.valueTooLong") : "";
});
function confirmAdd() {
  addTried.value = true;
  if (addProblem.value) return;
  const name = newName.value.trim();
  if (adding.value === "env") env.value = { ...env.value, [name]: newValue.value };
  else secrets.value = { ...secrets.value, [name]: newValue.value };
  adding.value = ""; newValue.value = "";
}
function onAddKey(event: KeyboardEvent) {
  if (event.isComposing) return;
  if (event.key === "Enter") { event.preventDefault(); confirmAdd(); }
  else if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); adding.value = ""; newValue.value = ""; }
}

// ── saving ──────────────────────────────────────────────────────────────────
const saving = ref(false), problem = ref("");
const runs = computed(() => serviceRuns(props.item));
const busy = computed(() => !!panel.unitBusy.value[props.item.id] || !!props.item.activation);
async function save() {
  if (saving.value || busy.value) return;
  settle();
  if (!changes.value) return;
  saving.value = true; problem.value = "";
  const { id } = props.item;
  let restarted = false;
  try {
    for (const [name, value] of Object.entries(secrets.value)) {
      if (value === null) await webUnitsApi.removeSecret(id, name); else await webUnitsApi.setSecret(id, name, value);
      secrets.value = without(secrets.value, name);
      restarted = true;
    }
    if (Object.keys(env.value).length) {
      const update = await webUnitsApi.setConfig(id, { env: env.value });
      config.value = update; env.value = {};
      if (update.restart_error) problem.value = say("config.savedNotRestarted", { reason: serviceReason(update.restart_error) });
      restarted = restarted && !update.restarted;
    }
    // A secret alone restarts nothing by itself: the next start takes it up.
    if (restarted && runs.value && !problem.value) await panel.restart(id);
    if (!problem.value) toast(say(runs.value ? "config.savedRestarting" : "config.saved"));
  } catch (cause) { problem.value = failureText(cause); }
  finally { saving.value = false; void load(); panel.loadSoon(); }
}
const restartNow = () => { void panel.restart(props.item.id); };
/** What it may reach outside was decided from here: read again what that changed, and how the service now is, if it was restarted. */
const reachChanged = () => { void load(); panel.loadSoon(); };
/** Whether a version an Agent proposes waits for the owner: saved on its own, and nothing is restarted for it. */
const swapping = ref(false);
async function setSwap(on: boolean) {
  if (swapping.value || !config.value) return;
  swapping.value = true; problem.value = "";
  try { config.value = { ...config.value, ...await webUnitsApi.setConfig(props.item.id, { swap_when_tested: on }) }; toast(say("config.saved")); }
  catch (cause) { problem.value = failureText(cause); }
  finally { swapping.value = false; }
}
/** Whether the service's Agent restarts it without asking: saved on its own, like the switch above. */
const allowing = ref(false);
async function setAgentRestart(on: boolean) {
  if (allowing.value || !config.value) return;
  allowing.value = true; problem.value = "";
  try { config.value = { ...config.value, ...await webUnitsApi.setConfig(props.item.id, { agent_restart: on }) }; toast(say("config.saved")); }
  catch (cause) { problem.value = failureText(cause); }
  finally { allowing.value = false; }
}
/**
 * Whether the Agent on it is asked to look into what goes wrong with it, and how often in a day
 * (web/web_units_wake.go): saved on their own, like the switch above.
 */
const waking = ref(false);
const hasAgent = computed(() => !!props.item.unit?.agent);
const WAKE_CHOICES = [1, 2, 3, 5, 10];
const wakeChoices = computed(() => [...new Set([...WAKE_CHOICES, config.value?.wakes_per_day ?? 3])].sort((a, b) => a - b));
/** "每叫一次都是一轮对话，" and "。" around the words that are strong. */
const quota = computed(() => { void locale.value; const [before, after] = say("config.wakeQuota", { strong: "\u0000" }).split("\u0000"); return [before ?? "", after ?? ""]; });
/** How often it was asked in the last day, and when next where that used them up (58). */
const wakeUse = computed(() => {
  const used = config.value?.wakes_used ?? 0, next = config.value?.next_wake_at;
  if (next) return say("config.wakeUsedUp", { n: used, time: formatSentTime(Date.parse(next), Date.now(), locale.value) }, used);
  return used ? say("config.wakeUsed", { n: used }, used) : say("config.wakeUsedNone");
});
async function setWake(patch: UnitConfigPatch) {
  if (waking.value || !config.value) return;
  waking.value = true; problem.value = "";
  try { config.value = { ...config.value, ...await webUnitsApi.setConfig(props.item.id, patch) }; toast(say("config.saved")); }
  catch (cause) { problem.value = failureText(cause); }
  finally { waking.value = false; }
}
const notes = computed(() => (config.value?.notes ?? []).map(note => note.code === "ENV_RESERVED" ? say("config.reservedNote") : note.message).filter((text, index, all) => all.indexOf(text) === index));
</script>

<template>
  <div class="config" data-testid="web-service-config">
    <div v-if="!config" class="state" :role="error ? 'alert' : 'status'">
      <template v-if="error"><Fail class="state-fail" /><p class="state-body">{{ error }}</p><PgButton @click="load">{{ say('retry') }}</PgButton></template>
      <span v-else class="pg-sr-only">{{ say('loading') }}</span>
    </div>
    <template v-else>
      <div class="scroll" tabindex="-1">
        <p v-if="config.restart_required && !changes && runs" class="restart" role="status"><Warning /><span>{{ say('config.restartNeeded') }}</span><PgButton size="sm" :disabled="busy" @click="restartNow">{{ say('action.restart') }}</PgButton></p>

        <section class="block">
          <h4>{{ say('config.env') }}
            <PgMenu :items="addMenu" :label="say('config.add')" :sheet="say('config.add')" :cancel-label="say('cancel')" placement="bottom-end" @select="add">
              <template #trigger="{ props: bind }"><button v-bind="bind" type="button" class="text-button" data-testid="web-service-config-add">{{ say('config.add') }}</button></template>
            </PgMenu>
          </h4>
          <p v-if="!rows.length && !secretRows.length && !adding" class="note">{{ say('config.noEnv') }}</p>
          <div v-for="row in rows" :key="`env:${row.name}`" class="row" :class="{ gone: row.gone }" data-testid="web-service-variable">
            <span class="name">{{ row.name }}</span>
            <input v-if="editing === `env:${row.name}`" :ref="setEditor" v-model="draft" class="field" :aria-label="say('config.valueOf', { name: row.name })" autocapitalize="off" autocorrect="off" spellcheck="false" @keydown="onEditKey" @blur="settle()" />
            <button v-else type="button" class="value" :aria-label="say('config.editValueOf', { name: row.name })" @click="editValue(row)"><span>{{ row.gone ? say('config.willRemove') : row.value || say('config.emptyValue') }}</span></button>
            <span v-if="row.changed" class="mark">{{ say('config.notSaved') }}</span>
            <PgMenu :items="rowMenu(row)" :label="say('moreNamed', { name: row.name })" :sheet="row.name" :cancel-label="say('cancel')" placement="bottom-end" @select="chooseRow(row, $event)">
              <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" class="small" :size="28" :label="say('moreNamed', { name: row.name })" :tip="say('more')"><More /></PgIconButton></template>
            </PgMenu>
          </div>
          <div v-for="name in platformRows" :key="`platform:${name}`" class="row">
            <span class="name">{{ name }}</span><span class="words">{{ say(`config.${platformWord(name)}`) }}</span><span class="tag">{{ say('config.platform') }}</span>
          </div>
          <div v-for="row in secretRows" :key="`secret:${row.name}`" class="row" data-testid="web-service-secret">
            <span class="name">{{ row.name }}</span>
            <template v-if="editing === `secret:${row.name}`">
              <input :ref="setEditor" v-model="draft" type="password" autocomplete="new-password" class="field" :aria-label="say('config.valueOf', { name: row.name })" @keydown="onEditKey" @blur="settle()" />
            </template>
            <template v-else>
              <span class="words" :class="{ missing: row.edit === undefined && !row.set }">
                <Warning v-if="row.edit === undefined && !row.set" /><Key v-else />
                <span>{{ row.edit === null ? say('config.willRemove') : row.edit !== undefined ? say('config.newValue') : row.lost ? say('config.lost') : row.set ? (row.updated_at ? say('config.storedOn', { date: day(row.updated_at) }) : say('config.stored')) : say('config.missing') }}</span>
              </span>
              <span v-if="row.edit !== undefined" class="mark">{{ say('config.notSaved') }}</span>
              <button v-if="row.edit !== undefined" type="button" class="text-button" @click="secrets = without(secrets, row.name)">{{ say('config.undo') }}</button>
              <template v-else>
                <button v-if="row.set" type="button" class="text-button" :aria-label="say('config.removeNamed', { name: row.name })" @click="secrets = { ...secrets, [row.name]: null }">{{ say('config.removeSecret') }}</button>
                <button type="button" class="text-button" :class="{ accent: !row.set }" :aria-label="say(row.set ? 'config.replaceNamed' : 'config.fillNamed', { name: row.name })" @click="editSecret(row.name)">{{ say(row.set ? 'config.replace' : 'config.fill') }}</button>
              </template>
            </template>
          </div>
          <div v-if="adding" class="adding">
            <div class="add-row">
              <input ref="nameInput" v-model="newName" class="field name-field" maxlength="128" :placeholder="say('config.namePlaceholder')" :aria-label="say('config.name')" :aria-invalid="addTried && !!addProblem" :aria-describedby="`${uid}-add`" autocapitalize="off" autocorrect="off" spellcheck="false" data-testid="web-service-config-name" @keydown="onAddKey" />
              <input v-model="newValue" :type="adding === 'secret' ? 'password' : 'text'" :autocomplete="adding === 'secret' ? 'new-password' : 'off'" class="field" :placeholder="say(adding === 'secret' ? 'config.secretPlaceholder' : 'config.valuePlaceholder')" :aria-label="say('config.value')" autocapitalize="off" autocorrect="off" spellcheck="false" data-testid="web-service-config-value" @keydown="onAddKey" />
            </div>
            <div class="add-row"><span :id="`${uid}-add`" class="add-note" :class="{ bad: addTried && addProblem }" :role="addTried && addProblem ? 'alert' : undefined">{{ addTried && addProblem ? addProblem : say(adding === 'secret' ? 'config.secretHint' : 'config.variableHint') }}</span><PgButton variant="text" size="sm" @click="adding = ''; newValue = ''">{{ say('cancel') }}</PgButton><PgButton size="sm" data-testid="web-service-config-add-yes" @click="confirmAdd">{{ say('config.addYes') }}</PgButton></div>
          </div>
          <p class="note">{{ say('config.secretsNote') }}</p>
          <p v-for="text in notes" :key="text" class="note warn">{{ text }}</p>
        </section>

        <EgressSection v-if="config.egress" :item="item" :view="config.egress" :runs="runs" :busy="busy" @restart="restartNow" @changed="reachChanged" />

        <section v-if="config.swap_when_tested !== undefined" class="block">
          <h4>{{ say('config.swaps') }}</h4>
          <div class="row swap">
            <label class="resource-name" :for="`${uid}-swap`">{{ say('config.swapWhenTested') }}</label>
            <el-switch :id="`${uid}-swap`" :model-value="config.swap_when_tested" :loading="swapping" :disabled="swapping" :aria-describedby="`${uid}-swap-note`" data-testid="web-service-config-swap" @update:model-value="setSwap(!!$event)" />
          </div>
          <p :id="`${uid}-swap-note`" class="note">{{ say(config.swap_when_tested ? 'config.swapOn' : 'config.swapOff') }}</p>
        </section>

        <section v-if="config.agent_restart !== undefined" class="block">
          <h4>{{ t('webServiceAsk.config.title') }}</h4>
          <div class="row swap">
            <label class="resource-name" :for="`${uid}-agent-restart`">{{ t('webServiceAsk.config.agentRestart') }}</label>
            <el-switch :id="`${uid}-agent-restart`" :model-value="config.agent_restart" :loading="allowing" :disabled="allowing" :aria-describedby="`${uid}-agent-restart-note`" data-testid="web-service-config-agent-restart" @update:model-value="setAgentRestart(!!$event)" />
          </div>
          <p :id="`${uid}-agent-restart-note`" class="note">{{ t(config.agent_restart ? 'webServiceAsk.config.agentRestartOn' : 'webServiceAsk.config.agentRestartOff') }}</p>
          <!-- Only a restart may be done without asking (board 60（二）, 事先允许). -->
          <p class="note">{{ t('webServiceAsk.config.others') }}</p>
        </section>
        <section v-if="config.wake_agent !== undefined" class="block" data-testid="web-service-config-wake">
          <h4>{{ say('config.wakeTitle') }}</h4>
          <div class="row swap">
            <label class="resource-name" :for="`${uid}-wake`">{{ say('config.wakeAgent') }}</label>
            <el-switch :id="`${uid}-wake`" :model-value="config.wake_agent && hasAgent" :loading="waking" :disabled="waking || !hasAgent" :aria-label="say('config.wakeSwitch')" :aria-describedby="`${uid}-wake-note`" data-testid="web-service-config-wake-switch" @update:model-value="setWake({ wake_agent: !!$event })" />
          </div>
          <div v-if="config.wake_agent && hasAgent" class="row resource">
            <label class="resource-name" :for="`${uid}-wakes`">{{ say('config.wakesPerDay') }}</label>
            <el-select :id="`${uid}-wakes`" class="choice" :model-value="config.wakes_per_day" :disabled="waking" :aria-label="say('config.wakesPerDay')" :aria-describedby="`${uid}-wake-note`" data-testid="web-service-config-wakes" @update:model-value="setWake({ wakes_per_day: Number($event) })">
              <el-option v-for="n in wakeChoices" :key="n" :value="n" :label="say('config.wakeTimes', { n }, n)" />
            </el-select>
            <span class="hint">{{ say('config.wakeLimit', { n: WAKE_CHOICES[WAKE_CHOICES.length - 1] }) }}</span>
          </div>
          <div :id="`${uid}-wake-note`" data-testid="web-service-config-wake-note">
            <p v-if="!hasAgent" class="note">{{ say('config.wakeNoAgent') }}</p>
            <p v-else-if="!config.wake_agent" class="note">{{ say('config.wakeOff') }}</p>
            <template v-else>
              <p class="note">{{ say('config.wakeOn', { agent: panel.agentName.value || 'Agent' }) }}</p>
              <p class="note">{{ quota[0] }}<strong class="quota">{{ say('config.wakeQuotaStrong') }}</strong>{{ quota[1] }}<span :class="{ 'used-up': !!config.next_wake_at }">{{ wakeUse }}</span></p>
              <p class="note">{{ say('config.wakeWhere', { name: item.name, example: t('webServicePanel.notice.gaveUp') }) }}</p>
            </template>
          </div>
        </section>

        <section class="remove">
          <PgButton danger :disabled="busy" data-testid="web-service-config-remove" @click="dialogs.remove(item)">{{ say('config.removeService') }}</PgButton><span class="note flat">{{ say('config.removeHint') }}</span>
        </section>
      </div>
      <footer v-if="changes || problem" class="foot">
        <span class="foot-text" :class="{ bad: !!problem }" :role="problem ? 'alert' : undefined">{{ problem || say('config.unsaved', { n: changes }, changes) }}</span>
        <template v-if="changes"><PgButton variant="text" :disabled="saving" data-testid="web-service-config-drop" @click="reset">{{ say('config.drop') }}</PgButton><PgButton variant="solid" :loading="saving" :disabled="busy && !saving" data-testid="web-service-config-save" @click="save">{{ say(runs ? 'config.saveAndRestart' : 'save') }}</PgButton></template>
        <PgButton v-else variant="text" @click="problem = ''">{{ say('gotIt') }}</PgButton>
      </footer>
    </template>
  </div>
</template>

<style scoped>
.config { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.scroll { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 16px; display: flex; flex-direction: column; gap: 20px; outline: none; }
.block { display: flex; flex-direction: column; min-width: 0; }
.block h4 { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 24px; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.row { display: flex; align-items: center; gap: 8px; min-height: 40px; border-bottom: 1px solid var(--el-border-color-extra-light); min-width: 0; }
.name { flex: 0 0 158px; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.value { flex: 1 1 auto; min-width: 0; min-height: 28px; margin-left: -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-align: left; cursor: text; }
.value span { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.value:hover { background: var(--el-fill-color-light); }
.value:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.gone .name, .gone .value { color: var(--el-text-color-placeholder); text-decoration: line-through; }
.words { flex: 1 1 auto; min-width: 0; display: flex; align-items: center; gap: 6px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.words svg { flex: none; width: 14px; height: 14px; }
.words span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.missing { color: var(--pg-warning-text); }
.field { flex: 1 1 auto; min-width: 0; height: 28px; padding: 0 8px; box-sizing: border-box; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: var(--el-text-color-primary); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); outline: none; }
.field:focus { border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.name-field { flex: 0 0 158px; }
.adding { display: flex; flex-direction: column; gap: 6px; padding: 8px 0; border-bottom: 1px solid var(--el-border-color-extra-light); }
.add-row { display: flex; align-items: center; gap: 8px; min-width: 0; }
.add-note { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.bad { color: var(--pg-danger-text); }
.mark { flex: none; color: var(--pg-accent-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.tag { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; }
.text-button { flex: none; min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 400; cursor: pointer; white-space: nowrap; }
.text-button:hover { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
.text-button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.text-button.accent { color: var(--pg-accent-text); }
.small { width: 24px; height: 24px; border-radius: var(--pg-radius-tag); color: var(--el-text-color-secondary); }
.resource-name { flex: 1 1 auto; }
.choice { flex: none; width: 112px; }
.choice :deep(.el-select__selected-item) { color: var(--el-text-color-primary); }
.choice :deep(.el-select__wrapper) { min-height: 28px; padding: 0 10px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); border-radius: var(--pg-radius-control); }
.hint { flex: 0 0 76px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-align: right; white-space: nowrap; }
.note { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.note.warn { color: var(--pg-warning-text); }
.note.flat { margin: 0; }
.note .quota { color: var(--el-text-color-primary); font-weight: 600; }
.note .used-up { color: var(--pg-warning-text); }
.restart { display: flex; align-items: center; gap: 8px; margin: 0; padding: 8px 8px 8px 12px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--pg-warning-text); }
.restart svg { flex: none; width: 16px; height: 16px; }
.restart span { flex: 1 1 auto; min-width: 0; }
.remove { display: flex; align-items: center; gap: 12px; padding-top: 4px; }
.remove :deep(.pg-btn) { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.foot { flex: none; display: flex; align-items: center; gap: 8px; min-height: 52px; padding: 0 12px 0 16px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); }
.foot :deep(.pg-btn--text) { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.foot-text { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.foot-text.bad { color: var(--pg-danger-text); }
.state { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 200px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-body { max-width: 280px; margin: 8px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
@media (max-width: 599px) {
  .name, .name-field { flex-basis: 116px; }
  .hint { flex-basis: 64px; }
  .row { min-height: 48px; }
  .text-button, .value, .field { min-height: 44px; }
  .small { width: 44px; height: 44px; }
  .choice :deep(.el-select__wrapper) { min-height: 44px; }
}
</style>
