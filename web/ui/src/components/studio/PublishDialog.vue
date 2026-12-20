<script setup lang="ts">
import { useI18n } from "vue-i18n";
const { t: tr } = useI18n();
import { computed, onScopeDispose, ref, watch } from "vue";
import { ArrowUpRight, Chat, Check, Close, Copy, Key, Workflow } from "@/components/icons/lineIcons";
import AgentAvatar from "@/components/AgentAvatar.vue";
import type { PlatformAgent } from "@/agent/platformTypes";
import { embedSnippet, publishedAgentUrl, publishedWorkflowUrl, workflowEmbedSnippet } from "@/agent/studioPresentation";
import { validAgentWorkflowId } from "@/agent/agentWorkflowNavigation";
import { agentWorkflowsApi } from "@/api/agentWorkflows";
import { token } from "@/api/client";
import { confirmAction, PgSegmented } from "@/components/base";

/**
 * 发布与嵌入 — the Agent's page and iframe snippet, derived from the
 * origin alone. The page uses existing workspace login; a draft never
 * reaches this dialog — the card menu only offers it for a published
 * Agent. Workflow links never include a key. The Agent chat's with-key variant embeds
 * this browser's own workspace key (?token=…, note the question mark —
 * "&token=" after a bare path is part of the path and 404s), so whoever
 * opens it lands inside without typing the key. Share it only with people
 * the key was already meant for.
 *
 * Its owner can also take it back to a draft here (walk of 2026-11-15, item
 * 39): published, it could not be taken back anywhere. The parent saves it.
 */
const props = withDefaults(defineProps<{ canManage?: boolean }>(), { canManage: false });
const emit = defineEmits<{ unpublish: [agent: PlatformAgent] }>();
const dlg = ref<HTMLDialogElement | null>(null);
const agent = ref<PlatformAgent | null>(null);
const surface = ref<"chat" | "workflows">("chat");
const surfaces = computed(() => [
  { value: "chat", label: tr("publishDialog.chat"), icon: Chat },
  { value: "workflows", label: tr("publishDialog.workflows"), icon: Workflow },
] as const);
const workflowId = ref("");
const workflows = ref<{ id: string; name: string }[]>([]);
const loading = ref(false);
const loadError = ref(false);
const retry = ref(0);

// Only fetch when requested. Do not retain definitions, inputs or run data
// in a dialog that only needs names and IDs for its links.
watch([agent, surface, retry], async ([target, page], _, onCleanup) => {
  workflowId.value = "";
  workflows.value = [];
  loadError.value = false;
  loading.value = false;
  if (!target || page !== "workflows") return;
  const controller = new AbortController();
  onCleanup(() => controller.abort());
  loading.value = true;
  try {
    const result = await agentWorkflowsApi.list(target.id, controller.signal);
    if (controller.signal.aborted) return;
    if (!result.ok || (result.agent_id && result.agent_id !== target.id)) {
      loadError.value = true;
      return;
    }
    workflows.value = (result.workflows ?? [])
      .filter(w => !w.deleted && !w.archived && validAgentWorkflowId(w.id) && (!w.agent_id || w.agent_id === target.id))
      .map(({ id, name }) => ({ id, name: name || id }));
  } catch {
    if (!controller.signal.aborted) loadError.value = true;
  } finally {
    if (!controller.signal.aborted) loading.value = false;
  }
}, { flush: "sync" });

const copiedKind = ref<"link" | "link-key" | "iframe" | null>(null);
const copyError = ref("");
let copiedTimer: ReturnType<typeof setTimeout> | undefined;

const origin = () => window.location.origin;

