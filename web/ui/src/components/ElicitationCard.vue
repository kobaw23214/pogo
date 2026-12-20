<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onDeactivated, onMounted, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { McpInputField, PendingUserInput } from "@/api/types";
import { announce } from "@/a11y/announce";
import { checkElicitDraft, collectElicitAnswers, initialElicitDraft, linkFacts, type ElicitDraft, type ElicitProblem, type LinkWarning } from "@/agent/elicitForm";
import PgButton from "./base/PgButton.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";

/**
 * An MCP server asking the person something in the middle of a call
 * (web/mcp_elicit.go), on the question card: a form to fill in, or a link to
 * open and come back from. UserInputBar draws this in its place when the
 * request is a server's.
 *
 * What it must make plain (MCP 2026-07-28, client/elicitation): which server
 * asks; that the person can refuse ("Decline") or put it aside ("Cancel",
 * Escape outside a field); for a form, everything on one card, to read over
 * and change before sending, and that the values go to the server alone; for
 * a link, the whole address with its domain drawn heavier and what about it
 * deserves a second look, opened only by the person's own click, in a tab
 * Pogo cannot see into. The server's words are shown as text: nothing in them
 * is a link.
 *
 * Focus is the question card's rule (board 45): the card does not take focus
 * when it comes up, it is said once to a screen reader, and focus() — the
 * composer's Shift+Tab — puts focus on its heading.
 */
const props = defineProps<{
  request: PendingUserInput;
  pending?: boolean;
  error?: string;
  /** How a host other than the composer says it comes up (a group chat). */
  voice?: (question: string) => string;
}>();
const emit = defineEmits<{ answer: [answers: Record<string, string[]>]; decline: []; skip: [] }>();
const { t } = useI18n();
const uid = useId();

const source = computed(() => props.request.source!);
const isDsh = computed(() => source.value.kind === "dsh");
const isLink = computed(() => !isDsh.value && source.value.mode === "url");
const fields = computed<McpInputField[]>(() => props.request.fields ?? []);
const validDsh = computed(() => source.value.mode === "form" && fields.value.every(f => f.kind === "text" && f.format === "password"));
const title = computed(() => t(isDsh.value ? "mcpElicit.dshTitle" : isLink.value ? "mcpElicit.titleLink" : "mcpElicit.titleForm", { server: source.value.server }));
const fromLine = computed(() => isDsh.value ? t("mcpElicit.dshHint") : source.value.host ? t("mcpElicit.fromHost", { host: source.value.host }) : t("mcpElicit.from"));
const facts = computed(() => linkFacts(props.request.url ?? "", source.value.host));
const formId = computed(() => `${uid}-form`);

const draft = ref<ElicitDraft>({});
const problems = ref<Record<string, ElicitProblem>>({});
const summary = ref("");
const opened = ref(false);
const heading = ref<HTMLElement | null>(null);
// DSH credentials live only in unbound password controls. Never seed a
// default, mirror keystrokes to Vue state or hand them to the composer.
const secrets = ref<HTMLElement | null>(null);
function clearSecrets() {
  secrets.value?.querySelectorAll("input").forEach(input => { input.value = ""; });
}
onDeactivated(clearSecrets);
onBeforeUnmount(() => {
  clearSecrets();
  if (typeof window !== "undefined") window.removeEventListener("pagehide", clearSecrets);
});

watch([() => props.request.request_id, () => props.request.revision], () => {
  clearSecrets();
  draft.value = isDsh.value ? {} : initialElicitDraft(fields.value);
  problems.value = {};
  summary.value = "";
  opened.value = false;
}, { immediate: true });

onMounted(() => {
  if (isDsh.value) {
    if (typeof window !== "undefined") window.addEventListener("pagehide", clearSecrets);
    return;
  }
  const message = source.value.message || title.value;
  if (props.voice) announce(props.voice(message), { now: true });
  else if (isLink.value) announce(t("mcpElicit.voiceLink", { server: source.value.server, host: facts.value.host, message }), { now: true });
  else announce(t("mcpElicit.voiceForm", { server: source.value.server, message }), { now: true });
});

function focus(): boolean {
  nextTick(() => heading.value?.focus({ preventScroll: true }));
  return true;
}
defineExpose({ focus });

const fieldId = (f: McpInputField) => `${uid}-${f.name}`;
const errorId = (f: McpInputField) => `${uid}-${f.name}-error`;
const descId = (f: McpInputField) => `${uid}-${f.name}-desc`;
function describedBy(f: McpInputField): string | undefined {
  const ids = [f.description ? descId(f) : "", problems.value[f.name] ? errorId(f) : ""].filter(Boolean);
  return ids.length ? ids.join(" ") : undefined;
}
function problemText(p: ElicitProblem): string {
  return t(`mcpElicit.${p.key}`, { n: p.n ?? 0 });
}

