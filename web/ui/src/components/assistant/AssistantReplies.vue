<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { AssistantWorkItem, AssistantWorkReport } from "@/api/platform";
import type { WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import type { SessionInfo } from "@/api/types";
import { sessionDisplayTitle } from "@/agent/assistantMode";
import { formatMoment, formatRelativeShort } from "@/agent/timeText";
import { useAssistantStatus } from "@/agent/assistantStatus";
import AssistantReport from "./AssistantReport.vue";
import { replyOnCard } from "./workCards";

// Replies of the sessions the assistant handed work to, shown where they
// arrived in the assistant conversation (docs/assistant-mode-p0.md): the
// replies between `from` and `to`. The host records them and does not wake the
// assistant for them. A reply that did wake it (the run did not complete, or
// it asks the user to decide) reads as the assistant's own turn instead.
//
// A reply whose handing-over card is on screen shows on that card
// (ui-details 28: one card per piece of work), so it is left out here. What
// remains are the replies to work handed over in a stretch of the
// conversation that is not loaded.
const props = defineProps<{ agentId: string; enabled: boolean; sessions?: SessionInfo[]; from?: number; to?: number; previewScope?: (sessionId: string) => WorkspaceFileScope | null }>();
const emit = defineEmits<{ open: [sessionId: string] }>();
const { t, locale } = useI18n();
const status = useAssistantStatus(() => props);

interface Reply { key: string; workId: string; sessionId: string; session: string; at: number; report: AssistantWorkReport }

const replies = computed<Reply[]>(() => {
  const out: Reply[] = [];
  // Archived items too: an earlier stretch of the conversation shows their
  // replies once the status has fetched them.
  for (const item of status.history.value) {
    const reports = item.reports?.length ? item.reports : item.last_report ? [item.last_report] : [];
    for (const report of reports) {
      if (report.status === "blocked" || report.status === "needs_user") continue;
      const at = Date.parse(report.at);
      if (!Number.isFinite(at) || (props.from !== undefined && at < props.from) || (props.to !== undefined && at >= props.to)) continue;
      if (replyOnCard(props.agentId, item.id, at)) continue;
      out.push({ key: `${item.id}:${report.run_id ?? report.at}`, workId: item.id, sessionId: item.worker_session_id, session: sessionName(item), at, report });
    }
  }
  return out.sort((a, b) => a.at - b.at);
});

function sessionName(item: AssistantWorkItem): string {
  const title = sessionDisplayTitle(props.sessions?.find(session => session.id === item.worker_session_id)?.title ?? "") || item.title;
  return t("assistantMode.sessionName", { name: title || t("assistantMode.untitled") });
}
// The product's one way of writing a time (agent/timeText.ts).
const when = (at: number) => formatRelativeShort(at, Date.now(), locale.value);
const fileName = (path: string) => path.split("/").pop() || path;
</script>

<template>
  <div v-if="replies.length" class="assistant-replies" data-testid="assistant-replies">
    <div v-for="reply in replies" :key="reply.key" class="awr" :data-work-id="reply.workId" :data-session-id="reply.sessionId">
      <div class="awr-head">
        <span class="awr-dir" aria-hidden="true">←</span>
        <span class="awr-session">{{ reply.session }}</span>
        <span class="awr-verb">{{ t("assistantMode.replied") }}</span>
        <time class="awr-time" :datetime="new Date(reply.at).toISOString()" v-tip="formatMoment(reply.at, locale)">{{ when(reply.at) }}</time>
        <span class="awr-spacer" />
        <button type="button" class="awr-open" @click="emit('open', reply.sessionId)">{{ t("assistantMode.openSession") }}</button>
      </div>
      <AssistantReport v-slot="{ files }" class="awr-summary" :report="reply.report" :agent-id="agentId"
        :worker-session="reply.sessionId" :sessions="sessions" :preview-scope="enabled ? previewScope : undefined">
        <div v-if="files.length" class="awr-files">
          <span v-for="file in files.slice(0, 4)" :key="file" class="awr-file" v-tip="file">{{ fileName(file) }}</span>
          <span v-if="files.length > 4" class="awr-more">{{ t("assistantMode.moreFiles", { n: files.length - 4 }) }}</span>
        </div>
      </AssistantReport>
    </div>
  </div>
</template>

<style scoped>
.assistant-replies{display:flex;flex-direction:column;gap:8px;margin:10px 0 2px}
.awr{display:flex;flex-direction:column;gap:5px;max-width:560px;padding:9px 13px;border:1px solid var(--el-border-color-lighter);border-radius:var(--pg-radius-card);background:var(--el-fill-color-light);font-size:0.8125rem}
.awr-head{display:flex;align-items:center;gap:7px;flex-wrap:wrap;font-size:var(--pg-font-aux)}
.awr-dir{font-weight:700;color:var(--pg-accent-text)}
.awr-session{font-weight:600;color:var(--el-text-color-primary);min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;max-width:320px}
.awr-verb{color:var(--el-text-color-regular)}
.awr-time{color:var(--el-text-color-secondary)}
.awr-spacer{flex:1}
.awr-open{padding:0;border:0;background:none;color:var(--pg-accent-text);font:inherit;cursor:pointer}
.awr-open:hover{text-decoration:underline}
.awr-files{display:flex;gap:6px;flex-wrap:wrap}
.awr-file,.awr-more{font-family:var(--el-font-family-mono,ui-monospace,monospace);font-size:var(--pg-font-note);padding:1px 7px;border-radius:var(--pg-radius-tag);background:var(--el-fill-color);color:var(--el-text-color-secondary)}
.awr-more{font-family:inherit}
button:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px}
</style>
