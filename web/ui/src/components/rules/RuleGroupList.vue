<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgIconButton } from "@/components/base";
import { ChevronRight, Close, Lock, Plus, Search, Warning } from "@/components/icons/lineIcons";
import { platformApi } from "@/api/platform";
import type { RuleGroup, RuleTest } from "@/api/types";
import { groupName } from "@/agent/allowRules";
import RuleEffectPill from "./RuleEffectPill.vue";

/**
 * The first page of the command rules (board 67 ①): the groups, mine first in
 * the order they decide — deny, ask, allow — then the presets of Never ask.
 * A row is the group's name, its effect, how many rules and what the first
 * one looks like; its switch; and the way in. The field on top tries a
 * command: the groups it matches get a bar in their effect's colour and say
 * which rule matched, the others step back, and a line says what happens.
 */
const props = defineProps<{
  agentId: string;
  groups: RuleGroup[];
  allowAll: boolean | null;
  savingAll: boolean;
  allError: string;
  /** Switches being saved, by group id. */
  saving: Record<string, boolean>;
}>();
const command = defineModel<string>("command", { required: true });
const emit = defineEmits<{ open: [id: string]; create: []; toggle: [group: RuleGroup, enabled: boolean]; toggleAll: [enabled: boolean] }>();
const { t } = useI18n();

// A saved group is listed while it holds a rule, as the server lists it.
const mine = computed(() => props.groups.filter(g => g.kind === "custom" || g.kind === "saved" && g.rules.length > 0));
const presets = computed(() => props.groups.filter(g => g.kind === "preset"));

// Trying a command: asked of the server, which takes the line apart as the
// rules do, a quarter of a second after the typing stops.
const result = ref<RuleTest | null>(null);
const testError = ref("");
let timer: ReturnType<typeof setTimeout> | undefined;
let asked = 0;
let abort: AbortController | undefined;
async function test(text: string) {
  const ticket = ++asked;
  abort?.abort();
  if (!text.trim()) { result.value = null; testError.value = ""; return; }
  abort = new AbortController();
  try {
    const answer = await platformApi.assistant.testRules(props.agentId, { command: text }, abort.signal);
    if (ticket === asked) { result.value = answer; testError.value = ""; }
  } catch (error) {
    if (ticket === asked && (error as Error).name !== "AbortError") testError.value = t("allowRules.try.failed", { msg: (error as Error).message });
  }
}
watch([command, () => props.groups], () => {
  clearTimeout(timer);
  timer = setTimeout(() => void test(command.value), 250);
}, { immediate: true });
onBeforeUnmount(() => { clearTimeout(timer); abort?.abort(); });

const hits = computed(() => new Map((result.value?.groups ?? []).filter(g => g.matched).map(g => [g.id, g])));
const trying = computed(() => !!result.value && !!command.value.trim());

/** The words a rule is shown by: its pattern, or the command it keeps whole. */
function ruleText(groupId: string | undefined, ruleId: string | undefined): string {
  const rule = props.groups.find(g => g.id === groupId)?.rules.find(r => r.id === ruleId);
  return rule ? rule.pattern ?? rule.command ?? "" : "";
}
const verdictGroup = computed(() => props.groups.find(g => g.id === result.value?.verdict.group));
const presetNames = computed(() => (result.value?.verdict.presets ?? []).map(id => groupName({ id, kind: "preset" })).join(t("allowRules.pieces.sep")));

/** The first rule of a group of mine, as its row shows it. */
function firstRule(group: RuleGroup): string {
  const rule = group.rules[0];
  return rule ? rule.pattern ?? rule.command ?? "" : "";
}
function cardSaved(group: RuleGroup): boolean {
  return group.kind === "saved" && group.rules.every(r => r.source === "card");
}
function overruled(group: RuleGroup): boolean {
  return !props.allowAll && result.value?.verdict.effect === "deny" && group.effect !== "deny" && hits.value.has(group.id);
}
function rowClass(group: RuleGroup) {
  return { off: !group.enabled, hit: trying.value && hits.value.has(group.id), miss: trying.value && !hits.value.has(group.id) };
}
</script>

