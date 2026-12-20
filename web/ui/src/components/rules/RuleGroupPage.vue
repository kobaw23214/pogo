<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgIconButton, confirmAction, toast, vTip } from "@/components/base";
import BlockGlyph from "@/components/blocks/BlockGlyph.vue";
import { Edit, Lock, Plus, Shield, Warning } from "@/components/icons/lineIcons";
import { platformApi } from "@/api/platform";
import type { GroupRule, RuleGroup, RuleGroupRead, RuleProblem } from "@/api/types";
import { groupName, problemOf, problemText, SAVED_GROUPS } from "@/agent/allowRules";
import { formatRelativeTime } from "@/agent/timeText";
import RuleEffectPill from "./RuleEffectPill.vue";
import RulePieces from "./RulePieces.vue";

/**
 * One rule group (board 67 ②): what it does and its switch; for a preset, its
 * built-in check; its rules, each a pattern (or a card's whole command) with
 * where it came from and a way to delete it — a preset's are locked; a form
 * that adds a rule, with a command to try against the group and the rule
 * being written, piece by piece; renaming and deleting the group.
 */
const props = defineProps<{
  agentId: string;
  group: RuleGroup;
  allowAll: boolean;
  /** The switch is being saved. */
  saving: boolean;
  /** A rule to light, just saved. */
  fresh?: string;
  /** Put the cursor in the pattern field: the group was just made. */
  focusPattern?: boolean;
}>();
const command = defineModel<string>("command", { required: true });
const pattern = defineModel<string>("pattern", { required: true });
const note = defineModel<string>("note", { required: true });
const emit = defineEmits<{
  toggle: [enabled: boolean];
  changed: [group: RuleGroup];
  reload: [];
  deleted: [name: string];
  how: [];
  create: [];
}>();
const { t, locale } = useI18n();
const uid = useId();

const preset = computed(() => props.group.kind === "preset");
const saved = computed(() => props.group.kind === "saved");
const name = computed(() => groupName(props.group));
const stateText = computed(() => preset.value && !props.allowAll
  ? t(props.group.enabled ? "allowRules.autoChecks.enabled" : "allowRules.autoChecks.disabled")
  : t(props.group.enabled ? "allowRules.group.on" : "allowRules.group.off"));
const savedEffect = computed(() => SAVED_GROUPS[props.group.id]);

/** What a rule is shown by: its pattern, or the whole command a card kept. */
const ruleText = (rule: GroupRule) => rule.pattern ?? rule.command ?? "";
const ruleTexts = computed(() => Object.fromEntries(props.group.rules.map(rule => [rule.id, ruleText(rule)])));
function ruleNote(rule: GroupRule): string {
  if (rule.kind === "exact") return rule.workdir ? t("allowRules.group.exactNoteDir", { dir: rule.workdir }) : t("allowRules.group.exactNote");
  if (rule.source === "preset") return t(`allowRules.presetRules.${rule.id}`);
  if (rule.note) return rule.note;
  return rule.prefix?.length ? t("allowRules.prefix", { prefix: rule.prefix.join(" ") }) : "";
}
function ruleWhen(rule: GroupRule): string {
  if (!rule.created_at) return "";
  const time = formatRelativeTime(rule.created_at, Date.now(), locale.value);
  return rule.source === "card" ? t("allowRules.group.fromCard", { time }) : t("allowRules.group.added", { time });
}

// A rule just saved lights up, then fades.
const lit = ref(props.fresh ?? "");
let litTimer: ReturnType<typeof setTimeout> | undefined;
function light(id: string) {
  lit.value = id;
  clearTimeout(litTimer);
  litTimer = setTimeout(() => { lit.value = ""; }, 1600);
}