const url = computed(() => {
  if (!agent.value) return "";
  return surface.value === "workflows"
    ? publishedWorkflowUrl(origin(), agent.value.id, workflowId.value)
    : publishedAgentUrl(origin(), agent.value.id);
});
/** Same page, pre-authorized with the key this admin session holds. */
const urlWithKey = computed(() => (surface.value === "chat" && url.value && token ? `${url.value}?token=${encodeURIComponent(token)}` : ""));
const snippet = computed(() => {
  if (!agent.value) return "";
  return surface.value === "workflows"
    ? workflowEmbedSnippet(origin(), agent.value.id, workflowId.value)
    : embedSnippet(origin(), agent.value.id);
});

let copyRevision = 0;
function resetCopy() {
  copyRevision++;
  copiedKind.value = null;
  copyError.value = "";
  clearTimeout(copiedTimer);
}
watch(url, resetCopy, { flush: "sync" });
onScopeDispose(resetCopy);

/** Published agents only: a draft has no public page, so there is nothing to
    share — say so instead of producing a link that 404s into the draft gate. */
function open(target: PlatformAgent) {
  if (target.status !== "ready") return;
  surface.value = "chat";
  agent.value = target;
  dlg.value?.showModal();
}

function close() {
  dlg.value?.close();
}

function onClosed() {
  agent.value = null;
  surface.value = "chat";
}

async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    // The document outside an open modal is inert, so the fallback
    // selection must be inside it (e.g. HTTP installs without Clipboard API).
    const ta = document.createElement("textarea");
    try {
      ta.value = text;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      dlg.value?.appendChild(ta);
      ta.select();
      return document.execCommand("copy");
    } catch {
      return false;
    } finally {
      ta.remove();
    }
  }
}

/** Clipboard failure is honest: the text stays selected-able in the readonly
 * field and the error says exactly what to do, rather than faking success. */
async function copy(kind: "link" | "link-key" | "iframe") {
  const text = kind === "link" ? url.value : kind === "link-key" ? urlWithKey.value : snippet.value;
  if (!text) return;
  resetCopy();
  const revision = copyRevision;
  const ok = await copyText(text);
  if (revision !== copyRevision) return;
  if (ok) {
    copiedKind.value = kind;
    copiedTimer = setTimeout(() => (copiedKind.value = null), 2000);
  } else {
    copyError.value = tr('studioManagement.text187');
  }
}

async function unpublish() {
  const target = agent.value;
  if (!target || !props.canManage) return;
  // The confirm box is drawn on the page, which a modal dialog makes inert
  // and covers: this dialog steps aside while it asks, and comes back if the
  // answer is no.
  close();
  const sure = await confirmAction({
    title: tr("publishDialog.confirmTitle", { name: target.name }),
    body: tr("publishDialog.confirmBody"),
    confirm: tr("publishDialog.unpublish"),
    cancel: tr("common.cancel"),
  });
  if (sure) emit("unpublish", target);
  else open(target);
}

defineExpose({ open, close });
</script>

