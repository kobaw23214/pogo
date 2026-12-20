<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import {
  mcpEvents,
  mcpEventErrorMessage,
  type EventBinding,
  type EventGrant,
  type EventHistory,
  type EventTarget,
  type EventType,
} from "@/api/mcpEvents";
import { randomUUID } from "@/utils/uuid";

const props = defineProps<{ agentId: string; workflowId: string; published?: boolean; publishedVersion?: string }>();
const emit = defineEmits<{ run: [string] }>();
const { t, te, locale } = useI18n();
const sources = ref<EventGrant[]>([]),
  rows = ref<EventBinding[]>([]),
  types = ref<EventType[]>([]);
const target = ref<EventTarget>(),
  enabled = ref(false),
  ready = ref(false),
  busy = ref(false),
  error = ref("");
const selected = ref(""),
  history = ref<EventHistory[]>([]),
  more = ref(false);
const editing = ref(false),
  editRow = ref<EventBinding>(),
  grant = ref(""),
  name = ref("");
const args = ref("{}"),
  sample = ref("{}"),
  pointers = ref<Record<string, string>>({}),
  preview = ref(""),
  requestID = ref("");
const resumeAfterSave = ref(false);
const skipping = ref(""), skipReason = ref("");
const descriptor = computed(() => types.value.find((d) => d.name === name.value));
const activeRow = computed(() => rows.value.find((row) => row.id === selected.value));
const availableSources = computed(() => sources.value.filter(source => !source.source_disabled));
const publishedMode = ref<EventTarget["start_mode"]>();
const targetError = ref("");
let checkedVersion: string | undefined;
const canBind = computed(() => props.published && publishedMode.value === "dataflow");
const inputs = computed(() => target.value?.inputs || []);
const stamp = (n?: number) => (n ? new Date(n).toLocaleString(locale.value) : "—");
function label(value?: string) {
  if (!value) return "";
  const [code, field] = value.split("/", 2);
  const key = "mcpEvents.states." + code;
  return te(key) ? t(key) + (field ? " · " + field : "") : value;
}
// Paused on one occurrence that Pogo itself could not take in: the mapping is
// fine, so do not ask for it to be repaired.
function stateLabel(state?: string, reason?: string) {
  return state === "blocked_mapping" && reason?.startsWith("local_") ? t("mcpEvents.states.blocked_event") : label(state);
}
const evidence = (id: string) => sources.value.find((g) => g.id === id)?.replay;
// A stopped binding saved with an earlier version than the enabled one.
// Enabling a version moves only listening bindings to "needs review"; one that
// was already paused keeps its state, and resuming it would be refused, so it
// is offered the rebind instead.
const staleVersion = (row: EventBinding) =>
  !row.enabled && !!props.publishedVersion && !!row.version_id && row.version_id !== props.publishedVersion;
const sourceLabel = (id: string) =>
  sources.value.find((g) => g.id === id)?.source_name || t("mcpEvents.revoked");
let alive = true,
  timer: ReturnType<typeof setInterval>,
  historyEpoch = 0,
  catalogEpoch = 0,
  listEpoch = 0,
  polling = false;