// Trying a command against the group and the rule being written.
const read = ref<RuleGroupRead | null>(null);
const draftProblem = ref<RuleProblem | null>(null);
const testError = ref("");
let testTimer: ReturnType<typeof setTimeout> | undefined;
let asked = 0;
let abort: AbortController | undefined;
async function test() {
  const ticket = ++asked;
  abort?.abort();
  const text = command.value.trim(), draft = preset.value ? "" : pattern.value;
  if (!text && !draft.trim()) { read.value = null; draftProblem.value = null; testError.value = ""; return; }
  abort = new AbortController();
  try {
    const answer = await platformApi.assistant.testRules(props.agentId, { command: text, group: props.group.id, pattern: draft }, abort.signal);
    if (ticket !== asked) return;
    read.value = text ? answer.detail ?? null : null;
    draftProblem.value = answer.draft && answer.draft.code !== "rule_empty" ? answer.draft : null;
    testError.value = "";
  } catch (error) {
    if (ticket === asked && (error as Error).name !== "AbortError") testError.value = t("allowRules.pieces.failed", { msg: (error as Error).message });
  }
}
watch([command, pattern, () => props.group.rules], () => {
  clearTimeout(testTimer);
  testTimer = setTimeout(() => void test(), 300);
}, { immediate: true });
const hitRules = computed(() => new Set((read.value?.pieces ?? []).map(piece => piece.rule).filter(Boolean)));

// Adding a rule.
const adding = ref(false);
const addProblem = ref<RuleProblem | null>(null);
const problem = computed(() => addProblem.value ?? (pattern.value.trim() ? draftProblem.value : null));
const patternEl = ref<HTMLInputElement | null>(null);
watch(pattern, () => { addProblem.value = null; });
async function add() {
  if (adding.value) return;
  if (!pattern.value.trim()) {
    addProblem.value = { code: "rule_empty", message: "" };
    patternEl.value?.focus();
    return;
  }
  adding.value = true;
  try {
    const rule = await platformApi.assistant.addGroupRule(props.agentId, props.group.id, pattern.value, note.value);
    const rules = props.group.rules.some(r => r.id === rule.id) ? props.group.rules : [...props.group.rules, rule];
    emit("changed", { ...props.group, rules });
    toast(t("allowRules.add.added", { rule: rule.pattern ?? "" }), { tone: "success" });
    pattern.value = "";
    note.value = "";
    await nextTick();
    light(rule.id);
    patternEl.value?.focus();
  } catch (error) {
    addProblem.value = problemOf(error);
    patternEl.value?.focus();
  } finally {
    adding.value = false;
  }
}

// Deleting a rule: at once, with a way back on the notice.
const rulesEl = ref<HTMLElement | null>(null);
const root = ref<HTMLElement | null>(null);
const removing = ref<Record<string, boolean>>({});
const removeError = ref("");
async function remove(rule: GroupRule) {
  if (removing.value[rule.id]) return;
  removing.value = { ...removing.value, [rule.id]: true };
  removeError.value = "";
  try {
    await platformApi.assistant.deleteApprovalRule(props.agentId, rule.id).catch((error: { status?: number }) => {
      if (error?.status !== 404) throw error;
    });
    // Focus moves first, to the next row's delete (else the one before, else
    // the pattern field), and only then does the row go: a focused element
    // taken out of the dialog would leave focus to the dialog's trap.
    const buttons = Array.from(rulesEl.value?.querySelectorAll<HTMLElement>('[data-testid="rule-remove"]') ?? []);
    const at = buttons.findIndex(button => button.closest("[data-rule-id]")?.getAttribute("data-rule-id") === rule.id);
    (buttons[at + 1] ?? buttons[at - 1] ?? patternEl.value)?.focus();
    emit("changed", { ...props.group, rules: props.group.rules.filter(r => r.id !== rule.id) });
    toast(t("allowRules.group.removed", { rule: ruleText(rule) }), { action: { label: t("allowRules.group.undo"), run: () => void restore(rule) } });
  } catch (error) {
    removeError.value = t("allowRules.group.removeFailed", { msg: (error as Error).message });
  } finally {
    const { [rule.id]: _done, ...rest } = removing.value;
    removing.value = rest;
  }
}
/** Undo: the rule saved again, the way it was saved the first time. */
async function restore(rule: GroupRule) {
  try {
    if (rule.kind === "regex" && !rule.prefix) {
      await platformApi.assistant.addGroupRule(props.agentId, props.group.id, rule.pattern ?? "", rule.note ?? "");
    } else {
      const effect = savedEffect.value === "allow" ? "" : savedEffect.value;
      await platformApi.assistant.addApprovalRule(props.agentId, rule.kind === "exact"
        ? { kind: "exact", command: rule.command, workdir: rule.workdir, effect }
        : { kind: "prefix", prefix: rule.prefix, effect });
    }
    emit("reload");
  } catch (error) {
    toast(problemText(problemOf(error)), { tone: "error" });
  }
}

