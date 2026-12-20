<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgIconButton, toast } from "./base";
import { ChevronLeft, Lock } from "./icons/lineIcons";
import { platformApi } from "@/api/platform";
import type { RuleGroup } from "@/api/types";
import { allowRulesMounted, allowRulesOpen, allowRulesTarget, groupName, problemOf, problemText, type AllowRulesTarget } from "@/agent/allowRules";
import RuleGroupList from "./rules/RuleGroupList.vue";
import RuleGroupPage from "./rules/RuleGroupPage.vue";
import RuleGroupCreate from "./rules/RuleGroupCreate.vue";
import RuleHowTo from "./rules/RuleHowTo.vue";

/**
 * The command rules of one Agent, this account's (board 67): rule groups, each
 * a name, an effect and regular expressions (web/rule_groups.go). Two levels in
 * one dialog, as the background tasks' dialog has them: the list of groups,
 * and a group's page; besides those, a page that makes a group and one that
 * says how rules match. On a page below the list the header has Back and the
 * page's name, and Esc steps back instead of closing; back on the list, focus
 * returns to the row the page was opened from.
 *
 *   命令规则                                                    ×
 *   命令按规则组来判：拒绝优先，其次先问，最后看允许。…
 *   [🔍 试一条命令：看哪个规则组会管它                          ]
 *   我的规则组 3                                    [+ 新建规则组]
 *   ┌ 生产环境     [拒绝] 2 条规则 ^kubectl( .*)? delete( |$) 等  ◉ › ┐
 *   └ 以后都允许   [允许] 3 条规则 · 确认卡上存的                ◉ › ┘
 *   不用问时仍需确认 [🔒 预设]
 *   ┌ 高风险命令   内置识别 + 13 条规则 · 递归删除、强推…       ◉ › ┐
 */
const props = defineProps<{ agentId: string }>();
const { t } = useI18n();

type Page = { name: "list" } | { name: "group"; id: string } | { name: "new" } | { name: "how"; from?: string };
const page = ref<Page>({ name: "list" });
const groups = ref<RuleGroup[]>([]);
const state = ref<"loading" | "ready" | "failed">("loading");
const failure = ref("");
/** Switches being saved, by group id. */
const saving = ref<Record<string, boolean>>({});
// null means this server has not advertised the setting. Never infer its
// value from an empty list of groups, or from another Agent's permissions.
const allowAll = ref<boolean | null>(null);
const savingAll = ref(false);
const allError = ref("");
const writes = new Map<string, Promise<{ enabled: boolean }>>();
/** The command being tried, the same one on the list and a group's page. */
const command = ref("");
/** What is being written in each group's form, kept while its page is left. */
const drafts = ref<Record<string, { pattern: string; note: string }>>({});
const fresh = ref("");
const focusPattern = ref(false);
/** What just happened, said once (a live region, kept in the page while empty). */
const status = ref("");
const direction = ref<"forward" | "back">("forward");
/** The group whose row takes focus when the list comes back. */
let returnTo = "";
const body = ref<HTMLElement | null>(null);
const titleEl = ref<HTMLElement | null>(null);
const creator = ref<InstanceType<typeof RuleGroupCreate> | null>(null);
let request = 0;

onMounted(() => {
  allowRulesMounted.value++;
  document.addEventListener("keydown", onKey);
});
onBeforeUnmount(() => {
  request++;
  allowRulesMounted.value--;
  document.removeEventListener("keydown", onKey);
});

const current = computed(() => page.value.name === "group" ? groups.value.find(g => g.id === (page.value as { id: string }).id) : undefined);
const title = computed(() => {
  switch (page.value.name) {
    case "group": return current.value ? groupName(current.value) : t("allowRules.title");
    case "new": return t("allowRules.create.title");
    case "how": return t("allowRules.how.title");
    default: return t("allowRules.title");
  }
});

async function load(quiet = false) {
  const mine = ++request;
  const id = props.agentId;
  if (!quiet) state.value = "loading";
  try {
    // A close/reopen must not read a pre-write snapshot of this Agent.
    const pending = writes.get(id);
    if (pending) await pending.catch(() => undefined);
    if (mine !== request) return;
    const result = await platformApi.assistant.approvalRules(id);
    if (mine !== request) return;
    groups.value = result.groups ?? [];
    allowAll.value = typeof result.allow_all_commands === "boolean" ? result.allow_all_commands : null;
    state.value = "ready";
    return true;
  } catch (error) {
    if (mine !== request) return;
    failure.value = (error as Error).message;
    state.value = "failed";
  } finally {
    if (mine === request) savingAll.value = false;
  }
}

async function toggleAll(enabled: boolean) {
  const id = props.agentId;
  if (!allowRulesOpen.value || state.value !== "ready" || allowAll.value === null ||
      allowAll.value === enabled || savingAll.value || writes.has(id)) return;
  const mine = request;
  savingAll.value = true;
  allError.value = status.value = "";
  const write = platformApi.assistant.setAllowAllCommands(id, enabled);
  writes.set(id, write);
  try {
    const saved = await write;
    if (mine !== request) return;
    if (typeof saved?.enabled !== "boolean") throw new Error(t("allowRules.retry"));
    allowAll.value = saved.enabled;
  } catch (error) {
    if (mine !== request) return;
    // A lost response can still mean the server committed the change.
    allError.value = t("allowRules.list.switchFailed", { name: t("allowRules.allCommands.title"), msg: problemText(problemOf(error)) });
    await load(true);
  } finally {
    writes.delete(id);
    if (mine === request) savingAll.value = false;
  }
}