function message(e: unknown) {
  return mcpEventErrorMessage(e, t);
}
async function action(work: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    await work();
  } catch (e) {
    if (alive) error.value = message(e);
  } finally {
    busy.value = false;
  }
}
async function loadHistory(older = false, merge = false) {
  const id = selected.value;
  if (!id) return;
  const ticket = ++historyEpoch;
  const result = await mcpEvents.history(id, older ? history.value[history.value.length - 1]?.id : undefined);
  if (!alive || id !== selected.value || ticket !== historyEpoch) return;
  const entries = result.history || [];
  if (older) history.value = [...history.value, ...entries];
  else if (
    merge &&
    entries.length &&
    history.value.some((h) => h.id === entries[0].id || entries.some((e) => h.id === e.id))
  ) {
    const current = new Set(entries.map((e) => e.id));
    history.value = [...entries, ...history.value.filter((h) => !current.has(h.id))];
    return;
  } else history.value = entries;
  more.value = entries.length === 50;
}
async function refresh() {
  const ticket = ++listEpoch;
  const [access, list] = await Promise.all([
    mcpEvents.sources(),
    mcpEvents.list(props.agentId, props.workflowId),
  ]);
  if (!alive || ticket !== listEpoch) return;
  sources.value = access.sources || [];
  enabled.value = access.enabled;
  rows.value = list.subscriptions || [];
  ready.value = true;
  if (selected.value && !rows.value.some((row) => row.id === selected.value)) selected.value = "";
  const version = props.publishedVersion;
  if (!props.published || !enabled.value) {
    publishedMode.value = undefined;
    targetError.value = "";
  } else if (publishedMode.value === undefined || version !== checkedVersion) {
    try {
      const current = await mcpEvents.target(props.agentId, props.workflowId);
      if (!alive || ticket !== listEpoch || version !== props.publishedVersion) return;
      checkedVersion = version;
      publishedMode.value = current.start_mode ?? "manual";
      targetError.value = "";
    } catch (e) {
      if (alive && ticket === listEpoch) targetError.value = message(e);
    }
  }
}
async function showHistory(id: string) {
  selected.value = id;
  history.value = [];
  more.value = false;
  await loadHistory();
}
async function catalog(id: string, initialName = "") {
  const ticket = ++catalogEpoch;
  types.value = [];
  name.value = "";
  preview.value = "";
  if (!id) return;
  const result = await mcpEvents.types(id);
  if (!alive || ticket !== catalogEpoch || grant.value !== id) return;
  types.value = result.types || [];
  name.value = initialName || types.value.find((d) => d.delivery.includes("push"))?.name || "";
}
async function edit(row?: EventBinding, resume = false) {
  const version = props.publishedVersion;
  const current = await mcpEvents.target(props.agentId, props.workflowId);
  if (!alive || props.publishedVersion !== version) return;
  if (current.start_mode !== "dataflow") {
    publishedMode.value = "manual";
    throw Object.assign(new Error(), { code: "mcp_event_version" });
  }
  target.value = current;
  resumeAfterSave.value = resume;
  editRow.value = row;
  requestID.value = randomUUID();
  editing.value = true;
  grant.value = row?.grant_id || availableSources.value[0]?.id || "";
  args.value = row?.arguments_text || "{}";
  pointers.value = Object.fromEntries((current.inputs || []).filter(input => row?.mapping?.[input.key]).map(input => [input.key, row!.mapping[input.key]]));
  sample.value = "{}";
  preview.value = "";
  await catalog(grant.value, row?.event_name);
}
function payload() {
  const argsValue: unknown = JSON.parse(args.value);
  if (!argsValue || Array.isArray(argsValue) || typeof argsValue !== "object")
    throw Object.assign(new Error(), { code: "mcp_event_arguments" });
  return {
    grant_id: grant.value,
    event_name: name.value,
    agent_id: props.agentId,
    workflow_id: props.workflowId,
    version_id: target.value?.version_id,
    arguments_text: args.value,
    mapping: Object.fromEntries(Object.entries(pointers.value).filter(([, v]) => v !== "")),
  };
}
async function checkSample() {
  const result = await mcpEvents.preview({
    ...payload(),
    sample: {
      eventId: "preview",
      name: name.value,
      timestamp: new Date().toISOString(),
      data_text: sample.value,
    },
  });
  preview.value = JSON.stringify(result.inputs, null, 2);
}
async function save() {
  const row = await mcpEvents.save(editRow.value?.id || "", {
    ...payload(),
    request_id: requestID.value,
    expected_revision: editRow.value?.revision || 0,
  });
  if (resumeAfterSave.value) {
    editRow.value = row;
    await mcpEvents.control(row, "resume");
  }
  editing.value = false;
  await refresh();
  await showHistory(row.id);
}
async function skipBlocked(row: EventBinding) {
  const reason = skipReason.value.trim();
  if (row.blocked_event_id === undefined || !reason) return;
  await mcpEvents.skip(row, row.blocked_event_id, reason);
  skipping.value = "";
  skipReason.value = "";
  await refresh();
  await showHistory(row.id);
}
function streamAction(row: EventBinding) {
  if (row.enabled) return "pause";
  return row.state === "draft" ? "enable" : "resume";
}
async function control(row: EventBinding, op: "pause" | "enable" | "resume" | "archive") {
  await mcpEvents.control(row, op);
  await refresh();
  await showHistory(row.id);
}
const hints = computed(() => {
  const values = ["/eventId", "/timestamp", "/name", "/data"];
  function walk(node: unknown, base: string, depth: number) {
    if (!node || typeof node !== "object" || depth > 6 || values.length > 150) return;
    const children = (node as { properties?: Record<string, unknown> }).properties;
    for (const [k, v] of Object.entries(children || {})) {
      if (values.length >= 150) return;
      const path = base + "/" + k.replaceAll("~", "~0").replaceAll("/", "~1");
      values.push(path);
      walk(v, path, depth + 1);
    }
  }
  walk(descriptor.value?.payloadSchema, "/data", 0);
  return values;
});
watch(
  [grant, name, args, sample, pointers],
  () => {
    preview.value = "";
  },
  { deep: true, flush: "sync" },
);
watch(() => [props.published, props.publishedVersion] as const, () => {
  publishedMode.value = undefined;
  targetError.value = "";
  editing.value = false;
  if (ready.value) void action(refresh);
});
onMounted(() => {
  void action(refresh);
  timer = setInterval(async () => {
    if (busy.value || polling || editing.value) return;
    polling = true;
    try {
      await refresh();
      if (!busy.value) await loadHistory(false, true);
    } catch (e) {
      if (alive) error.value = message(e);
    } finally {
      polling = false;
    }
  }, 5000);
});
onBeforeUnmount(() => {
  alive = false;
  clearInterval(timer);
});
</script>
<template>
  <div class="event-bindings">
    <p v-if="error && !editing" role="alert">{{ error }}</p>
    <p v-if="ready && !enabled">{{ t("mcpEvents.offHint") }}</p>
    <p v-else-if="ready && !availableSources.length">{{ t("mcpEvents.noSource") }}</p>
    <p v-if="targetError" role="alert">{{ targetError }}</p>
    <p v-if="enabled && !published">{{ t("mcpEvents.needVersion") }}</p>
    <p v-else-if="enabled && publishedMode === 'manual'">{{ t("mcpEvents.needDataflow") }}</p>
    <div v-if="!editing" class="binding-list">
      <button
        v-if="enabled && availableSources.length && canBind"
        type="button"
        :disabled="busy"
        @click="action(() => edit())"
      >
        {{ t("mcpEvents.add") }}
      </button>
      <p v-if="ready && !rows.length">{{ t("mcpEvents.empty") }}</p>
      <article v-for="row in rows" :key="row.id">
        <strong>{{ row.event_name }}</strong> · {{ sourceLabel(row.grant_id) }}
        <p>
          {{ stateLabel(row.state, row.last_reason) }}<template v-if="row.last_reason"> · {{ label(row.last_reason) }}</template>
        </p>
        <p v-if="row.last_detail" class="detail">{{ t("mcpEvents.detail", { text: row.last_detail }) }}</p>
        <p v-if="staleVersion(row)" class="detail" data-testid="event-binding-stale-version">{{ t("mcpEvents.versionMoved") }}</p>
        <small v-if="row.last_checkpoint_at"
          >{{ t("mcpEvents.lastCommit") }} · {{ stamp(row.last_checkpoint_at) }} ·
          {{
            evidence(row.grant_id)
              ? t("mcpEvents.verified") +
                " · " +
                stamp(evidence(row.grant_id)?.at) +
                " · " +
                evidence(row.grant_id)?.retention
              : t("mcpEvents.unverified")
          }}</small
        >
        <div class="actions">
          <button type="button" :disabled="busy" @click="action(() => showHistory(row.id))">
            {{ t("mcpEvents.history") }}
          </button>
          <button v-if="(row.state === 'paused_version' || staleVersion(row)) && canBind && enabled" type="button" :disabled="busy"
            @click="action(() => edit(row, true))">{{ t("mcpEvents.rebind") }}</button>
          <button v-if="row.state === 'blocked_mapping' && row.blocked_event_id !== undefined && enabled && canBind && !staleVersion(row)"
            type="button" :disabled="busy" @click="skipping=row.id; skipReason=''">{{ t("mcpEvents.skip") }}</button>
          <template v-if="row.state !== 'archived'">
            <button v-if="row.state !== 'revoked'" type="button" :disabled="busy || !enabled || !canBind" @click="action(() => edit(row))">
              {{ t("mcpEvents.edit") }}
            </button>
            <button
              v-if="row.state !== 'revoked' && !staleVersion(row)"
              type="button"
              :disabled="busy || (!row.enabled && (!enabled || !canBind))"
              @click="action(() => control(row, streamAction(row)))"
            >
              {{ label(streamAction(row)) }}
            </button>
            <button
              v-if="!row.enabled"
              type="button"
              :disabled="busy"
              @click="action(() => control(row, 'archive'))"
            >
              {{ t("mcpEvents.archive") }}
            </button>
          </template>
        </div>
        <form v-if="skipping === row.id && row.state === 'blocked_mapping' && row.blocked_event_id !== undefined"
          @submit.prevent="action(() => skipBlocked(row))">
          <p>{{ t("mcpEvents.skipImpact", { id: JSON.stringify(row.blocked_event_id) }) }}</p>
          <label>{{ t("mcpEvents.skipReason") }}<input required v-model.trim="skipReason" maxlength="512" /></label>
          <div class="actions">
            <button type="submit" :disabled="busy || !skipReason">{{ t("mcpEvents.skip") }}</button>
            <button type="button" :disabled="busy" @click="skipping=''">{{ t("mcpEvents.back") }}</button>
          </div>
        </form>
      </article>
      <section v-if="activeRow" aria-live="polite">
        <h3>{{ t("mcpEvents.history") }} · {{ activeRow.event_name }}</h3>
        <p v-if="!history.length">{{ t("mcpEvents.noHistory") }}</p>
        <div v-for="h in history" :key="h.id" class="history">
          <time>{{ stamp(h.at) }}</time> <strong>{{ stateLabel(h.kind, h.reason) }}</strong>
          <span v-if="h.event_id || h.kind === 'skipped'">{{ h.event_id || '""' }}</span
          ><span v-if="h.reason">{{ h.kind === "skipped" ? h.reason : label(h.reason) }}</span>
          <span v-if="h.actor && h.kind === 'skipped'">{{ t("mcpEvents.operatorLabel", { actor: h.actor }) }}</span>
          <span v-if="h.attempts">{{ t("mcpEvents.attempts", { n: h.attempts, first: stamp(h.first_at), last: stamp(h.closed_at || h.last_at) }) }}</span>
          <span v-if="h.duplicates">{{ t("mcpEvents.duplicates", { n: h.duplicates }) }}</span>
          <span v-if="h.detail" class="detail">{{ t("mcpEvents.detail", { text: h.detail }) }}</span>
          <button v-if="h.run_id" type="button" @click="emit('run', h.run_id)">
            {{ t("mcpEvents.openRun") }} · {{ h.run_status ? t("agentWorkflow.status." + h.run_status) : "" }}
          </button>
        </div>
        <button v-if="more" type="button" :disabled="busy" @click="action(() => loadHistory(true))">
          {{ t("mcpEvents.more") }}
        </button>
      </section>
    </div>
    <form v-else @submit.prevent="action(save)">
      <label
        >{{ t("mcpEvents.source")
        }}<select
          v-model="grant"
          required
          :disabled="!!editRow || busy"
          @change="action(() => catalog(grant))"
        >
          <option v-for="g in sources" :key="g.id" :value="g.id" :disabled="g.source_disabled">
            {{ g.source_name }}{{ g.identity_mode === "account" ? " · " + t("mcpEvents.personal") : "" }}
          </option>
        </select></label
      >
      <label
        >{{ t("mcpEvents.type")
        }}<select v-model="name" required :disabled="!!editRow || busy">
          <option v-for="d in types" :key="d.name" :value="d.name" :disabled="!d.delivery.includes('push')">
            {{ d.name }}{{ d.delivery.includes("push") ? "" : " · " + t("mcpEvents.noPush") }}
          </option>
        </select></label
      >
      <p v-if="descriptor?.description">{{ descriptor.description }}</p>
      <label
        >{{ t("mcpEvents.args")
        }}<textarea v-model="args" :readonly="!!editRow" rows="2" spellcheck="false" />
      </label>
      <details v-if="descriptor">
        <summary>{{ t("mcpEvents.schema") }}</summary>
        <pre>{{ JSON.stringify(descriptor.inputSchema, null, 2) }}</pre>
      </details>
      <h3>{{ t("mcpEvents.mapping") }}</h3>
      <small
        >{{ t("mcpEvents.version") }} · {{ target?.version_id.slice(0, 12) }} ·
        {{
          t("agentWorkflow.runPermission", {
            mode: t("policyPicker.modes." + (target?.tool_approval_mode || "standard") + ".label"),
          })
        }}</small
      >
      <label v-for="field in inputs" :key="field.key"
        >{{ field.label || field.key }} · {{ field.type || "text" }} {{ field.required ? "*" : ""
        }}<input
          v-model="pointers[field.key]"
          list="pogo-event-pointers"
          placeholder="/data/…"
          :required="field.required && !field.default"
      /></label>
      <datalist id="pogo-event-pointers"><option v-for="path in hints" :key="path" :value="path" /></datalist>
      <details>
        <summary>{{ t("mcpEvents.preview") }}</summary>
        <label>{{ t("mcpEvents.sample") }}<textarea v-model="sample" rows="3" spellcheck="false" /></label
        ><button type="button" :disabled="busy || !name" @click="action(checkSample)">
          {{ t("mcpEvents.preview") }}
        </button>
        <pre v-if="preview">{{ preview }}</pre>
      </details>
      <p v-if="error" role="alert" class="save-error">{{ error }}</p>
      <div class="actions">
        <button type="submit" :disabled="!name || busy">{{ t(resumeAfterSave ? "mcpEvents.rebind" : "mcpEvents.save") }}</button
        ><button type="button" :disabled="busy" @click="editing = false">{{ t("mcpEvents.back") }}</button>
      </div>
    </form>
  </div>