<template>
  <dialog ref="dlg" class="publish" aria-labelledby="publish-title" @close="onClosed">
    <div class="pub-shell">
      <header class="pub-head">
        <h2 id="publish-title">{{ tr('studioManagement.text007') }}</h2>
        <button type="button" class="iconbtn" :aria-label="tr('studioManagement.text054')" @click="close">
          <el-icon aria-hidden="true"><Close /></el-icon>
        </button>
      </header>

      <div v-if="agent" class="pub-body">
        <div class="pub-agent">
          <AgentAvatar :icon="agent.icon" :color="agent.color" :size="38" />
          <span class="pub-agent-name">{{ agent.name }}</span>
          <span class="pub-status">{{ tr('studioManagement.text003') }}</span>
        </div>

        <PgSegmented
          v-model="surface" class="pub-surface" :options="surfaces"
          :label="tr('publishDialog.surface')" data-testid="publish-surface"
        />
        <section v-if="surface === 'workflows'" class="pub-section">
          <label for="pub-workflow" class="pub-label">{{ tr('publishDialog.workflowTarget') }}</label>
          <select id="pub-workflow" v-model="workflowId" class="input" data-testid="publish-workflow-target"
            :disabled="loading || !workflows.length" aria-describedby="pub-permissions">
            <option value="">{{ tr('publishDialog.workflowList') }}</option>
            <option v-for="flow in workflows" :key="flow.id" :value="flow.id">{{ flow.name }}</option>
          </select>
          <p v-if="loading" class="pub-note" role="status">{{ tr('common.loading') }}</p>
          <p v-else-if="loadError" class="pub-note" role="status">
            {{ tr('publishDialog.loadFailed') }}
            <button type="button" class="pub-retry" @click="retry++">{{ tr('common.retry') }}</button>
          </p>
          <p id="pub-permissions" class="pub-draft-note">{{ tr('publishDialog.workflowAccess') }}</p>
        </section>

        <section class="pub-section" aria-labelledby="pub-link-label">
          <span id="pub-link-label" class="pub-label">{{ tr('studioManagement.text188') }}</span>
          <div class="pub-field">
            <input class="input" type="text" readonly :value="url" data-testid="publish-url" :aria-label="tr('studioManagement.text189')" @focus="($event.target as HTMLInputElement).select()" />
          </div>
          <div class="pub-actions">
            <a class="btn solid" :href="url" target="_blank" rel="noopener noreferrer">
              <el-icon aria-hidden="true"><ArrowUpRight /></el-icon>{{ tr('studioManagement.text190') }} </a>
            <button type="button" class="btn soft" @click="copy('link')">
              <el-icon aria-hidden="true"><component :is="copiedKind === 'link' ? Check : Copy" /></el-icon>
              {{ copiedKind === "link" ? tr('studioManagement.text191') : tr('studioManagement.text192') }}
            </button>
            <button v-if="urlWithKey" type="button" class="btn soft" @click="copy('link-key')">
              <el-icon aria-hidden="true"><component :is="copiedKind === 'link-key' ? Check : Key" /></el-icon>
              {{ copiedKind === "link-key" ? tr('studioManagement.text191') : tr('studioManagement.text193') }}
            </button>
          </div>
        </section>

        <section class="pub-section" aria-labelledby="pub-embed-label">
          <span id="pub-embed-label" class="pub-label">{{ tr('studioManagement.text194') }}</span>
          <textarea class="input code" rows="4" readonly :value="snippet" data-testid="publish-iframe" :aria-label="tr('studioManagement.text195')" @focus="($event.target as HTMLTextAreaElement).select()" />
          <div class="pub-actions">
            <button type="button" class="btn soft" @click="copy('iframe')">
              <el-icon aria-hidden="true"><component :is="copiedKind === 'iframe' ? Check : Copy" /></el-icon>
              {{ copiedKind === "iframe" ? tr('studioManagement.text191') : tr('studioManagement.text196') }}
            </button>
          </div>
        </section>

        <p v-if="copyError" class="pub-error" role="alert">{{ copyError }}</p>

        <section v-if="canManage && surface === 'chat'" class="pub-section pub-draft" aria-labelledby="pub-draft-label">
          <span id="pub-draft-label" class="pub-label">{{ tr('publishDialog.draftLabel') }}</span>
          <p class="pub-draft-note">{{ tr('publishDialog.draftNote') }}</p>
          <div class="pub-actions">
            <button type="button" class="btn soft" data-testid="publish-unpublish" @click="unpublish">{{ tr('publishDialog.unpublish') }}</button>
          </div>
        </section>
      </div>
    </div>
  </dialog>
</template>