// Renaming.
const renaming = ref(false);
const nameDraft = ref("");
const renameProblem = ref("");
const renameEl = ref<HTMLInputElement | null>(null);
async function startRename() {
  nameDraft.value = props.group.name ?? "";
  renameProblem.value = "";
  renaming.value = true;
  await nextTick();
  renameEl.value?.focus();
  renameEl.value?.select();
}
async function rename() {
  try {
    const group = await platformApi.assistant.updateRuleGroup(props.agentId, props.group.id, { name: nameDraft.value });
    emit("changed", { ...group, rules: props.group.rules });
    renaming.value = false;
    toast(t("allowRules.group.renamed", { name: groupName(group) }), { tone: "success" });
  } catch (error) {
    renameProblem.value = problemText(problemOf(error));
    renameEl.value?.focus();
  }
}

// Deleting the group.
async function removeGroup() {
  const n = props.group.rules.length;
  const ok = await confirmAction({
    title: t("allowRules.group.deleteTitle", { name: name.value }),
    body: t(saved.value ? "allowRules.group.deleteBodySaved" : "allowRules.group.deleteBody", { n }, n),
    confirm: t("allowRules.group.deleteOk"),
    cancel: t("allowRules.group.deleteCancel"),
    danger: true,
  });
  if (!ok) return;
  try {
    await platformApi.assistant.deleteRuleGroup(props.agentId, props.group.id).catch((error: { status?: number }) => {
      if (error?.status !== 404) throw error;
    });
    emit("deleted", name.value);
  } catch (error) {
    toast(t("allowRules.group.deleteFailed", { msg: (error as Error).message }), { tone: "error" });
  }
}

onMounted(async () => {
  if (props.fresh) light(props.fresh);
  await nextTick();
  if (props.focusPattern) patternEl.value?.focus();
  if (props.fresh) root.value?.querySelector(`[data-rule-id="${CSS.escape(props.fresh)}"]`)?.scrollIntoView({ block: "nearest" });
});
onBeforeUnmount(() => { clearTimeout(testTimer); clearTimeout(litTimer); abort?.abort(); });
</script>