</template>
<style scoped>
.event-bindings {
  display: grid;
  gap: 12px;
  max-height: 68vh;
  overflow: auto;
  padding: 2px;
  color: var(--el-text-color-primary);
}
.event-bindings p,
.event-bindings h3 {
  margin: 4px 0;
}
.event-bindings p,
.event-bindings small,
.history time {
  color: var(--el-text-color-secondary);
}
.event-bindings [role="alert"] {
  color: var(--pg-danger-text);
}
.event-bindings form,
.binding-list,
.event-bindings label,
.event-bindings details[open] {
  display: grid;
  gap: 8px;
}
.event-bindings article,
.event-bindings section,
.history {
  border-top: 1px solid var(--el-border-color-lighter);
  padding: 10px 0;
}
.event-bindings button,
.event-bindings input,
.event-bindings select,
.event-bindings textarea {
  background: var(--el-bg-color);
  color: inherit;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-tag);
  padding: 7px 10px;
  font: inherit;
}
.event-bindings button,
.event-bindings summary {
  cursor: pointer;
  justify-self: start;
}
.event-bindings button:disabled {
  opacity: 0.55;
  cursor: default;
}
.event-bindings textarea,
.event-bindings pre,
.event-bindings input {
  font-family: var(--el-font-family-monospace, monospace);
}
.event-bindings pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 180px;
  overflow: auto;
}
.actions,
.history {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.actions {
  margin-top: 8px;
}
.history span {
  overflow-wrap: anywhere;
}
.event-bindings .detail {
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}
.history .detail {
  flex-basis: 100%;
}
.event-bindings label {
  font-weight: 500;
}
</style>
