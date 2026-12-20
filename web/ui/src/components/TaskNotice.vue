<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { ArrowUpRight } from "@/components/icons/lineIcons";
import AnswerText from "./AnswerText.vue";
import Chevron from "./Chevron.vue";
import { NoRepairScope } from "./blocks/blockRepair";
import HostNotice from "./HostNotice.vue";
import ServiceTroubleNotice from "./ServiceTroubleNotice.vue";
import { childSessionId, parseTaskNotification, taskNotificationEnvelopes, type TaskNotice } from "@/agent/timeline";
import type { OpenSheetRequest } from "./dockSheets";
import { navigateStudio } from "@/api/platform";
import { superWorkPath } from "@/api/superAssistant";

/**
 * A background subagent's completion, as a card rather than a bubble.
 *
 * The notification is a harness-written user-role message (the one legal
 * injection point), and it used to render as the raw envelope — Status:,
 * Full transcript:, Tokens: and all — which read as noise next to real
 * conversation. The envelope is for the model; this card is for the person:
 * one status line, the outcome folded behind it, and the metadata that
 * answers "which task, what did it cost, where is the detail" without
 * opening anything. Status is icon + text + colour together, never colour
 * alone.
 */
const props = defineProps<{
  /** The full user-role notification text, envelope and all. */
  text: string;
}>();

const emit = defineEmits<{
  /** "查看过程": open the child transcript as a dock tab. */
  "open-sheet": [OpenSheetRequest];
}>();

const { t } = useI18n();

// One card per notice: the host sends notices that arrive together as one
// message (a work item's runs that ended while the assistant was busy).
const cards = computed(() => taskNotificationEnvelopes(props.text).map(text => ({ text, notice: parseTaskNotification(text) })));
const opened = ref(new Set<number>());
function toggle(index: number) {
  const next = new Set(opened.value);
  if (next.has(index)) next.delete(index);
  else next.add(index);
  opened.value = next;
}

function title(value: TaskNotice): string {
  if (value.kind === "shell") return `${t("backgroundShell.label")} · ${t(`backgroundShell.state_${value.status}`)}`;
  if (value.kind === "work") return t(value.workStatus === "needs_user" ? "taskNotice.workNeedsUser" : value.workStatus === "blocked" ? "taskNotice.workBlocked" : "taskNotice.workDone");
  return t(value.failed ? "taskNotice.failed" : "taskNotice.completed");
}
function mark(value: TaskNotice): string {
  if (value.kind === "work" && value.workStatus === "needs_user") return "?";
  return value.failed ? "✕" : "✓";
}

function viewProcess(value: TaskNotice) {
  const transcriptId = childSessionId(value.transcript);
  if (!transcriptId) return;
  emit("open-sheet", { childSession: transcriptId, label: value.brief, ...(value.agentId ? { agentId: value.agentId } : {}) });
}

// Work the account's own assistant handed off ran in the user's conversation
// with that Agent: the card leads there.
function openWork(value: TaskNotice) {
  if (value.workAgentId && value.workSession) void navigateStudio(superWorkPath(value.workAgentId, value.workSession));
}

// Token counts are orientation, not billing: compact thousands, the same way
// the usage meter prints them.
function compact(n: number): string {
  return n >= 1000 ? `${(n / 1000).toFixed(1)}K` : String(n);
}
</script>