watch(() => [allowRulesOpen.value, props.agentId] as const, async ([open, id], previous) => {
  request++;
  allowAll.value = null;
  savingAll.value = false;
  allError.value = "";
  if (id !== previous?.[1]) {
    drafts.value = {};
    saving.value = {};
  }
  if (!open) return;
  const target = allowRulesTarget.value;
  allowRulesTarget.value = null;
  status.value = "";
  page.value = { name: "list" };
  command.value = target?.command ?? "";
  fresh.value = "";
  focusPattern.value = false;
  returnTo = "";
  if (await load() && target) openTarget(target);
}, { immediate: true });

/** Opens where a notice or a refused step asked: a group, by id or by its name. */
function openTarget(target: AllowRulesTarget) {
  const id = target.group ?? (target.groupName ? groups.value.find(g => groupName(g) === target.groupName)?.id : undefined);
  if (id && groups.value.some(g => g.id === id)) go({ name: "group", id }, { fresh: target.rule });
}

function go(next: Page, opts: { fresh?: string; focusPattern?: boolean } = {}) {
  direction.value = "forward";
  if (next.name === "group" && !drafts.value[next.id]) drafts.value = { ...drafts.value, [next.id]: { pattern: "", note: "" } };
  if (next.name === "group" && page.value.name === "list") returnTo = next.id;
  fresh.value = opts.fresh ?? "";
  focusPattern.value = !!opts.focusPattern;
  page.value = next;
}
function back() {
  direction.value = "back";
  fresh.value = "";
  focusPattern.value = false;
  const from = page.value;
  page.value = from.name === "how" && from.from && groups.value.some(g => g.id === from.from) ? { name: "group", id: from.from } : { name: "list" };
}

/** After a page came in: to its top, and focus where it belongs. */
async function arrived() {
  await nextTick();
  body.value?.scrollTo?.({ top: 0 });
  if (page.value.name === "list") {
    const row = returnTo ? body.value?.querySelector<HTMLElement>(`[data-group-id="${CSS.escape(returnTo)}"] [data-testid="rule-group-open"]`) : null;
    (row ?? titleEl.value)?.focus();
  } else if (page.value.name !== "new" && !focusPattern.value) {
    titleEl.value?.focus();
  }
}

// Esc steps back a page; on the list it is the dialog's own, which closes.
function onKey(event: KeyboardEvent) {
  if (event.key !== "Escape" || event.defaultPrevented || !allowRulesOpen.value || page.value.name === "list") return;
  const dialog = body.value?.closest(".el-dialog");
  if (!dialog || !(event.target instanceof Node) || !dialog.contains(event.target)) return;
  event.preventDefault();
  event.stopPropagation();
  back();
}

function replace(group: RuleGroup) {
  const i = groups.value.findIndex(g => g.id === group.id);
  groups.value = i >= 0 ? groups.value.map(g => g.id === group.id ? group : g) : [...groups.value, group];
}

async function toggle(group: RuleGroup, enabled: boolean) {
  if (saving.value[group.id]) return;
  const id = props.agentId;
  saving.value = { ...saving.value, [group.id]: true };
  status.value = "";
  try {
    const updated = await platformApi.assistant.updateRuleGroup(id, group.id, { enabled });
    if (id !== props.agentId) return;
    replace({ ...updated, rules: updated.rules ?? group.rules });
    const word = updated.kind === "preset" && !allowAll.value
      ? t(updated.enabled ? "allowRules.autoChecks.enabled" : "allowRules.autoChecks.disabled")
      : t(updated.enabled ? "allowRules.list.on" : "allowRules.list.off");
    status.value = t("allowRules.list.switched", { name: groupName(updated), state: word });
  } catch (error) {
    if (id !== props.agentId) return;
    toast(t("allowRules.list.switchFailed", { name: groupName(group), msg: problemText(problemOf(error)) }), { tone: "error" });
  } finally {
    if (id === props.agentId) {
      const { [group.id]: _done, ...rest } = saving.value;
      saving.value = rest;
    }
  }
}

async function created(group: RuleGroup) {
  toast(t("allowRules.create.created", { name: groupName(group) }), { tone: "success" });
  await load(true);
  if (!groups.value.some(g => g.id === group.id)) replace(group);
  returnTo = group.id;
  go({ name: "group", id: group.id }, { focusPattern: true });
}

function deleted(name: string) {
  const id = page.value.name === "group" ? page.value.id : "";
  groups.value = groups.value.filter(g => g.id !== id);
  returnTo = "";
  back();
  toast(t("allowRules.group.deleted", { name }), { tone: "success" });
}

