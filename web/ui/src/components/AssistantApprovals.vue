<script setup lang="ts">
import { PgIconButton } from "@/components/base";
import { computed, provide, ref } from "vue";
import { useI18n } from "vue-i18n";
import type { SessionInfo } from "@/api/types";
import { approvalUiKey } from "@/agent/approvalState";
import { useAssistantApprovals } from "@/agent/assistantApprovals";
import { useAssistantStatus } from "@/agent/assistantStatus";
import { sessionDisplayTitle } from "@/agent/assistantMode";
import ApprovalBar from "./ApprovalBar.vue";
import UserInputBar from "./UserInputBar.vue";
import { ChevronLeft, ChevronRight } from "@/components/icons/lineIcons";

// Worker approvals and questions, shown above the input of the Router
// conversation (docs/assistant-mode-p0.md). It shares the assistant status poll
// with the mode switch and the work panel; answers go to the Worker that asked.
//
// It is the conversation's own confirmation card with one more line
// (ui-details 28): which session asks, the way into that session, and — when
// several sessions wait at once — the pager at the right. The line and the
// card are one surface, so the card inside is drawn without its own.
const props = defineProps<{ agentId: string; enabled: boolean; currentSession: string | null; currentBusy?: boolean; sessions?: SessionInfo[]; peekSession?: string | null }>();
const emit = defineEmits<{ open: [sessionId: string] }>();
const { t } = useI18n();
// In the assistant conversation, idle polls run at the open-panel pace.
let routerOpen = () => false;
const status = useAssistantStatus(() => props, () => routerOpen());
const { inRouter, waiting, selected, index, move, ui, questionPending, questionErrors, decide, clock, answer } = useAssistantApprovals(status, () => props);
routerOpen = () => inRouter.value;
provide(approvalUiKey, ui);
// Named after the session that asks, as the user knows it.
const sessionTitle = computed(() => {
  const item = selected.value?.item;
  if (!item) return "";
  return sessionDisplayTitle(props.sessions?.find(session => session.id === item.worker_session_id)?.title ?? "") || item.title;
});

// The card's buttons carry the ↵ and Esc keycaps, as the conversation's own
// card does, so the keys answer it from the empty composer here too
// (useComposerKeys): the card on show, one at a time. A question has no such
// keys; it is answered in its own fields.
const bar = ref<InstanceType<typeof ApprovalBar> | null>(null);
defineExpose({
  /** One of the card's two keyboard answers; false when there is no card to answer. */
  answer: (key: "Enter" | "Escape") => bar.value?.answer(key) ?? false,
  /** Focus onto the card's primary answer (Shift+Tab from the composer). */
  focus: () => bar.value?.focus() ?? false,
  /** Whether the card on show is a risky one: Enter declines it. */
  get risky() { return !!bar.value?.risky; },
  /** How many confirmations the session on show waits for. */
  get gates() { return bar.value ? selected.value?.gates.length ?? 0 : 0; },
});
</script>

<template>
  <section v-if="selected" class="assistant-approvals" role="region" :aria-label="t('assistantMode.approvals')" data-testid="assistant-approvals" :data-work-id="selected.item.id">
    <header class="aw-source">
      <span class="aw-from">{{ t('assistantMode.fromSession') }}</span>
      <span class="aw-title">{{ sessionTitle }}</span>
      <button type="button" class="aw-open pg-tap" data-testid="assistant-approvals-open" @click="emit('open', selected.item.worker_session_id)">{{ t('assistantMode.openSession') }}</button>
      <span class="aw-spacer" />
      <nav v-if="waiting.length > 1" class="aw-pager" :aria-label="t('assistantMode.approvals')">
        <PgIconButton :label="t('assistantMode.previousWork')" :size="28" @click="move(-1)">
          <ChevronLeft width="16" height="16" />
        </PgIconButton>
        <span class="aw-position" aria-live="polite">{{ index + 1 }} / {{ waiting.length }}</span>
        <PgIconButton :label="t('assistantMode.nextWork')" :size="28" @click="move(1)">
          <ChevronRight width="16" height="16" />
        </PgIconButton>
      </nav>
    </header>
    <UserInputBar v-if="selected.questions.length" :key="`q:${selected.item.worker_session_id}`"
      :requests="selected.questions" :pending="questionPending" :errors="questionErrors" @answer="answer" @skip="answer" />
    <ApprovalBar v-if="selected.gates.length" ref="bar" :key="`g:${selected.item.worker_session_id}`" :gates="selected.gates"
      @decide="decide" @freeze="id => clock(id, true)" @thaw="id => clock(id, false)" />
  </section>
</template>

<style scoped>
/* One surface for the source line and the card: the composer's plane, as the
   conversation's own confirmation card sits on. Short of room it gives up
   height inside the card, never the line that says who asks. */
.assistant-approvals { flex: 0 1 auto; display: flex; flex-direction: column; min-height: 0; max-height: min(52dvh, 480px); overflow: hidden; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-bubble); background: var(--el-bg-color); box-shadow: var(--el-box-shadow-light); }
.aw-source { flex: none; display: flex; align-items: center; gap: 8px; min-height: 28px; padding: 14px 14px 0 16px; font-size: var(--pg-font-note); line-height: 1.125rem; color: var(--el-text-color-secondary); }
.aw-from { flex: none; white-space: nowrap; }
.aw-title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-regular); font-weight: 500; }
/* A quiet way in, not a call to act: the accent is kept for what is running. */
.aw-open { flex: none; min-height: 24px; padding: 0 4px; border: 0; background: none; color: var(--el-text-color-regular); font: inherit; cursor: pointer; white-space: nowrap; text-decoration: underline; text-decoration-color: var(--el-border-color); text-underline-offset: 3px; transition: color var(--pg-dur-fast) var(--pg-ease), text-decoration-color var(--pg-dur-fast) var(--pg-ease); }
.aw-open:hover { color: var(--el-text-color-primary); text-decoration-color: currentColor; }
.aw-open:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: 2px; }
.aw-spacer { flex: 1; }
.aw-pager { flex: none; display: flex; align-items: center; gap: 2px; font-variant-numeric: tabular-nums; white-space: nowrap; }
.aw-position { min-width: 36px; text-align: center; }
/* The card inside is the same card, without a second frame. */
.assistant-approvals > :deep(.approval-bar), .assistant-approvals > :deep(.user-input-bar) { flex: 0 1 auto; min-height: 0; }
.assistant-approvals :deep(.gate), .assistant-approvals > :deep(.user-input-bar) { border: 0; border-radius: 0; box-shadow: none; background: transparent; animation: none; }
.assistant-approvals :deep(.gate) { padding-top: 10px; }
</style>