<style scoped>
.publish {
  width: min(560px, calc(100vw - 32px));
  box-sizing: border-box;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  padding: 0;
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  box-shadow: var(--el-box-shadow-dark);
}
.publish::backdrop {
  background: var(--el-mask-color);
}
.publish[open] {
  animation: pub-in var(--pg-dur-mid) var(--pg-ease);
}
@keyframes pub-in {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

.pub-shell {
  display: flex;
  flex-direction: column;
}
.pub-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 16px 20px 12px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
.pub-head h2 {
  margin: 0;
  font-size: 1rem;
  font-weight: 700;
}

.pub-body {
  padding: 16px 20px 20px;
  display: flex;
  flex-direction: column;
  gap: 18px;
  max-height: min(72dvh, 640px);
  overflow-y: auto;
}

.pub-agent {
  display: flex;
  align-items: center;
  gap: 10px;
}
.pub-agent-name {
  font-size: 0.9063rem;
  font-weight: 650;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pub-status {
  font-size: var(--pg-font-note);
  font-weight: 600;
  background: var(--el-color-success-light-9);
  color: var(--pg-success-text);
  border-radius: var(--pg-radius-full);
  padding: 2px 9px;
  flex: none;
}

.pub-surface :deep(.pg-seg__item) {
  flex: 1;
  height: auto;
  min-height: 2rem;
  padding: 4px 8px;
  white-space: normal;
  line-height: 1.4;
}
.pub-retry {
  background: none;
  border: 0;
  padding: 0;
  font: inherit;
  color: var(--pg-accent-text);
  white-space: nowrap;
  cursor: pointer;
}
.pub-section {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.pub-label {
  font-size: var(--pg-font-aux);
  font-weight: 600;
  color: var(--el-text-color-primary);
}
.pub-field {
  display: flex;
  gap: 8px;
}

.input {
  width: 100%;
  min-width: 0;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-lighter);
  padding: 9px 12px;
  font: inherit;
  font-size: var(--pg-font-aux);
  color: var(--el-text-color-regular);
  box-sizing: border-box;
}
select.input {
  text-overflow: ellipsis;
  cursor: pointer;
}
select.input:disabled {
  opacity: 1;
  cursor: default;
}
.input:focus {
  outline: 0;
  border-color: var(--el-color-primary);
  box-shadow: var(--pg-ring);
}
textarea.code {
  font-family: var(--pg-mono);
  font-size: 0.75rem;
  line-height: 1.6;
  resize: vertical;
}

.pub-actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  border-radius: var(--pg-radius-control);
  padding: 8px 14px;
  font: inherit;
  font-size: var(--pg-font-aux);
  font-weight: 550;
  cursor: pointer;
  border: 1px solid transparent;
  text-decoration: none;
  transition: background var(--pg-transition), border-color var(--pg-transition);
}
.btn.solid {
  background: var(--pg-solid);
  border-color: var(--pg-solid);
  color: var(--pg-on-solid);
}
.btn.solid:hover {
  background: var(--pg-solid-hover);
  border-color: var(--pg-solid-hover);
}
.btn.soft {
  background: var(--el-fill-color-light);
  border-color: var(--el-border-color-light);
  color: var(--el-text-color-primary);
}
.btn.soft:hover {
  background: var(--el-fill-color);
}

.pub-error {
  margin: 0;
  font-size: var(--pg-font-aux);
  line-height: 1.6;
  color: var(--pg-danger-text);
  background: var(--el-color-danger-light-9);
  border: 1px solid var(--el-color-danger-light-7);
  border-radius: var(--pg-radius-control);
  padding: 9px 12px;
}

/* Taking it back: under a line, after what is shared. */
.pub-draft {
  padding-top: 16px;
  border-top: 1px solid var(--el-border-color-extra-light);
}
.pub-draft-note {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.pub-note {
  margin: 0;
  display: flex;
  gap: 8px;
  align-items: flex-start;
  font-size: 0.75rem;
  line-height: 1.7;
  color: var(--el-text-color-secondary);
  background: var(--el-fill-color-extra-light);
  border-radius: var(--pg-radius-control);
  padding: 10px 12px;
}
.note-ico {
  flex: none;
  margin-top: 2px;
  color: var(--el-text-color-placeholder);
}

.iconbtn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  cursor: pointer;
  transition: background var(--pg-transition), color var(--pg-transition);
}
.iconbtn:hover {
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
}
</style>