/** A form's fields as controls. Up to six choices are rows; more are a list to pick from. */
const ROWS = 6;
function textType(f: McpInputField): string {
  switch (f.format) {
    case "email": return "email";
    case "uri": return "url";
    case "date": return "date";
    case "date-time": return "datetime-local";
  }
  return "text";
}
const multiline = (f: McpInputField) => f.kind === "text" && !f.format && (f.max_length ?? 0) > 200;

function textValue(f: McpInputField): string {
  const v = draft.value[f.name];
  return typeof v === "string" ? v : "";
}
function setText(f: McpInputField, value: string) {
  draft.value = { ...draft.value, [f.name]: value };
  if (problems.value[f.name]) clearProblem(f);
}
function picked(f: McpInputField): string[] {
  const v = draft.value[f.name];
  return Array.isArray(v) ? v : [];
}
function toggle(f: McpInputField, value: string) {
  const now = picked(f);
  draft.value = { ...draft.value, [f.name]: now.includes(value) ? now.filter(v => v !== value) : [...now, value] };
  if (problems.value[f.name]) clearProblem(f);
}
function clearProblem(f: McpInputField) {
  const { [f.name]: _gone, ...rest } = problems.value;
  problems.value = rest;
  if (!Object.keys(rest).length) summary.value = "";
}
const yesNo = computed(() => [{ value: "true", label: t("mcpElicit.yes") }, { value: "false", label: t("mcpElicit.no") }]);

function submit() {
  if (props.pending || (isDsh.value && !validDsh.value)) return;
  const inputs = secrets.value?.querySelectorAll("input");
  const values = isDsh.value
    ? Object.fromEntries(fields.value.map((f, i) => [f.name, inputs?.[i]?.value ?? ""]))
    : draft.value;
  const found = checkElicitDraft(fields.value, values);
  problems.value = found;
  const names = Object.keys(found);
  if (names.length) {
    summary.value = t("mcpElicit.errSummary", { n: names.length }, names.length);
    // Focus goes to the first field to fix; the summary is said once.
    const first = fields.value.find(f => found[f.name]);
    if (first && typeof document !== "undefined") nextTick(() => document.getElementById(fieldId(first))?.focus());
    return;
  }
  summary.value = "";
  const answers = collectElicitAnswers(fields.value, values);
  clearSecrets();
  emit("answer", answers);
}
function openLink() {
  if (!props.request.url) return;
  // Opened by the person's own click, in a tab with no way back to this page
  // and nothing of it sent along.
  window.open(props.request.url, "_blank", "noopener,noreferrer");
  opened.value = true;
}
function done() {
  if (props.pending || !opened.value) return;
  emit("answer", {});
}
function decline() {
  clearSecrets();
  if (!props.pending) emit("decline");
}
function cancel() {
  clearSecrets();
  if (!props.pending) emit("skip");
}
const WARNINGS: Record<LinkWarning, string> = { punycode: "warnPunycode", ip: "warnIp", http: "warnHttp", otherHost: "warnOtherHost" };
function warningText(w: LinkWarning): string {
  return t(`mcpElicit.${WARNINGS[w]}`, { host: source.value.host?.replace(/:\d+$/, "") ?? "" });
}

/** Escape puts the request aside, except inside a field; ⌘/Ctrl+Enter sends. */
function onKeydown(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing) return;
  const target = event.target as HTMLElement | null;
  const inField = !!target && ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName) && (target as HTMLInputElement).type !== "radio" && (target as HTMLInputElement).type !== "checkbox";
  if (event.key === "Escape" && !inField) {
    event.preventDefault();
    cancel();
    return;
  }
  if (!isDsh.value && event.key === "Enter" && (event.metaKey || event.ctrlKey)) {
    event.preventDefault();
    if (isLink.value) done();
    else submit();
  }
}
</script>