<template>
  <template v-for="(card, index) in cards" :key="index">
    <!-- A notice this card cannot read (a late answer to an optional question,
         a malformed envelope) is still shown, as one line with its text behind
         "technical details": the words are the model's, and hiding the notice
         altogether would look like a lost one. -->
    <HostNotice v-if="!card.notice" :text="card.text" />
    <!-- A standing service ran into trouble, and its Agent was asked to look
         into it: what happened, when, and where to look, always in sight. -->
    <ServiceTroubleNotice v-else-if="card.notice.kind === 'service' && card.notice.service" :trouble="card.notice.service" />
    <div v-else class="tn" :class="{ failed: card.notice.failed, open: opened.has(index), ask: card.notice.workStatus === 'needs_user' }"
      :data-notice-kind="card.notice.kind || 'task'">
      <button class="head" :aria-expanded="opened.has(index)" @click="toggle(index)">
        <span class="st" :class="{ bad: card.notice.failed, ask: card.notice.workStatus === 'needs_user' }" aria-hidden="true">{{ mark(card.notice) }}</span>
        <span class="ttl">{{ title(card.notice) }}</span>
        <span class="brief">{{ card.notice.brief }}</span>
        <span v-if="card.notice.workAgent" class="meta work-agent" data-testid="notice-work-agent">{{ t("superAssistant.by", { agent: card.notice.workAgent }) }}</span>
        <span v-if="card.notice.turns !== undefined" class="meta">{{ t("taskNotice.turns", { n: card.notice.turns }) }}</span>
        <Chevron class="chev" :open="opened.has(index)" />
      </button>
      <div v-if="opened.has(index)" class="body">
        <div v-if="card.notice.error" class="err">{{ card.notice.error }}</div>
        <template v-if="card.notice.kind === 'shell'">
          <pre v-if="card.notice.command" class="shell-command">$ {{ card.notice.command }}</pre>
          <p v-if="card.notice.workdir" class="shell-workdir">{{ card.notice.workdir }}</p>
          <pre v-if="card.notice.result !== undefined" class="shell-output">{{ card.notice.result || t('backgroundShell.noOutput') }}</pre>
        </template>
        <!-- A work item's summary comes as a JSON string, decoded here: the
             conversation holds it escaped, where the server would not find a
             block of it to write again, so a chart or a diagram in it that
             does not draw is mended here only. A subagent's result is the
             notice's own lines, as the conversation holds them. -->
        <NoRepairScope v-else-if="!card.notice.error && card.notice.result && card.notice.kind === 'work'">
          <AnswerText :source="card.notice.result" />
        </NoRepairScope>
        <AnswerText v-else-if="!card.notice.error && card.notice.result" :source="card.notice.result" />
        <div class="foot">
          <span v-if="card.notice.kind === 'shell'" class="shell-id">{{ card.notice.id }}</span>
          <span v-if="card.notice.kind === 'shell' && typeof card.notice.exitCode === 'number'" class="tok">{{ t('cite.exitCode', { code: card.notice.exitCode }) }}</span>
          <span v-if="card.notice.mode" class="chip">{{ card.notice.mode }}</span>
          <span v-if="card.notice.inputTok !== undefined" class="tok">
            {{ compact(card.notice.inputTok) }}↑ / {{ compact(card.notice.outTok ?? 0) }}↓
          </span>
          <button v-if="card.notice.workSession" class="view" data-testid="notice-open-work" @click.stop="openWork(card.notice)">
            {{ t("superAssistant.open") }}
            <el-icon><ArrowUpRight /></el-icon>
          </button>
          <button v-if="childSessionId(card.notice.transcript)" class="view" @click.stop="viewProcess(card.notice)">
            {{ t("taskNotice.viewProcess") }}
            <el-icon><ArrowUpRight /></el-icon>
          </button>
        </div>
      </div>
    </div>
  </template>
</template>

<style scoped lang="scss">
/* A system lane, not a bubble: full width, quiet border, nothing about it may
   read as a message someone typed. */
.tn {
  align-self: stretch;
  border: 1px solid var(--el-border-color-lighter);
  border-left: 2px solid var(--el-color-success);
  border-radius: var(--pg-radius-control);
  margin: 4px 0;
  font-size: 0.75rem;
  background: var(--el-bg-color);

  &.failed {
    border-left-color: var(--el-color-danger);
  }

  &.ask {
    border-left-color: var(--el-color-warning);
  }
}

.head {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  border: 0;
  background: transparent;
  padding: 7px 10px;
  font: inherit;
  color: inherit;
  cursor: pointer;
  text-align: left;

  &:hover {
    background: var(--el-fill-color-light);
  }
}

.st {
  flex: 0 0 auto;
  font-size: var(--pg-font-note);
  color: var(--pg-success-text);

  &.bad {
    color: var(--pg-danger-text);
  }

  &.ask {
    color: var(--pg-warning-text);
  }
}

.ttl {
  flex: 0 0 auto;
  font-weight: 600;
  color: var(--el-text-color-primary);
}

.brief {
  flex: 1 1 0;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--el-text-color-secondary);
}

.meta {
  flex: 0 0 auto;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-variant-numeric: tabular-nums;
}

.chev {
  flex: 0 0 auto;
  color: var(--el-text-color-secondary);
}

.body {
  padding: 0 10px 8px 30px;
}

.err {
  color: var(--pg-danger-text);
  white-space: pre-wrap;
  margin-bottom: 6px;
}

.foot {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-top: 6px;
  padding-top: 6px;
  border-top: 1px dashed var(--el-border-color-extra-light);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  flex-wrap: wrap;
}

.shell-command, .shell-output { white-space: pre-wrap; overflow-wrap: anywhere; font: var(--pg-font-note)/1.6 var(--pg-mono); }
.shell-command { margin: 5px 0; }
.shell-workdir, .shell-id { font-size: var(--pg-font-note); color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.shell-workdir { margin: 3px 0 7px; }
.shell-output { max-height: 300px; overflow: auto; padding: 8px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); margin: 5px 0; }

.chip {
  padding: 0 5px;
  border-radius: 3px;
  background: var(--el-fill-color);
}

.tok {
  font-variant-numeric: tabular-nums;
}

.view {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 0;
  background: transparent;
  padding: 2px 6px;
  border-radius: var(--pg-radius-tag);
  font: inherit;
  color: var(--pg-accent-text);
  cursor: pointer;

  &:hover {
    background: color-mix(in srgb, var(--el-color-primary) 10%, transparent);
  }
}
</style>