<template>
  <div class="rule-list">
    <section v-if="allowAll !== null" class="allow-all" :class="{ on: allowAll }" aria-labelledby="allow-all-title">
      <div class="head">
        <Warning class="risk" aria-hidden="true" />
        <h3 id="allow-all-title">{{ t("allowRules.allCommands.title") }}</h3>
        <span class="gap" />
        <span class="note" role="status">{{ t(savingAll ? "allowRules.allCommands.saving" : allowAll ? "allowRules.allCommands.on" : "allowRules.list.off") }}</span>
        <el-switch data-testid="allow-all-commands" :model-value="allowAll" :loading="savingAll"
          :aria-label="t('allowRules.allCommands.title')" aria-describedby="allow-all-scope allow-all-risk"
          @change="(value: boolean | string | number) => emit('toggleAll', value === true)" />
      </div>
      <p id="allow-all-scope" class="intro">{{ t("allowRules.allCommands.scope") }}</p>
      <p id="allow-all-risk" class="note">{{ t("allowRules.allCommands.risk") }}</p>
      <p v-if="allError" class="note failed" role="alert">{{ allError }}</p>
    </section>
    <p class="intro">{{ t(allowAll ? "allowRules.allCommands.preview" : "allowRules.intro") }}</p>
    <label class="try">
      <Search class="try-icon" aria-hidden="true" />
      <input v-model="command" class="try-input" type="text" spellcheck="false" autocomplete="off" autocapitalize="off"
        :placeholder="t('allowRules.try.placeholder')" :aria-label="t('allowRules.try.label')" data-testid="rule-try" />
      <PgIconButton v-if="command" class="try-clear" :size="28" :label="t('allowRules.try.clear')" @click="command = ''"><Close /></PgIconButton>
    </label>
    <p v-if="testError" class="note failed" role="alert">{{ testError }}</p>
    <div v-else-if="trying && result" class="verdict" role="status" data-testid="rule-verdict">
      <p v-if="allowAll" class="line">
        <RuleEffectPill effect="allow" />
        <span>{{ t("allowRules.allCommands.verdict") }}</span>
      </p>
      <p v-else-if="result.verdict.effect" class="line">
        <RuleEffectPill :effect="result.verdict.effect" />
        <i18n-t :keypath="`allowRules.verdict.${result.verdict.effect}`" tag="span" scope="global">
          <template #group>{{ verdictGroup ? groupName(verdictGroup) : "" }}</template>
          <template #rule><code>{{ ruleText(result.verdict.group, result.verdict.rule) }}</code></template>
        </i18n-t>
      </p>
      <p v-else class="line"><span>{{ t("allowRules.verdict.none") }}</span></p>
      <p v-if="!allowAll && presetNames" class="line sub"><span>{{ t("allowRules.verdict.presets", { groups: presetNames }) }}</span></p>
    </div>

    <section class="section" aria-labelledby="rule-list-mine">
      <div class="head">
        <h3 id="rule-list-mine">{{ t("allowRules.list.mine") }}
          <span class="count">{{ trying ? t("allowRules.list.matched", { n: mine.filter(g => hits.has(g.id)).length, total: mine.length }) : mine.length || "" }}</span>
        </h3>
        <span class="gap" />
        <PgButton v-if="mine.length" variant="solid" size="sm" data-testid="rule-group-new" @click="emit('create')">
          <template #icon><Plus /></template>{{ t("allowRules.list.new") }}
        </PgButton>
      </div>
      <div v-if="!mine.length" class="empty">
        <p>{{ t("allowRules.list.empty") }}</p>
        <PgButton variant="solid" size="sm" data-testid="rule-group-new" @click="emit('create')">
          <template #icon><Plus /></template>{{ t("allowRules.list.new") }}
        </PgButton>
      </div>
      <ul v-else class="rows">
        <li v-for="group in mine" :key="group.id" class="row" :class="rowClass(group)" :data-effect="group.effect" :data-group-id="group.id" data-testid="rule-group">
          <button type="button" class="open" data-testid="rule-group-open" @click="emit('open', group.id)">
            <span class="name"><span class="txt">{{ groupName(group) }}</span><span v-if="!group.enabled" class="tag">{{ t("allowRules.list.off") }}</span></span>
            <span v-if="trying && hits.has(group.id)" class="meta hitline">
              <RuleEffectPill :effect="group.effect" />
              <i18n-t keypath="allowRules.list.hit" tag="span" scope="global" class="sum">
                <template #rule><code>{{ ruleText(group.id, hits.get(group.id)?.rule) }}</code></template>
              </i18n-t>
              <span v-if="overruled(group)" class="over">· {{ t("allowRules.list.overruled") }}</span>
            </span>
            <span v-else class="meta">
              <RuleEffectPill :effect="group.effect" />
              <span>{{ t("allowRules.list.rules", { n: group.rules.length }, group.rules.length) }}</span>
              <span v-if="cardSaved(group)" class="sum">· {{ t("allowRules.list.fromCard") }}</span>
              <span v-else-if="group.rules.length" class="sum"><code>{{ firstRule(group) }}</code><span v-if="group.rules.length > 1" class="more">{{ t("allowRules.list.more") }}</span></span>
            </span>
          </button>
          <el-switch :model-value="group.enabled" :disabled="saving[group.id]" :aria-label="t('allowRules.list.toggle', { name: groupName(group) })"
            @change="(value: boolean | string | number) => emit('toggle', group, value === true)" />
          <span class="chev" aria-hidden="true" @click="emit('open', group.id)"><ChevronRight /></span>
        </li>
      </ul>
    </section>

    <section class="section" aria-labelledby="rule-list-presets">
      <div class="head">
        <h3 id="rule-list-presets">{{ t(allowAll ? "allowRules.allCommands.presets" : "allowRules.autoChecks.title") }}</h3>
        <span class="tag"><Lock class="tag-icon" aria-hidden="true" />{{ t("allowRules.list.presetsTag") }}</span>
      </div>
      <p v-if="!allowAll" class="note">{{ t("allowRules.list.presetsIntro") }}</p>
      <ul class="rows">
        <li v-for="group in presets" :key="group.id" class="row" :class="rowClass(group)" data-effect="confirm" :data-group-id="group.id" data-testid="rule-group">
          <button type="button" class="open" data-testid="rule-group-open" @click="emit('open', group.id)">
            <span class="name"><span class="txt">{{ groupName(group) }}</span><span v-if="!group.enabled" class="tag">{{ t("allowRules.list.off") }}</span></span>
            <span v-if="trying && hits.has(group.id)" class="meta hitline">
              <RuleEffectPill effect="confirm" />
              <i18n-t v-if="hits.get(group.id)?.rule" keypath="allowRules.list.hit" tag="span" scope="global" class="sum">
                <template #rule><code>{{ ruleText(group.id, hits.get(group.id)?.rule) }}</code></template>
              </i18n-t>
              <i18n-t v-else keypath="allowRules.list.hitBuiltin" tag="span" scope="global" class="sum">
                <template #part><code>{{ hits.get(group.id)?.builtin?.[0] ?? "" }}</code></template>
              </i18n-t>
              <span v-if="overruled(group)" class="over">· {{ t("allowRules.list.overruled") }}</span>
            </span>
            <span v-else class="meta">
              <span>{{ group.rules.length ? t("allowRules.list.builtinPlus", { n: group.rules.length }, group.rules.length) : t("allowRules.list.builtin") }}</span>
              <span class="sum">· {{ t(`allowRules.list.summary.${group.id}`) }}</span>
            </span>
          </button>
          <el-switch :model-value="group.enabled" :disabled="saving[group.id]" :aria-label="t(allowAll ? 'allowRules.list.toggle' : 'allowRules.autoChecks.toggle', { name: groupName(group) })"
            @change="(value: boolean | string | number) => emit('toggle', group, value === true)" />
          <span class="chev" aria-hidden="true" @click="emit('open', group.id)"><ChevronRight /></span>
        </li>
      </ul>
    </section>
  </div>