<template>
  <div ref="root" class="rule-group" :data-group-id="group.id" :data-effect="group.effect" data-testid="rule-group-page">
    <div class="head">
      <p class="effect"><RuleEffectPill :effect="group.effect" /><span>{{ t(allowAll ? "allowRules.allCommands.preview" : `allowRules.effectNotes.${group.effect}`) }}</span></p>
      <div class="switch">
        <el-switch :model-value="group.enabled" :disabled="saving" :aria-label="preset && !allowAll ? t('allowRules.autoChecks.toggle', { name }) : t('allowRules.list.toggle', { name })"
          data-testid="rule-group-switch" @change="(value: boolean | string | number) => emit('toggle', value === true)" />
        <span>{{ stateText }}</span>
      </div>
    </div>
    <p v-if="savedEffect" class="note">{{ t(`allowRules.group.savedNote.${savedEffect}`) }}</p>
    <p v-if="preset" class="note">{{ t("allowRules.group.presetNote") }}</p>

    <div v-if="preset" class="builtin">
      <p class="builtin-head"><Shield class="icon" aria-hidden="true" />{{ t("allowRules.group.builtinTitle") }}<span class="tag">{{ t("allowRules.group.builtinTag") }}</span></p>
      <p>{{ t(`allowRules.group.builtin.${group.id}`) }}</p>
    </div>

    <section v-if="!preset || group.rules.length" class="section" :aria-labelledby="`${uid}-rules-title`">
      <div class="section-head">
        <h3 :id="`${uid}-rules-title`">{{ t("allowRules.group.rules") }} <span class="count">{{ group.rules.length }}</span></h3>
        <span v-if="group.effect !== 'allow'" class="note">{{ t("allowRules.group.anyPart") }}</span>
      </div>
      <p v-if="!group.rules.length" class="empty">{{ t("allowRules.group.empty") }}</p>
      <ul v-else ref="rulesEl" class="rules">
        <li v-for="rule in group.rules" :key="rule.id" class="rule" :class="{ fresh: lit === rule.id, hit: hitRules.has(rule.id) }" :data-rule-id="rule.id" :data-kind="rule.kind" data-testid="rule-row">
          <div class="main">
            <span class="pattern"><code>{{ ruleText(rule) }}</code><span v-if="rule.kind === 'exact'" class="tag">{{ t("allowRules.group.exactTag") }}</span></span>
            <span v-if="ruleNote(rule)" class="rule-note">{{ ruleNote(rule) }}</span>
          </div>
          <span class="when">{{ ruleWhen(rule) }}</span>
          <span class="act">
            <span v-if="rule.locked" v-tip="t('allowRules.group.locked')" class="lock" :aria-label="t('allowRules.group.locked')" role="img"><Lock /></span>
            <PgIconButton v-else :size="28" :label="t('allowRules.group.remove', { rule: ruleText(rule) })" :disabled="removing[rule.id]" data-testid="rule-remove" @click="remove(rule)">
              <BlockGlyph name="trash" />
            </PgIconButton>
          </span>
        </li>
      </ul>
      <p v-if="removeError" class="note failed" role="alert">{{ removeError }}</p>
    </section>

    <form v-if="!preset" class="add" :aria-labelledby="`${uid}-add`" novalidate @submit.prevent="add">
      <h3 :id="`${uid}-add`">{{ t("allowRules.add.title") }}</h3>
      <div class="field">
        <label :for="`${uid}-pattern`">{{ t("allowRules.add.pattern") }}</label>
        <input :id="`${uid}-pattern`" ref="patternEl" v-model="pattern" class="input mono" type="text" spellcheck="false" autocomplete="off" autocapitalize="off"
          :aria-invalid="problem ? true : undefined" :aria-describedby="problem ? `${uid}-problem ${uid}-hint` : `${uid}-hint`" data-testid="rule-pattern" />
        <p v-if="problem" :id="`${uid}-problem`" class="problem" role="alert" data-testid="rule-problem"><Warning class="icon" aria-hidden="true" /><span>{{ problemText(problem) }}</span></p>
        <p :id="`${uid}-hint`" class="hint">
          <i18n-t keypath="allowRules.add.patternHint" tag="span" scope="global">
            <template #start><code>^</code></template>
            <template #end><code>( |$)</code></template>
          </i18n-t>
          <template v-if="group.effect === 'allow' && problem?.code !== 'rule_anchor' && problem?.code !== 'rule_too_broad'">
            {{ " " }}<i18n-t keypath="allowRules.add.patternHintAllow" tag="span" scope="global"><template #example><code>^go (test|vet)( |$)</code></template></i18n-t>
          </template>
          {{ " " }}<button type="button" class="link" data-testid="rule-how" @click="emit('how')">{{ t("allowRules.add.how") }}</button>
        </p>
      </div>
      <div class="field">
        <label :for="`${uid}-note`">{{ t("allowRules.add.note") }} <span class="optional">{{ t("allowRules.add.optional") }}</span></label>
        <div class="field-row">
          <input :id="`${uid}-note`" v-model="note" class="input" type="text" maxlength="80" :placeholder="t('allowRules.add.notePlaceholder')" data-testid="rule-note" />
          <PgButton type="submit" variant="solid" :loading="adding" data-testid="rule-add">{{ adding ? t("allowRules.add.adding") : t("allowRules.add.submit") }}</PgButton>
        </div>
      </div>
      <div class="divider" />
      <div class="field">
        <label :for="`${uid}-try`">{{ t("allowRules.pieces.title") }}</label>
        <input :id="`${uid}-try`" v-model="command" class="input mono" type="text" spellcheck="false" autocomplete="off" autocapitalize="off"
          :placeholder="t('allowRules.pieces.placeholder')" data-testid="rule-group-try" />
      </div>
      <p v-if="testError" class="note failed" role="alert">{{ testError }}</p>
      <RulePieces v-else-if="read" :read="read" :rules="ruleTexts" :allow-all="allowAll" />
      <p v-if="read && group.effect === 'allow'" class="note">{{ t("allowRules.pieces.readOnly") }}</p>
    </form>

    <!-- A preset whose check reads the command; escalation and outside content are about the call and the conversation, not its text. -->
    <div v-else-if="group.rules.length" class="try-preset">
      <label :for="`${uid}-try`" class="label">{{ t("allowRules.pieces.title") }}</label>
      <input :id="`${uid}-try`" v-model="command" class="input mono" type="text" spellcheck="false" autocomplete="off" autocapitalize="off"
        :placeholder="t('allowRules.pieces.placeholder')" data-testid="rule-group-try" />
      <p v-if="testError" class="note failed" role="alert">{{ testError }}</p>
      <RulePieces v-else-if="read" :read="read" :rules="ruleTexts" :allow-all="allowAll" />
    </div>

    <div v-if="preset" class="foot spread">
      <span class="note">{{ t("allowRules.group.presetFoot") }}</span>
      <PgButton size="sm" data-testid="rule-group-new" @click="emit('create')"><template #icon><Plus /></template>{{ t("allowRules.list.new") }}</PgButton>
    </div>
    <form v-else-if="renaming" class="foot rename" novalidate @submit.prevent="rename">
      <label :for="`${uid}-name`" class="label">{{ t("allowRules.group.renameLabel") }}</label>
      <div class="field-row">
        <input :id="`${uid}-name`" ref="renameEl" v-model="nameDraft" class="input" type="text" maxlength="40" :placeholder="saved ? groupName({ id: group.id, kind: group.kind }) : ''"
          :aria-invalid="renameProblem ? true : undefined" data-testid="rule-group-name" @keydown.esc.stop.prevent="renaming = false" />
        <PgButton type="submit" variant="solid" size="sm">{{ t("allowRules.group.renameSave") }}</PgButton>
        <PgButton size="sm" @click="renaming = false">{{ t("allowRules.group.renameCancel") }}</PgButton>
      </div>
      <p v-if="renameProblem" class="problem" role="alert"><Warning class="icon" aria-hidden="true" /><span>{{ renameProblem }}</span></p>
      <p v-else-if="saved" class="hint">{{ t("allowRules.group.renameHint") }}</p>
    </form>
    <div v-else class="foot">
      <PgButton variant="text" size="sm" data-testid="rule-group-rename" @click="startRename"><template #icon><Edit /></template>{{ t("allowRules.group.rename") }}</PgButton>
      <PgButton variant="text" size="sm" danger data-testid="rule-group-delete" @click="removeGroup"><template #icon><BlockGlyph name="trash" /></template>{{ t("allowRules.group.delete") }}</PgButton>
    </div>
  </div>