<template>
  <section class="elicit-card" role="region" :aria-label="isDsh ? title : t('mcpElicit.region', { server: source.server })"
    :aria-busy="pending ? 'true' : undefined" :data-testid="isDsh ? 'dsh-confirm' : 'mcp-elicit'" :data-mode="source.mode" @keydown="onKeydown">
    <div class="elicit-heading">
      <span class="mark" aria-hidden="true"><BlockGlyph :name="isLink ? 'globe' : 'pencil'" /></span>
      <h3 ref="heading" class="title" tabindex="-1">{{ title }}</h3>
    </div>
    <p class="from">{{ fromLine }}</p>
    <div class="elicit-scroll">
      <p v-if="source.message" class="message" :class="{ changes: isDsh }">{{ source.message }}</p>

      <!-- The link: the whole address, the domain heavier, and what to look at twice. -->
      <div v-if="isLink" class="link-block">
        <span :id="`${uid}-link`" class="link-label">{{ t("mcpElicit.linkLabel") }}</span>
        <p class="link-url" :aria-labelledby="`${uid}-link`" data-testid="mcp-elicit-url"><span>{{ facts.before }}</span><strong>{{ facts.domain }}</strong><span>{{ facts.after }}</span></p>
        <ul v-if="facts.warnings.length" class="warnings" data-testid="mcp-elicit-warnings">
          <li v-for="w in facts.warnings" :key="w"><BlockGlyph name="warning" aria-hidden="true" /><span>{{ warningText(w) }}</span></li>
        </ul>
        <div class="link-actions">
          <PgButton data-testid="mcp-elicit-open" :disabled="pending" @click="openLink"><template #icon><BlockGlyph name="globe" /></template>{{ t("mcpElicit.open") }}</PgButton>
          <p v-if="!opened" :id="`${uid}-first`" class="hint">{{ t("mcpElicit.openFirst") }}</p>
        </div>
      </div>

      <!-- Saving a DSH change always takes an explicit button press, including
           changes with no fields. A password must never implicitly submit. -->
      <template v-else-if="isDsh">
        <p v-if="!validDsh" class="field-error" role="alert">{{ t("mcpElicit.dshInvalid") }}</p>
        <div v-else-if="fields.length" ref="secrets" class="fields" data-testid="dsh-secrets">
          <div v-for="f in fields" :key="f.name" class="field">
            <label :for="fieldId(f)" class="field-label">{{ f.title || f.name }}<span v-if="f.required" class="required">{{ t("mcpElicit.required") }}</span></label>
            <p v-if="f.description" :id="descId(f)" class="field-desc">{{ f.description }}</p>
            <input :id="fieldId(f)" class="control" type="password" autocomplete="new-password" autocapitalize="off" autocorrect="off" spellcheck="false"
              data-lpignore="true" data-1p-ignore :maxlength="f.max_length" :disabled="pending"
              :aria-required="f.required ? 'true' : undefined" :aria-invalid="problems[f.name] ? 'true' : undefined" :aria-describedby="describedBy(f)"
              @input.stop="clearProblem(f)" @keydown.stop @paste.stop @drop.stop />
            <p v-if="problems[f.name]" :id="errorId(f)" class="field-error">{{ problemText(problems[f.name]!) }}</p>
          </div>
          <p class="privacy">{{ t("mcpElicit.dshPrivacy") }}</p>
        </div>
      </template>

      <!-- The form: every field on the card at once, to read over before sending. -->
      <form v-else :id="formId" class="fields" novalidate data-testid="mcp-elicit-form" @submit.prevent="submit">
        <template v-for="f in fields" :key="f.name">
          <fieldset v-if="f.kind === 'boolean' || ((f.kind === 'choice' || f.kind === 'choices') && (f.options?.length ?? 0) <= ROWS) || f.kind === 'choices'"
            class="field" :class="{ invalid: !!problems[f.name] }" :aria-describedby="describedBy(f)" :aria-invalid="problems[f.name] ? 'true' : undefined" :disabled="pending">
            <legend class="field-label">{{ f.title }}<span v-if="f.required" class="required">{{ t("mcpElicit.required") }}</span></legend>
            <p v-if="f.description" :id="descId(f)" class="field-desc">{{ f.description }}</p>
            <div class="options" :class="{ multi: f.kind === 'choices' }" :role="f.kind === 'choices' ? 'group' : 'radiogroup'" :aria-required="f.required && f.kind !== 'choices' ? 'true' : undefined">
              <label v-for="(o, index) in (f.kind === 'boolean' ? yesNo : f.options ?? [])" :key="o.value" class="option"
                :class="{ selected: f.kind === 'choices' ? picked(f).includes(o.value) : textValue(f) === o.value }">
                <input :id="index === 0 ? fieldId(f) : `${fieldId(f)}-${index}`" :name="fieldId(f)" :type="f.kind === 'choices' ? 'checkbox' : 'radio'" :value="o.value"
                  :checked="f.kind === 'choices' ? picked(f).includes(o.value) : textValue(f) === o.value"
                  @change="f.kind === 'choices' ? toggle(f, o.value) : setText(f, o.value)" />
                <span class="choice-indicator" aria-hidden="true"><BlockGlyph v-if="f.kind === 'choices' && picked(f).includes(o.value)" name="check" /></span>
                <span class="option-label">{{ o.label }}</span>
              </label>
            </div>
            <p v-if="problems[f.name]" :id="errorId(f)" class="field-error">{{ problemText(problems[f.name]!) }}</p>
          </fieldset>
          <div v-else class="field" :class="{ invalid: !!problems[f.name] }">
            <label :for="fieldId(f)" class="field-label">{{ f.title }}<span v-if="f.required" class="required">{{ t("mcpElicit.required") }}</span></label>
            <p v-if="f.description" :id="descId(f)" class="field-desc">{{ f.description }}</p>
            <select v-if="f.kind === 'choice'" :id="fieldId(f)" class="control" :value="textValue(f)" :disabled="pending"
              :aria-required="f.required ? 'true' : undefined" :aria-invalid="problems[f.name] ? 'true' : undefined" :aria-describedby="describedBy(f)"
              @change="setText(f, ($event.target as HTMLSelectElement).value)">
              <option value="">{{ t("mcpElicit.choose") }}</option>
              <option v-for="o in f.options ?? []" :key="o.value" :value="o.value">{{ o.label }}</option>
            </select>
            <textarea v-else-if="multiline(f)" :id="fieldId(f)" class="control area" rows="3" :value="textValue(f)" :maxlength="f.max_length" :disabled="pending"
              :aria-required="f.required ? 'true' : undefined" :aria-invalid="problems[f.name] ? 'true' : undefined" :aria-describedby="describedBy(f)"
              @input="setText(f, ($event.target as HTMLTextAreaElement).value)" />
            <input v-else :id="fieldId(f)" class="control" :type="f.kind === 'number' || f.kind === 'integer' ? 'number' : textType(f)"
              :inputmode="f.kind === 'integer' ? 'numeric' : f.kind === 'number' ? 'decimal' : undefined"
              :step="f.kind === 'integer' ? 1 : f.kind === 'number' ? 'any' : undefined" :min="f.minimum" :max="f.maximum"
              :maxlength="f.kind === 'text' ? f.max_length : undefined" :value="textValue(f)" :disabled="pending" autocomplete="off"
              :aria-required="f.required ? 'true' : undefined" :aria-invalid="problems[f.name] ? 'true' : undefined" :aria-describedby="describedBy(f)"
              @input="setText(f, ($event.target as HTMLInputElement).value)" />
            <p v-if="problems[f.name]" :id="errorId(f)" class="field-error">{{ problemText(problems[f.name]!) }}</p>
          </div>
        </template>
      </form>
      <p v-if="!isLink && !isDsh" class="privacy">{{ t("mcpElicit.privacy") }}</p>
    </div>
    <p v-if="summary" class="summary" role="alert">{{ summary }}</p>
    <div class="elicit-footer">
      <button type="button" class="link" :data-testid="isDsh ? 'dsh-decline' : 'mcp-elicit-decline'" :disabled="pending" @click="decline">{{ t("mcpElicit.decline") }}</button>
      <button type="button" class="link" :data-testid="isDsh ? 'dsh-cancel' : 'mcp-elicit-cancel'" :disabled="pending" aria-keyshortcuts="Escape" @click="cancel">{{ t("mcpElicit.cancel") }}</button>
      <span class="spacer" />
      <PgButton v-if="isLink" variant="solid" data-testid="mcp-elicit-done" :loading="pending" :disabled="!opened"
        :aria-describedby="opened ? undefined : `${uid}-first`" @click="done">{{ t("mcpElicit.done") }}</PgButton>
      <PgButton v-else-if="isDsh" variant="solid" type="button" data-testid="dsh-save" :disabled="!validDsh" :loading="pending" @click="submit">
        {{ pending ? t("mcpElicit.submitting") : t("mcpElicit.dshSave") }}
      </PgButton>
      <PgButton v-else variant="solid" type="submit" :form="formId" data-testid="mcp-elicit-submit" :loading="pending" aria-keyshortcuts="Control+Enter Meta+Enter">
        {{ pending ? t("mcpElicit.submitting") : t("mcpElicit.submit") }}
      </PgButton>
    </div>
    <p v-if="error" class="request-error" role="alert">{{ error }}</p>
  </section>
