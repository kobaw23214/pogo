<script setup lang="ts">
import { useI18n } from "vue-i18n";
const { t: tr } = useI18n();
import { computed, defineAsyncComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
const ManageView = defineAsyncComponent({
  loader: () => import("./ManageView.vue"),
  loadingComponent: () => h(StudioEntryPage, { kind: "management", section: props.section }),
  delay: 0,
});
const AgentView = defineAsyncComponent({
  loader: () => import("./AgentView.vue"),
  loadingComponent: () => h(StudioEntryPage, {
    kind: "chat",
    agentId: props.agentId,
    managedChat: props.managedChat,
    embedded: props.embedded,
  }),
  delay: 0,
});
// The login gate brings the landing page and its artwork; only a
// visitor who is not signed in needs them.
const StudioLogin = defineAsyncComponent(() => import("@/components/studio/StudioLogin.vue"));
// Asked for again in place when a sign-in stops working halfway through.
const TokenGate = defineAsyncComponent(() => import("@/components/TokenGate.vue"));
import StudioEntryPage from "@/components/studio/StudioEntryPage.vue";
import AgentDeleteSummary from "@/components/studio/AgentDeleteSummary.vue";
import { agentDeleteGate, type AgentDeleteCount } from "@/components/studio/agentDeleteGate";
import { toast } from "@/components/base";
import Logo from "@/components/Logo.vue";
import { api, forgetSignedIn, setToken, signedInBefore, token, tokenFromLink, type ComponentVersion } from "@/api/client";
import { cleanKey, refusedKeyProblem, signInProblem, signedIn, type SignInProblem } from "@/agent/signIn";
import { navigateStudio, platformApi } from "@/api/platform";
import { focusWhenReady } from "@/a11y/regions";
import type { AgentTemplate, DeletingAgent, PlatformAgent, PlatformAgentInput, PlatformModel } from "@/agent/platformTypes";
import { managedChatPath, type StudioSection } from "@/agent/studioPresentation";

/**
 * The Studio's route switch and its two gates.
 *
 * Management routes (/manage…) load the real catalog and render ManageView;
 * the route is not authentication — StudioLogin is the workspace's own
 * password/token gate, and the backend's can_manage decides what the catalog
 * allows. Chat routes (/a/{id}, /manage/agents/{id}/chat) render the original
 * full-Pogo AgentView directly: it owns its auth and agent gate, and a
 * published visitor never touches the admin management API.
 *
 * Everything here styles against the theme tokens, so Paper and Graphite (and
 * every other skin) inherit the shell whole.
 */
const props = withDefaults(
  defineProps<{
    agentId?: string;
    invalidRoute?: boolean;
    section?: StudioSection;
    settingsTab?: string;
    memoryAgentId?: string;
    managedChat?: boolean;
    embedded?: boolean;
  }>(),
  { section: "agents" },
);

const agents = ref<PlatformAgent[]>([]);
const models = ref<PlatformModel[]>([]);
const templates = ref<AgentTemplate[]>([]);
const loading = ref(true);
const catalogReady = ref(false);
const saving = ref(false);
const error = ref("");
const canManage = ref(false);
// The operator grant: the workspace modules, the Skill library and template
// curation. canManage is "may manage its own Agents", true for every account.
const isAdmin = ref(false);
const computerUse = ref(false);
const accountName = ref("");
const buildVersion = ref("");
const buildCommit = ref("");
const buildTime = ref("");
const componentVersions = ref<ComponentVersion[]>([]);
const authRequired = ref(false);
// Whether the server has said who this page is. Until it has, the workspace
// is not put on the page: its parts ask for things only a signed-in page may
// have, and a visitor — or someone whose link carries a key the server does
// not take — would get a console full of refusals before the landing page
// appeared. A tab whose sign-in was accepted on an earlier load is taken at
// its word, so a reload paints its frame without waiting for the answer.
const authKnown = ref(signedInBefore());
const passwordEnabled = ref(false);
const loginBusy = ref(false);
const loginError = ref("");
// The page was working and the server stopped taking its sign-in (ui-details
// 43): the key is asked for again over the page, which stays as it was,
// instead of the page being swapped for the landing one.
const signInLapsed = ref(false);
const say = (problem: SignInProblem) => tr(problem.key, problem.params ?? {});
const manager = ref<InstanceType<typeof ManageView> | null>(null);
const deleteDialog = ref<HTMLDialogElement | null>(null);
const deletingAgent = ref<{ id: string; name: string; resuming: boolean } | null>(null);
// Keep only the presence flag in reactive state. The key stays in the masked input until submission.
const hasDeleteKey = ref(false);
const credentialInput = ref<HTMLInputElement | null>(null);
const credentialError = ref("");
const deleteError = ref("");
const deleteBusy = ref(false);
/** The viewer's Agents being deleted (agent_purge.go), and the one asked to go on. */
const deletingAgents = ref<DeletingAgent[]>([]);
const resumingId = computed(() => deleteBusy.value && deletingAgent.value?.resuming ? deletingAgent.value.id : "");
/** What the dialog's count said: done, a Web service in the middle of something,
 *  the Web services' store unreadable, any services. */
const summary = ref<AgentDeleteCount>({ ready: false, blocked: false, unreachable: false, services: false });
/** Whether its "删除" can be pressed, and which sentence says why not. */
const deleteGate = computed(() => agentDeleteGate(summary.value, deleteBusy.value, hasDeleteKey.value));
// Each opening of the dialog counts again, the same Agent's included.
const deleteRound = ref(0);
let loadRequest = 0;
let agentMutation = 0;

async function load() {
  const request = ++loadRequest;
  const mutation = agentMutation;
  loading.value = true;
  error.value = "";
  try {
    const auth = await api.authStatus();
    if (request !== loadRequest) return;
    passwordEnabled.value = auth.password;
    accountName.value = auth.user || "";
    isAdmin.value = auth.admin;
    computerUse.value = auth.computer_use === true;
    if (!signedIn(auth)) {
      // Nobody is signed in: this is the landing page (or, on a page that was
      // working, a sign-in that has lapsed). Nothing behind the gate is asked
      // for; it would only be refused.
      notSignedIn();
      return;
    }
    buildVersion.value = auth.version || "";
    buildCommit.value = auth.commit || "";
    buildTime.value = auth.built_at || "";
    componentVersions.value = auth.components ?? [];
    authKnown.value = true;
    const [data, catalog] = await Promise.all([platformApi.list(), api.models()]);
    if (request !== loadRequest) return;
    // A refresh started before a successful save contains an older catalog.
    // The write response remains authoritative until a newer refresh begins.
    if (mutation === agentMutation) agents.value = data.agents;
    deletingAgents.value = data.deleting ?? [];
    canManage.value = data.can_manage;
    models.value = catalog.models.map((model) => ({
      id: model.id,
      provider: model.provider,
      available: model.configured,
      ...(model.placeholder ? { placeholder: true } : {}),
      ...(model.id === catalog.default ? { isDefault: true } : {}),
    }));
    catalogReady.value = true;
    authRequired.value = false;
    // Templates are dialog furniture, not catalog data: a failed fetch must
    // not blank the manage page, and the dialog surfaces its own retry.
    if (data.can_manage) {
      platformApi.templates.list().then(
        (out) => { templates.value = out.templates; },
        () => { templates.value = []; },
      );
    }
  } catch (e) {
    if (request !== loadRequest) return;
    if ((e as { status?: number }).status === 401) notSignedIn();
    else error.value = (e as Error).message || tr('studioManagement.text606');
  } finally {
    if (request === loadRequest) loading.value = false;
  }
}

/** The server does not know this page: ask for the sign-in, over the page if it was working. */
function notSignedIn() {
  clearBuildInfo();
  if (catalogReady.value) signInLapsed.value = true;
  else {
    authRequired.value = true;
    // The page arrived with a key — in its link, or kept by the tab — and
    // the server would not take it: the dialog opens on which key that was.
    if (token && !loginError.value) loginError.value = say(refusedKeyProblem(tokenFromLink));
  }
  forgetSignedIn();
  authKnown.value = true;
}

function clearBuildInfo() {
  buildVersion.value = "";
  buildCommit.value = "";
  buildTime.value = "";
  componentVersions.value = [];
}

async function login(payload: { mode: "password" | "token"; username: string; password: string; accessKey: string }) {
  if (loginBusy.value) return;
  loginError.value = "";
  if (payload.mode === "token") {
    const key = cleanKey(payload.accessKey);
    if (!key) {
      loginError.value = tr('signIn.keyMissing');
      return;
    }
    loginBusy.value = true;
    try {
      // Validate before storing: a wrong key reloads into the same login
      // form with no explanation if it is saved blind.
      await api.verifyAccessKey(key);
    } catch (e) {
      loginError.value = say(signInProblem(e, "token"));
      loginBusy.value = false;
      return;
    }
    // The page reloads signed in; the form stays "entering" until it does.
    setToken(key);
    location.reload();
    return;
  }
  if (!payload.username.trim() || !payload.password) {
    loginError.value = tr('signIn.accountMissing');
    return;
  }
  loginBusy.value = true;
  try {
    await api.login(payload.username.trim(), payload.password);
    await load();
    // Signed in without a reload: the card that had focus is gone, so focus
    // goes where the skip link would put it, the page's heading.
    focusWhenReady([".studio main.page h1", ".studio main.page"]);
  } catch (e) {
    loginError.value = say(signInProblem(e, "password"));
  } finally {
    loginBusy.value = false;
  }
}

async function createAgent(input: PlatformAgentInput, enterChat: boolean) {
  if (saving.value) return;
  saving.value = true;
  error.value = "";
  try {
    const created = await platformApi.create(input);
    agentMutation++;
    agents.value.unshift(created);
    manager.value?.creationSucceeded();
    // 创建并进入对话 lands on the managed preview, which carries the way back,
    // with focus in its message box: the button that was pressed is gone with
    // the dialog, and the next thing to do is write the first message.
    if (enterChat) {
      navigateStudio(managedChatPath(created.id));
      focusWhenReady('[data-testid="composer-input"]');
    }
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    saving.value = false;
  }
}

async function updateAgent(id: string, input: PlatformAgentInput, revision: number) {
  if (saving.value) return;
  const current = agents.value.find((agent) => agent.id === id);
  if (!current) return;
  saving.value = true;
  error.value = "";
  try {
    const updated = await platformApi.update(id, input, revision);
    agentMutation++;
    agents.value = agents.value.map((agent) =>
      agent.id === id ? { ...updated, conversation_count: agent.conversation_count, user_message_count: agent.user_message_count, last_conversation_at: agent.last_conversation_at, last_conversation_id: agent.last_conversation_id } : agent,
    );
    manager.value?.creationSucceeded();
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    saving.value = false;
  }
}

function clearDeleteKey() {
  if (credentialInput.value) credentialInput.value.value = "";
  hasDeleteKey.value = false;
}

function onDeleteKeyInput() {
  hasDeleteKey.value = !!credentialInput.value?.value.trim();
  credentialError.value = "";
}

function resetDeletion() {
  clearDeleteKey();
  credentialError.value = "";
  deleteError.value = "";
  deletingAgent.value = null;
}

function requestRemove(agent: PlatformAgent | DeletingAgent, resuming = false) {
  if (deleteBusy.value) return;
  resetDeletion();
  deletingAgent.value = { id: agent.id, name: agent.name, resuming };
  // A partially deleted Agent no longer has a complete preview to count.
  summary.value = { ready: resuming, blocked: false, unreachable: false, services: false };
  deleteRound.value++;
  deleteDialog.value?.showModal();
}

/** The Agents list alone, again: while a deletion runs, and after one ends. */
let refreshRequest = 0;
async function refreshAgents() {
  const request = ++refreshRequest;
  const mutation = agentMutation;
  try {
    const data = await platformApi.list();
    if (request !== refreshRequest) return;
    if (mutation === agentMutation) agents.value = data.agents;
    deletingAgents.value = data.deleting ?? [];
  } catch { /* the next look, or the page's own load, says what is wrong */ }
}
// A deletion the server is at: look again until it is gone or stops.
let pollTimer: ReturnType<typeof setTimeout> | undefined;
watch(deletingAgents, (list) => {
  clearTimeout(pollTimer);
  if (list.some(agent => agent.running)) pollTimer = setTimeout(() => void refreshAgents(), 3000);
});

/** Template curation shares the agent save channel: one busy flag, one error
 *  banner — the dialog stays focused on the draft either way. */
async function createTemplate(input: Omit<AgentTemplate, "id">): Promise<AgentTemplate | null> {
  if (saving.value) return null;
  saving.value = true;
  error.value = "";
  try {
    const tpl = await platformApi.templates.create(input);
    templates.value = [...templates.value, tpl];
    return tpl;
  } catch (e) {
    error.value = (e as Error).message;
    return null;
  } finally {
    saving.value = false;
  }
}

async function removeTemplate(id: string): Promise<boolean> {
  if (saving.value) return false;
  saving.value = true;
  error.value = "";
  try {
    await platformApi.templates.remove(id);
    templates.value = templates.value.filter((tpl) => tpl.id !== id);
    return true;
  } catch (e) {
    error.value = (e as Error).message;
    return false;
  } finally {
    saving.value = false;
  }
}

async function removeAgent() {
  const target = deletingAgent.value;
  if (!target || !credentialInput.value || deleteGate.value.disabled) return;
  deleteBusy.value = true;
  deleteError.value = "";
  credentialError.value = "";
  try {
    const request = platformApi.remove(target.id, credentialInput.value.value.trim());
    clearDeleteKey();
    const out = await request;
    agentMutation++;
    agents.value = agents.value.filter((agent) => agent.id !== target.id);
    deleteDialog.value?.close();
    deletingAgent.value = null;
    // Still going after the answer: the list shows it until it is gone.
    if (out?.state === "deleting") toast(tr("agentDelete.stillDeleting", { name: target.name }));
    if (target.resuming || out?.state === "deleting") await refreshAgents();
  } catch (e) {
    const code = (e as { code?: string }).code;
    if (code === "invalid_credential" || code === "credential_required" || code === "credential_rate_limited" || code === "credential_unavailable") {
      credentialError.value = code === "credential_rate_limited" ? tr("agentDelete.rateLimited")
        : code === "credential_unavailable" ? tr("agentDelete.unavailable")
        : tr("agentDelete.invalidCredential");
      return;
    }
    deleteError.value = (e as Error).message;
    // A deletion that stopped part way is in the list as one, not as the Agent.
    agentMutation++;
    await refreshAgents();
  } finally {
    deleteBusy.value = false;
    if (credentialError.value) await nextTick(() => credentialInput.value?.focus());
  }
}

// Any call on a management page may be the one that finds the sign-in gone;
// api/client.ts confirms it and says so here. A chat route gates itself.
const onSignInLapsed = () => {
  deleteDialog.value?.close();
  resetDeletion();
  clearBuildInfo();
  if (!props.agentId && !authRequired.value) signInLapsed.value = true;
};
// Signed out: the build's version goes with the sign-in it came with. A load
// still in flight is left to finish, so the page never waits on a request
// nobody will answer; signed out, the settings page is not shown anyway.
const onAuthChanged = (event: Event) => {
  if ((event as CustomEvent<{ authenticated: boolean }>).detail?.authenticated === false) {
    deleteDialog.value?.close();
    resetDeletion();
    clearBuildInfo();
  }
};

// Only management routes touch the management catalog; a chat route is the
// original workbench and gates itself.
onMounted(() => {
  window.addEventListener("pogo:auth-expired", onSignInLapsed);
  window.addEventListener("pogo:auth-changed", onAuthChanged);
  if (!props.agentId && !props.invalidRoute) void load();
  else loading.value = false;
});
onBeforeUnmount(() => {
  clearDeleteKey();
  clearTimeout(pollTimer);
  window.removeEventListener("pogo:auth-expired", onSignInLapsed);
  window.removeEventListener("pogo:auth-changed", onAuthChanged);
});
</script>

<template>
  <!-- Chat: the full Pogo workbench, unchanged — managed preview or published
       page, with the embed variant AgentView already knows. -->
  <div v-if="props.agentId" class="studio-workbench">
    <AgentView
      :key="props.agentId"
      :studio-agent-id="props.agentId"
      :managed-chat="props.managedChat"
      :embedded="props.embedded"
    />
  </div>

  <div v-else class="studio-shell">
    <StudioLogin
      v-if="authRequired"
      :password-enabled="passwordEnabled"
      :busy="loginBusy"
      :error="loginError"
      :prefer-key="!!token"
      @submit="login"
      @clear-error="loginError = ''"
    />

    <div v-else-if="props.invalidRoute" class="studio-fallback">
      <Logo :size="36" class="fallback-logo" />
      <h1>{{ tr('studioManagement.text609') }}</h1>
      <p>{{ props.managedChat ? tr('studioManagement.text610') : tr('studioManagement.text611') }}</p>
      <button v-if="props.managedChat" class="primary inline" @click="navigateStudio('/manage')">{{ tr('studioManagement.text612') }}</button>
    </div>

    <!-- Until the server has said who this is, nothing: one short request,
         and then either the landing page or the workspace. -->
    <div v-else-if="!authKnown" class="studio-wait" aria-busy="true" />

    <ManageView
      v-else
      ref="manager"
      :agents="agents"
      :models="models"
      :templates="templates"
      :loading="loading"
      :catalog-ready="catalogReady"
      :saving="saving"
      :error="error"
      :can-manage="canManage"
      :account-name="accountName || tr('studioManagement.text605')"
      :build-version="buildVersion"
      :build-commit="buildCommit"
      :build-time="buildTime"
      :component-versions="componentVersions"
      :password-enabled="passwordEnabled"
      :is-admin="isAdmin"
      :computer-use="computerUse"
      :section="props.section"
      :settings-tab="props.settingsTab"
      :memory-agent-id="props.memoryAgentId"
      :deleting="deletingAgents"
      :resuming-id="resumingId"
      @create="createAgent"
      @update="updateAgent"
      @remove="requestRemove"
      @resume-delete="requestRemove($event, true)"
      @create-template="createTemplate"
      @remove-template="removeTemplate"
      @refresh="load"
      @dismiss-error="error = ''"
    />

    <TokenGate v-if="signInLapsed && !authRequired" rejected :password="passwordEnabled" />

    <dialog ref="deleteDialog" class="delete-dialog" aria-labelledby="remove-agent-title" @cancel="deleteBusy && $event.preventDefault()" @close="resetDeletion">
      <span class="delete-glyph" aria-hidden="true">−</span>
      <h2 id="remove-agent-title">{{ deletingAgent?.resuming ? tr('agentDelete.resume') : tr('studioManagement.text613') }}</h2>
      <p v-if="deletingAgent?.resuming">{{ tr('agentDelete.resumeNote', { name: deletingAgent.name }) }}</p>
      <p v-else>{{ tr('studioSentences.removeAgent', { name: deletingAgent?.name ?? '' }) }}</p>
      <AgentDeleteSummary v-if="deletingAgent && !deletingAgent.resuming" :key="deleteRound" :agent-id="deletingAgent.id" @state="summary = $event" />
      <p v-if="summary.services" class="delete-note" data-testid="remove-agent-services">{{ tr('webServicePanel.removeAgentNote') }}</p>
      <p v-if="deleteGate.reason === 'blocked'" class="delete-note blocked" role="alert" data-testid="remove-agent-blocked">{{ tr('agentDelete.blocked') }}</p>
      <p v-else-if="deleteGate.reason === 'unreachable'" class="delete-note blocked" role="alert" data-testid="remove-agent-unreachable">{{ tr('agentDelete.unreachable') }}</p>
      <label v-if="deletingAgent && !deleteGate.reason" class="delete-credential">
        {{ tr('agentDelete.credential') }}
        <input
          ref="credentialInput" data-testid="remove-agent-credential"
          type="password" autocomplete="off" autocapitalize="off" spellcheck="false" data-1p-ignore data-lpignore="true"
          :disabled="deleteBusy" :aria-invalid="!!credentialError"
          :aria-describedby="credentialError ? 'remove-agent-key-hint remove-agent-credential-error' : 'remove-agent-key-hint'"
          @input="onDeleteKeyInput"
        />
      </label>
      <p v-if="deletingAgent && !deleteGate.reason" id="remove-agent-key-hint" class="delete-note">{{ tr('agentDelete.keyHint') }}</p>
      <p v-if="credentialError" id="remove-agent-credential-error" class="form-error" role="alert" data-testid="remove-agent-credential-error">{{ credentialError }}</p>
      <p v-if="deleteError" class="form-error" role="alert">{{ deleteError }}</p>
      <div class="dialog-actions">
        <button class="ghost" :disabled="deleteBusy" @click="deleteDialog?.close()">{{ tr('studioManagement.text615') }}</button>
        <button class="danger" :disabled="deleteGate.disabled" data-testid="remove-agent-confirm" @click="removeAgent">
          {{ deleteBusy ? tr('studioManagement.text616') : deletingAgent?.resuming ? tr('agentDelete.resume') : tr('studioManagement.text617') }}
        </button>
      </div>
    </dialog>
  </div>
</template>

<style scoped>
/* Tokens only: the shell inherits Paper/Graphite/every skin from the document
   theme instead of pinning its own palette. */
.studio-workbench {
  height: 100dvh;
  width: 100%;
}
.studio-shell {
  height: 100dvh;
  width: 100%;
  background: var(--el-bg-color-page);
  color: var(--el-text-color-primary);
}

/* The login gate lives in components/studio/StudioLogin.vue; what remains
   here is shared by the fallback and the delete dialog. */
.form-error {
  font-size: 0.75rem;
  color: var(--pg-danger-text);
  line-height: 1.7;
  margin: 4px 0 0;
}
.primary {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  border: 0;
  background: var(--pg-solid);
  color: var(--pg-on-solid);
  border-radius: var(--pg-radius-control);
  padding: 11px 18px;
  font: inherit;
  font-size: 0.8125rem;
  font-weight: 550;
  cursor: pointer;
  transition: background var(--pg-transition);
}
.primary:hover {
  background: var(--pg-solid-hover);
}
.primary:disabled {
  opacity: 0.55;
  cursor: wait;
}

/* invalid route */
.studio-wait { height: 100%; }

.studio-fallback {
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  padding: 24px;
  text-align: center;
}
.fallback-logo {
  border-radius: var(--pg-radius-control);
  margin-bottom: 6px;
}
.studio-fallback h1 {
  font-size: 1.25rem;
  margin: 4px 0 2px;
}
.studio-fallback p {
  color: var(--el-text-color-secondary);
  font-size: 0.8125rem;
  margin: 0 0 16px;
}

/* delete confirmation */
.delete-dialog {
  width: min(400px, calc(100vw - 40px));
  box-sizing: border-box;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  padding: 26px;
  color: var(--el-text-color-primary);
  background: var(--el-bg-color);
  box-shadow: var(--el-box-shadow-dark);
}
.delete-dialog::backdrop {
  background: var(--el-mask-color);
}
.delete-glyph {
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  background: var(--el-color-danger-light-9);
  color: var(--pg-danger-text);
  border-radius: var(--pg-radius-control);
  font-size: 1.375rem;
}
.delete-dialog h2 {
  font-size: 1.0625rem;
  margin: 16px 0 8px;
}
.delete-dialog p {
  font-size: 0.8125rem;
  line-height: 1.8;
  color: var(--el-text-color-secondary);
  margin: 0 0 4px;
}
.delete-dialog p.delete-note {
  margin-top: 12px;
  line-height: var(--pg-line-aux);
}
.delete-credential {
  display: grid;
  gap: 7px;
  margin-top: 16px;
  font-size: var(--pg-font-aux);
  font-weight: 550;
}
.delete-credential input {
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  padding: 9px 11px;
  font: inherit;
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
}
.delete-credential input:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 1px;
}
.delete-credential input[aria-invalid="true"] {
  border-color: var(--pg-danger-text);
}
.delete-dialog p.form-error,
.delete-dialog p.delete-note.blocked {
  color: var(--pg-danger-text);
}
.dialog-actions {
  display: flex;
  gap: 10px;
  justify-content: flex-end;
  margin-top: 22px;
}
.dialog-actions button {
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  padding: 9px 15px;
  font: inherit;
  font-size: var(--pg-font-aux);
  font-weight: 550;
  background: var(--el-bg-color);
  color: var(--el-text-color-regular);
  cursor: pointer;
  transition: background var(--pg-transition), border-color var(--pg-transition);
}
.dialog-actions button.ghost:hover {
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
}
.dialog-actions .danger {
  background: var(--pg-danger-text);
  border-color: var(--pg-danger-text);
  color: var(--el-bg-color);
}
.dialog-actions .danger:hover {
  background: color-mix(in srgb, var(--pg-danger-text) 88%, var(--el-text-color-primary));
  border-color: color-mix(in srgb, var(--pg-danger-text) 88%, var(--el-text-color-primary));
}
.dialog-actions button:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
</style>