</template>

<style scoped>
.rule-group { display: grid; gap: 14px; min-width: 0; }
.note { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.note.failed { color: var(--pg-danger-text); }
.head + .note { margin-top: -6px; }
.head { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 12px; align-items: start; }
.effect { display: flex; align-items: baseline; gap: 8px; margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.effect > :first-child { transform: translateY(-1px); }
.switch { display: grid; justify-items: end; gap: 2px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }

.builtin { display: grid; gap: 6px; padding: 12px 14px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); background: var(--el-fill-color-lighter); }
.builtin p { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.builtin .builtin-head { display: flex; align-items: center; gap: 8px; color: var(--el-text-color-primary); font-weight: 600; }
.builtin .icon { width: 16px; height: 16px; }
.tag {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-tag);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-weight: 400;
  white-space: nowrap;
}

.section { display: grid; gap: 8px; min-width: 0; }
.section-head { display: flex; align-items: baseline; gap: 10px; flex-wrap: wrap; }
.section-head h3, .add h3 { display: flex; align-items: baseline; gap: 6px; margin: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.count { color: var(--el-text-color-secondary); font-weight: 400; font-variant-numeric: tabular-nums; }
.empty { margin: 0; padding: 14px; border: 1px dashed var(--el-border-color); border-radius: var(--pg-radius-card); color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.rules { margin: 0; padding: 0; list-style: none; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); overflow: hidden; }
.rule {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto 28px;
  grid-template-areas: "main when act";
  align-items: center;
  column-gap: 12px;
  min-height: 44px;
  padding: 7px 8px 7px 14px;
  transition: background-color var(--pg-dur-slow) var(--pg-ease);
}
.rule + .rule { border-top: 1px solid var(--el-border-color-extra-light); }
.rule.fresh { background: var(--pg-accent-wash); }
.rule.hit::before { content: ""; position: absolute; left: 0; top: 8px; bottom: 8px; width: 3px; border-radius: 0 2px 2px 0; background: var(--el-text-color-secondary); }
.rule-group[data-effect="deny"] .rule.hit::before { background: var(--pg-danger-text); }
.rule-group[data-effect="ask"] .rule.hit::before { background: var(--pg-warning-text); }
.rule-group[data-effect="allow"] .rule.hit::before { background: var(--pg-success-text); }
.main { grid-area: main; display: grid; gap: 1px; min-width: 0; }
.pattern { display: flex; flex-wrap: wrap; align-items: baseline; gap: 2px 8px; min-width: 0; }
.pattern code { color: var(--el-text-color-primary); font-family: var(--pg-mono); font-size: var(--pg-font-code); line-height: var(--pg-line-code); overflow-wrap: anywhere; }
.rule-note { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.when { grid-area: when; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.act { grid-area: act; display: flex; justify-content: center; }
.lock { display: flex; color: var(--el-text-color-placeholder); }
.lock :deep(svg) { width: 14px; height: 14px; }

.add { display: grid; gap: 10px; padding: 14px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); min-width: 0; }
.field { display: grid; gap: 4px; min-width: 0; }
.field > label, .label { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.optional { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-weight: 400; }
.field-row { display: flex; align-items: center; gap: 8px; min-width: 0; }
.field-row .input { flex: 1 1 auto; }
.input {
  box-sizing: border-box;
  min-width: 0;
  width: 100%;
  height: 36px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.input.mono { font-family: var(--pg-mono); font-size: var(--pg-font-aux); }
.input::placeholder { color: var(--el-text-color-placeholder); font-family: var(--el-font-family, inherit); }
.input:hover { border-color: var(--el-text-color-secondary); }
.input:focus-visible { outline: none; border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.input[aria-invalid="true"] { border-color: var(--pg-danger-text); }
.hint { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.hint code { font-family: var(--pg-mono); color: var(--el-text-color-regular); }
.problem { display: flex; gap: 6px; align-items: flex-start; margin: 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.problem .icon { width: 14px; height: 14px; flex: none; margin-top: 2px; }
.link { padding: 0; border: 0; border-bottom: 1px solid var(--pg-accent-line); background: none; color: var(--pg-accent-text); font: inherit; cursor: pointer; }
.link:focus-visible { outline: none; box-shadow: var(--pg-ring); border-radius: 2px; }
.divider { height: 1px; margin: 2px 0; background: var(--el-border-color-extra-light); }
.try-preset { display: grid; gap: 8px; min-width: 0; }

.foot { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 8px; padding-top: 10px; border-top: 1px solid var(--el-border-color-lighter); }
.foot.spread { justify-content: space-between; }
.foot.rename { display: grid; gap: 6px; }

@media (max-width: 479px) {
  .head { grid-template-columns: minmax(0, 1fr); }
  .switch { display: flex; justify-content: flex-start; align-items: center; gap: 8px; }
  .rule { grid-template-columns: minmax(0, 1fr) 28px; grid-template-areas: "main act" "when act"; row-gap: 2px; }
  .when { justify-self: start; }
}
@media (prefers-reduced-motion: reduce) { .rule, .input { transition: none; } }
</style>