</template>

<style scoped lang="scss">
/* The question card's frame (board 16), so a server's request reads as one of the same kind. */
.elicit-card {
  flex: 0 0 auto;
  display: flex;
  flex-direction: column;
  min-height: 0;
  max-height: min(64dvh, 560px);
  overflow: hidden;
  padding: 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--pg-shadow-float);
  color: var(--el-text-color-primary);
}
.elicit-heading { display: flex; align-items: center; gap: 10px; min-height: 24px; }
.mark { display: grid; place-items: center; flex: none; width: 24px; height: 24px; border-radius: var(--pg-radius-tag); background: var(--pg-float-fill-strong); color: var(--el-text-color-regular); font-size: var(--pg-font-ui); }
.title { margin: 0; font-size: var(--pg-font-ui); font-weight: 600; line-height: var(--pg-line-ui); overflow-wrap: anywhere; outline: none; }
.from { margin: 2px 0 0 34px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }

.elicit-scroll { min-height: 0; margin: 12px -4px 0; padding: 0 4px; overflow-x: hidden; overflow-y: auto; overscroll-behavior: contain; }
.message { margin: 0 0 12px; font-size: var(--pg-font-body); line-height: 1.5rem; white-space: pre-wrap; overflow-wrap: anywhere; }
.message.changes { padding: 12px; border-radius: var(--pg-radius-control); background: var(--pg-float-fill); }

