<script setup lang="ts">
import { onBeforeUnmount, onMounted, provide, ref } from "vue";
import { useI18n } from "vue-i18n";
import { api, forgetSignedIn, token } from "@/api/client";
import { platformApi } from "@/api/platform";
import { signedIn } from "@/agent/signIn";
import { agentWorkflowRunStatusKey, useAgentWorkflowRunStatus } from "@/agent/useAgentWorkflowRunStatus";
import AgentWorkflowSheet from "@/components/AgentWorkflowSheet.vue";
import TokenGate from "@/components/TokenGate.vue";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";

// This is an Agent-scoped page, not a shared copy of the publisher's data.
// Nothing is fetched from the chat catalog and no chat session is created.
const props = defineProps<{ agentId: string; workflowId?: string; embedded: boolean }>();
const { t } = useI18n();
const phase = ref<"loading" | "login" | "ready" | "error">("loading");
const password = ref(false);
const name = ref("");
const error = ref("");
let generation = 0;
const overview = useAgentWorkflowRunStatus(() => ({ agentId: phase.value === "ready" ? props.agentId : undefined }));
provide(agentWorkflowRunStatusKey, overview);

function signIn() {
  generation++;
  phase.value = "login";
  name.value = "";
  error.value = "";
  forgetSignedIn();
}

async function enter() {
  const ticket = ++generation;
  phase.value = "loading";
  error.value = "";
  try {
    const status = await api.authStatus();
    if (ticket !== generation) return;
    password.value = status.password;
    if (!signedIn(status)) return signIn();
    const agent = await platformApi.agent(props.agentId);
    if (ticket !== generation) return;
    if (agent.id !== props.agentId || agent.status !== "ready") throw new Error(t("uiCoverage.app.cannotOpenAgent"));
    name.value = agent.name;
    phase.value = "ready";
  } catch (issue) {
    if (ticket !== generation) return;
    if ((issue as { status?: number })?.status === 401) return signIn();
    error.value = (issue as Error)?.message || t("uiCoverage.app.cannotOpenAgent");
    phase.value = "error";
  }
}

function authChanged(event: Event) {
  if ((event as CustomEvent).detail?.authenticated === false) signIn();
  else void enter();
}
onMounted(() => {
  window.addEventListener("pogo:auth-expired", signIn);
  window.addEventListener("pogo:auth-changed", authChanged);
  void enter();
});
onBeforeUnmount(() => {
  generation++;
  window.removeEventListener("pogo:auth-expired", signIn);
  window.removeEventListener("pogo:auth-changed", authChanged);
});
</script>

<template>
  <main class="workflow-page" data-testid="workflow-page" :aria-label="t('agentWorkflow.title')">
    <TokenGate v-if="phase === 'login'" :password="password" :rejected="!!token" />
    <div v-else-if="phase === 'error'" class="workflow-error">
      <p role="alert">{{ error }}</p>
      <button type="button" @click="enter">{{ t("common.retry") }}</button>
    </div>
    <AgentWorkflowSheet v-else-if="phase === 'ready'" visible :agent-id="agentId" :session-id="null"
      :standalone="{ agentName: name, workflowId, embedded }" />
    <div v-else class="workflow-loading" aria-busy="true" role="status">
      <span class="sr-only">{{ t("common.loading") }}</span>
      <StudioEntrySkeleton area="agent" />
      <StudioEntrySkeleton :area="workflowId ? 'document' : 'cards'" />
    </div>
  </main>
</template>

<style scoped>
.workflow-page {
  height: 100vh;
  height: 100dvh;
  min-width: 0;
  overflow: hidden;
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
}
.workflow-loading { padding: 16px; display: grid; gap: 20px; }
.workflow-error { height: 100%; padding: 24px; display: grid; justify-items: center; align-content: center; gap: 12px; }
.workflow-error p { overflow-wrap: anywhere; }
.workflow-error button {
  cursor: pointer; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light); color: inherit; padding: 8px 16px;
}
</style>
