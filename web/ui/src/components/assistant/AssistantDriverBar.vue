<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { platformApi, type AssistantWorkItem } from "@/api/platform";
import { useAssistantStatus } from "@/agent/assistantStatus";
import { Sparkles } from "@/components/icons/lineIcons";

// Who follows a session the assistant handed work to, and the assistant's
// follow-ups waiting there (step three of docs/assistant-mode-p0.md). Shown in
// the session itself and in its peek panel only, never in the session list:
// the sessions stay alike. Once the user writes in the session, it is theirs;
// a follow-up from the assistant then waits here until they deliver or discard
// it, or hand the session back.
//
// peek: in the panel beside the assistant conversation (ui-details 28). The
// sentence under its input already says who takes over when, so the line
// "the assistant follows this session" is left out there. What the session
// waits on the user for needs no line either: the conversation above shows
// it, with the confirmation itself.
const props = defineProps<{ agentId: string; enabled: boolean; sessionId: string | null; compact?: boolean; peek?: boolean }>();
const { t } = useI18n();
const status = useAssistantStatus(() => props);
const busy = ref("");
const failed = ref(false);

/** The newest item in this session that is still going or has follow-ups waiting. */
const item = computed<AssistantWorkItem | null>(() => {
  if (!props.sessionId) return null;
  return status.items.value.find(entry => entry.worker_session_id === props.sessionId &&
    (!!entry.queued_followups?.length || ["running", "waiting_human", "idle", "queued"].includes(entry.state))) ?? null;
});
const driver = computed(() => item.value?.driver ?? null);
/** Who follows, when it is worth a line: always in the session itself; in the
 * peek only once it is the user. */
const driverShown = computed(() => driver.value && (!props.peek || driver.value === "user") ? driver.value : null);
const waiting = computed(() => item.value?.queued_followups ?? []);
const kind = (value: string) => ["addition", "revision", "retraction", "question"].includes(value) ? t(`assistantMode.followup_${value}`) : "";

async function act(body: { action: "deliver" | "discard"; id: string } | { action: "hand_back" }) {
  const current = item.value;
  if (!current || busy.value) return;
  busy.value = "id" in body ? `${body.action}:${body.id}` : body.action;
  failed.value = false;
  try {
    await platformApi.assistant.work(props.agentId, current.id, body);
    await status.refresh();
  } catch {
    failed.value = true;
  } finally {
    busy.value = "";
  }
}
</script>

<template>
  <section v-if="item && (driverShown || waiting.length)" class="assistant-driver" :class="{ compact, peek }" data-testid="assistant-driver" :data-work-id="item.id" :data-driver="driver || undefined">
    <div v-if="driverShown" class="ad-line">
      <span class="ad-mark" aria-hidden="true"><Sparkles width="14" height="14" /></span>
      <span v-if="driver === 'assistant'">{{ t("assistantMode.driverAssistant") }}</span>
      <span v-else><b>{{ t("assistantMode.driverUser") }}</b></span>
      <span class="ad-grow" />
      <button v-if="driver === 'user'" type="button" class="ad-btn" :disabled="!!busy" @click="act({ action: 'hand_back' })">{{ t("assistantMode.handBack") }}</button>
    </div>
    <div v-for="q in waiting" :key="q.id" class="ad-queued" :data-followup-id="q.id">
      <span class="ad-q-label">{{ t("assistantMode.queuedFollowup") }}<template v-if="kind(q.kind)"> · {{ kind(q.kind) }}</template></span>
      <span class="ad-q-text" v-tip="q.message">{{ q.message }}</span>
      <span class="ad-q-actions">
        <button type="button" class="ad-btn primary" :disabled="!!busy" @click="act({ action: 'deliver', id: q.id })">{{ t("assistantMode.deliver") }}</button>
        <button type="button" class="ad-btn" :disabled="!!busy" @click="act({ action: 'discard', id: q.id })">{{ t("assistantMode.discard") }}</button>
      </span>
    </div>
    <p v-if="failed" class="ad-failed" role="alert">{{ t("assistantMode.driverActionFailed") }}</p>
  </section>
</template>

<style scoped>
.assistant-driver{display:flex;flex-direction:column;gap:6px;margin:0 0 8px;padding:7px 10px;border:1px solid var(--el-border-color-lighter);border-radius:var(--pg-radius-card);background:var(--el-fill-color-lighter);font-size:var(--pg-font-aux);color:var(--el-text-color-regular)}
.assistant-driver.compact{margin:0;border-radius:var(--pg-radius-control)}
/* In the peek the lines sit on the panel itself, above its input. */
.assistant-driver.peek{padding:0 2px;border:0;background:none}
.ad-line{display:flex;align-items:center;gap:7px;min-height:22px}
.ad-mark{display:inline-flex;color:var(--pg-accent-text)}
.ad-line b{font-weight:600;color:var(--el-text-color-primary)}
.ad-grow{flex:1}
.ad-btn{flex:none;padding:2px 9px;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-control);background:var(--el-bg-color);color:var(--el-text-color-primary);font:inherit;font-size:0.75rem;cursor:pointer;white-space:nowrap}
.ad-btn.primary{border-color:var(--pg-solid);background:var(--pg-solid);color:var(--pg-on-solid);font-weight:600}
.ad-btn:disabled{opacity:.5;cursor:default}
.ad-queued{display:flex;align-items:center;gap:8px;flex-wrap:wrap;padding:6px 8px;border:1px dashed var(--el-color-primary-light-5);border-radius:var(--pg-radius-control);background:var(--el-color-primary-light-9)}
.ad-q-label{flex:none;color:var(--pg-accent-text);font-weight:600}
.ad-q-text{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--el-text-color-primary)}
.ad-q-actions{display:flex;gap:6px;flex:none}
.ad-failed{margin:0;color:var(--pg-danger-text)}
button:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px}
</style>