.fields { display: grid; gap: 14px; }
.field { min-width: 0; margin: 0; padding: 0; border: 0; }
.field-label { display: flex; align-items: baseline; flex-wrap: wrap; gap: 0 8px; margin-bottom: 6px; padding: 0; font-size: var(--pg-font-ui); font-weight: 500; line-height: var(--pg-line-ui); overflow-wrap: anywhere; }
.required { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-weight: 400; line-height: var(--pg-line-note); }
.field-desc { margin: -2px 0 6px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); white-space: pre-wrap; overflow-wrap: anywhere; }
.control { box-sizing: border-box; width: 100%; min-height: 36px; padding: 6px 10px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: var(--el-text-color-primary); font: inherit; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); transition: border-color var(--pg-transition), box-shadow var(--pg-transition); }
.control:hover:not(:disabled) { border-color: var(--el-border-color-hover); }
.control:focus { outline: none; border-color: var(--el-color-primary); box-shadow: var(--pg-ring); }
.control.area { min-height: 72px; resize: vertical; }
.invalid .control, .control[aria-invalid="true"] { border-color: var(--pg-danger-text); }
.field-error { margin: 6px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }

/* Rows of 40 for a few choices, drawn as the question card draws its options. */
.options { display: grid; gap: 4px; }
.option { position: relative; display: flex; align-items: center; gap: 10px; min-width: 0; min-height: 40px; padding: 8px 10px; border-radius: var(--pg-radius-control); cursor: pointer; transition: background-color var(--pg-transition); }
.option:hover { background: var(--pg-float-fill); transition-duration: 0s; }
.option.selected { background: var(--pg-float-fill); }
.option.selected:hover { background: var(--pg-float-fill-strong); }
.option:focus-within { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.option input { position: absolute; width: 1px; height: 1px; opacity: 0; pointer-events: none; }
.option-label { flex: 1 1 auto; min-width: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); overflow-wrap: anywhere; }
.choice-indicator { position: relative; display: grid; place-items: center; flex: none; width: 16px; height: 16px; border: 1.5px solid var(--pg-control-edge); border-radius: 50%; background: var(--el-bg-color); color: var(--pg-on-solid); font-size: 0.75rem; }
.multi .choice-indicator { border-radius: 4px; }
.selected .choice-indicator { border: 5px solid var(--pg-solid); }
.multi .selected .choice-indicator { border: 0; background: var(--pg-solid); }

.link-block { display: grid; gap: 8px; }
.link-label { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.link-url { margin: 0; padding: 8px 10px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-control); background: var(--pg-float-fill); font-family: var(--pg-mono); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; word-break: break-all; }
.link-url span { color: var(--el-text-color-secondary); }
.link-url strong { color: var(--el-text-color-primary); font-weight: 700; }
.warnings { display: grid; gap: 4px; margin: 0; padding: 0; list-style: none; }
.warnings li { display: flex; align-items: baseline; gap: 6px; color: var(--pg-warning-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.link-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 12px; }
.hint { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }

.privacy { margin: 12px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.summary, .request-error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.elicit-footer { display: flex; align-items: center; gap: 8px; margin-top: 12px; }
.spacer { flex: 1 1 auto; }
.link { height: 32px; padding: 0 4px; border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); cursor: pointer; }
.link:hover:not(:disabled) { color: var(--el-text-color-primary); }
.link:disabled { opacity: .55; cursor: wait; }
@media (max-width: 560px) { .option { min-height: 44px; } .control { min-height: 40px; } }
</style>