</template>

<style scoped>
.rule-list { display: grid; gap: 14px; min-width: 0; }
.intro { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.note { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.note.failed { color: var(--pg-danger-text); }
.allow-all {
  display: grid;
  gap: 6px;
  min-width: 0;
  padding: 10px 14px 14px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-lighter);
  overflow-wrap: anywhere;
}
.allow-all .head { flex-wrap: wrap; }
.allow-all .head h3 { min-width: 0; flex: 1 1 8rem; }
.allow-all .risk { width: 17px; height: 17px; color: var(--pg-warning-text); }
.allow-all.on {
  border-color: var(--pg-warning-text);
  background: color-mix(in srgb, var(--pg-warning-text) 7%, var(--el-bg-color));
}
.allow-all.on .note:not(.failed) { color: var(--pg-warning-text); }

.try { position: relative; display: block; }
.try-icon { position: absolute; left: 11px; top: 10px; width: 16px; height: 16px; color: var(--el-text-color-secondary); pointer-events: none; }
.try-input {
  box-sizing: border-box;
  width: 100%;
  height: 36px;
  padding: 0 38px 0 34px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-aux);
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.try-input::placeholder { color: var(--el-text-color-placeholder); font-family: inherit; }
.try-input:hover { border-color: var(--el-text-color-secondary); }
.try-input:focus-visible { outline: none; border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.try-clear { position: absolute; right: 4px; top: 4px; }

.verdict {
  display: grid;
  gap: 4px;
  padding: 10px 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-lighter);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  color: var(--el-text-color-regular);
}
.verdict .line { display: grid; grid-template-columns: auto minmax(0, 1fr); align-items: baseline; gap: 8px; margin: 0; overflow-wrap: anywhere; }
.verdict .line > span:only-child { grid-column: 1 / -1; }
.verdict .line.sub { color: var(--el-text-color-secondary); }

.section { display: grid; gap: 8px; min-width: 0; }
.head { display: flex; align-items: center; gap: 8px; min-height: 28px; }
.head h3 { display: flex; align-items: baseline; gap: 6px; margin: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.count { color: var(--el-text-color-secondary); font-weight: 400; font-variant-numeric: tabular-nums; }
.gap { flex: 1 1 auto; }
.tag {
  display: inline-flex;
  align-items: center;
  gap: 4px;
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
.tag-icon { width: 12px; height: 12px; }

.empty {
  display: grid;
  justify-items: start;
  gap: 10px;
  padding: 16px 14px;
  border: 1px dashed var(--el-border-color);
  border-radius: var(--pg-radius-card);
}
.empty p { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }

.rows { margin: 0; padding: 0; list-style: none; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); overflow: hidden; }
.row {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto 20px;
  align-items: center;
  column-gap: 10px;
  padding-right: 10px;
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
.row + .row { border-top: 1px solid var(--el-border-color-extra-light); }
.row:hover { background: var(--el-fill-color-lighter); }
.open {
  display: grid;
  gap: 3px;
  min-width: 0;
  min-height: 56px;
  padding: 10px 0 10px 14px;
  border: 0;
  background: none;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.open:focus-visible { outline: none; box-shadow: inset 0 0 0 2px var(--el-color-primary); border-radius: var(--pg-radius-card); }
.name { display: flex; align-items: center; gap: 8px; min-width: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 500; }
.txt { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.meta { display: flex; align-items: center; gap: 8px; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; overflow: hidden; }
.sum { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.meta code { font-family: var(--pg-mono); font-size: var(--pg-font-note); color: var(--el-text-color-regular); }
.more { margin-left: 6px; }
.verdict code { font-family: var(--pg-mono); font-size: var(--pg-font-note); color: var(--el-text-color-primary); }
.hitline { color: var(--el-text-color-regular); }
.over { color: var(--el-text-color-secondary); }
.chev { display: flex; color: var(--el-text-color-secondary); cursor: pointer; }
.chev :deep(svg) { width: 16px; height: 16px; }
.row.off .txt, .row.off .meta { opacity: .6; }
/* Trying a command: what matched gets a bar in its effect colour, the rest steps back. */
.row.hit::before { content: ""; position: absolute; left: 0; top: 8px; bottom: 8px; width: 3px; border-radius: 0 2px 2px 0; background: var(--el-text-color-secondary); }
.row.hit[data-effect="deny"]::before { background: var(--pg-danger-text); }
.row.hit[data-effect="ask"]::before { background: var(--pg-warning-text); }
.row.hit[data-effect="allow"]::before { background: var(--pg-success-text); }
.row.miss .open { opacity: .45; }
@media (prefers-reduced-motion: reduce) { .row { transition: none; } }
</style>