const pageKey = computed(() => page.value.name === "group" ? `group:${page.value.id}` : page.value.name);
</script>

<template>
  <el-dialog v-model="allowRulesOpen" width="min(600px, calc(100vw - 32px))" append-to-body class="allow-rules-dialog"
    :close-on-press-escape="page.name === 'list'">
    <template #header="{ titleId, titleClass }">
      <div class="rules-head">
        <PgIconButton v-if="page.name !== 'list'" class="back" :size="28" :label="t('allowRules.back')" data-testid="rules-back" @click="back"><ChevronLeft /></PgIconButton>
        <span :id="titleId" ref="titleEl" :class="titleClass" class="rules-title" role="heading" aria-level="2" tabindex="-1">{{ title }}</span>
        <span v-if="current?.kind === 'preset'" class="preset-tag"><Lock class="icon" aria-hidden="true" />{{ t("allowRules.list.presetsTag") }}</span>
      </div>
    </template>
    <div ref="body" class="allow-rules" data-testid="allow-rules">
      <p v-if="state === 'loading'" class="note" role="status">{{ t("allowRules.loading") }}</p>
      <div v-else-if="state === 'failed'" class="note failed" role="alert">
        <span>{{ t("allowRules.loadFailed", { msg: failure }) }}</span>
        <PgButton size="sm" @click="load()">{{ t("allowRules.retry") }}</PgButton>
      </div>
      <Transition v-else :name="`rules-${direction}`" mode="out-in" @after-enter="arrived">
        <RuleGroupList v-if="page.name === 'list'" key="list" v-model:command="command" :agent-id="agentId" :groups="groups" :saving="saving"
          :allow-all="allowAll" :saving-all="savingAll" :all-error="allError" @toggle-all="toggleAll"
          @open="id => go({ name: 'group', id })" @create="go({ name: 'new' })" @toggle="toggle" />
        <RuleGroupPage v-else-if="page.name === 'group' && current && drafts[current.id]" :key="pageKey" v-model:command="command"
          v-model:pattern="drafts[current.id].pattern" v-model:note="drafts[current.id].note"
          :agent-id="agentId" :group="current" :saving="!!saving[current.id]" :fresh="fresh" :focus-pattern="focusPattern" :allow-all="allowAll === true"
          @toggle="enabled => toggle(current!, enabled)" @changed="replace" @reload="load(true)" @deleted="deleted"
          @how="go({ name: 'how', from: current!.id })" @create="go({ name: 'new' })" />
        <RuleGroupCreate v-else-if="page.name === 'new'" key="new" ref="creator" :agent-id="agentId" :allow-all="allowAll === true" @created="created" />
        <RuleHowTo v-else-if="page.name === 'how'" key="how" />
        <p v-else key="gone" class="note">{{ t("allowRules.group.gone") }}</p>
      </Transition>
      <p class="note status" role="status" data-testid="rule-status">{{ status }}</p>
    </div>
    <template #footer>
      <template v-if="page.name === 'new'">
        <PgButton @click="back">{{ t("allowRules.create.cancel") }}</PgButton>
        <PgButton variant="solid" :loading="creator?.creating" data-testid="rule-group-create-submit" @click="creator?.submit()">
          {{ creator?.creating ? t("allowRules.create.creating") : t("allowRules.create.submit") }}
        </PgButton>
      </template>
      <PgButton v-else @click="allowRulesOpen = false">{{ t("allowRules.close") }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped lang="scss">
.allow-rules { display: grid; gap: 12px; min-width: 0; max-height: calc(100dvh - 180px); overflow-y: auto; overflow-x: hidden; overscroll-behavior: contain; }
.note { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.note.failed { display: flex; align-items: center; gap: 12px; color: var(--pg-danger-text); }
/* Kept in the page while it has nothing to say, so that what it says is read out; then it takes no room. */
.note.status:empty { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }

.rules-head { display: flex; align-items: center; gap: 6px; min-width: 0; min-height: 28px; }
.rules-head .back { margin-left: -6px; color: var(--el-text-color-secondary); }
.rules-title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rules-title:focus-visible { outline: none; }
.preset-tag {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  height: 20px;
  padding: 0 6px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-tag);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.preset-tag .icon { width: 12px; height: 12px; }

/* A page comes in from the side it is on: a deeper one from the right, the list back from the left. */
.rules-forward-enter-active, .rules-back-enter-active { transition: opacity var(--pg-dur-mid) var(--pg-ease), transform var(--pg-dur-mid) var(--pg-ease); }
.rules-forward-leave-active, .rules-back-leave-active { transition: opacity var(--pg-dur-fast) var(--pg-ease); }
.rules-forward-enter-from { opacity: 0; transform: translateX(12px); }
.rules-back-enter-from { opacity: 0; transform: translateX(-12px); }
.rules-forward-leave-to, .rules-back-leave-to { opacity: 0; }
@media (prefers-reduced-motion: reduce) {
  .rules-forward-enter-active, .rules-back-enter-active, .rules-forward-leave-active, .rules-back-leave-active { transition: none; }
  .rules-forward-enter-from, .rules-back-enter-from { transform: none; }
}
</style>
