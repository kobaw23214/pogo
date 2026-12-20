<script setup lang="ts">
import { studioPath } from '@/agent/studioContext';
import { computed, defineAsyncComponent, h, nextTick, reactive, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { Close, Grid, List, Menu, Plus, Refresh } from '@/components/icons/lineIcons';
import { PgButton, PgIconButton, PgMenu, PgSegmented, PgSkipLink, PgTabs, toast } from '@/components/base';
import StudioPageHead from '@/components/studio/StudioPageHead.vue';
import StudioSearch from '@/components/studio/StudioSearch.vue';
import StudioToolbar from '@/components/studio/StudioToolbar.vue';
import StudioPreferences from '@/components/studio/StudioPreferences.vue';
import MyAccount from '@/components/studio/MyAccount.vue';
import StudioEntrySkeleton from '@/components/studio/StudioEntrySkeleton.vue';
import { createStudioCatalogLoading } from '@/agent/studioEntry';
// Every module but the Agent list is a chunk of its own, fetched when the
// module is first opened (see `opened` below): the first screen is the Agent
// list, and it should not wait for the skill library's document viewer or the
// editor's prompt field.
const InformationLibrary = defineAsyncComponent({
  loader: () => import('@/components/studio/InformationLibrary.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'settings' }),
  delay: 0,
});
const SettingsDialog = defineAsyncComponent({
  loader: () => import('@/components/SettingsDialog.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'settings' }),
  delay: 0,
});
const ComputersPage = defineAsyncComponent({
  loader: () => import('@/components/settings/ComputersPage.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'settings' }),
  delay: 0,
});
const RuntimeEnvironment = defineAsyncComponent({
  loader: () => import('@/components/settings/RuntimeEnvironment.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'settings' }),
  delay: 0,
});
const RoomsPanel = defineAsyncComponent({
  loader: () => import('@/components/rooms/RoomsPanel.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'cards' }),
  delay: 0,
});
const SkillLibrary = defineAsyncComponent({
  loader: () => import('@/components/studio/SkillLibrary.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'cards' }),
  delay: 0,
});
const PluginCenter = defineAsyncComponent({
  loader: () => import('@/components/settings/PluginCenter.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'settings' }),
  delay: 0,
});
const UsagePage = defineAsyncComponent({
  loader: () => import('@/components/studio/UsagePage.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'settings' }),
  delay: 0,
});
const SkillMonitorPanel = defineAsyncComponent({
  loader: () => import('@/components/SkillMonitorPanel.vue'),
  loadingComponent: () => h(StudioEntrySkeleton, { area: 'settings' }),
  delay: 0,
});
// The create/edit dialog brings the prompt editor with it; it is fetched when
// a dialog is first asked for (see editorDialog below).
const AgentEditorDialog = defineAsyncComponent(() => import('@/components/studio/AgentEditorDialog.vue'));
import AgentCard from '@/components/studio/AgentCard.vue';
import DeletingAgentCard from '@/components/studio/DeletingAgentCard.vue';
import HomeSessions from '@/components/studio/HomeSessions.vue';
import { useHomeSessions } from '@/agent/useHomeSessions';
import FirstSteps from '@/components/studio/FirstSteps.vue';
import { firstConversationAgent, firstSteps, readFirstStepsDismissed, writeFirstStepsDismissed, type FirstStepId } from '@/agent/firstSteps';
import PublishDialog from '@/components/studio/PublishDialog.vue';
import StudioSidebar from '@/components/studio/StudioSidebar.vue';
// Types only: these three are the lazy components above.
import type RoomsPanelComponent from '@/components/rooms/RoomsPanel.vue';
import type SkillLibraryComponent from '@/components/studio/SkillLibrary.vue';
import type AgentEditorDialogComponent from '@/components/studio/AgentEditorDialog.vue';
import type { AgentTemplate, DeletingAgent, PlatformAgent, PlatformAgentInput, PlatformCapabilities, PlatformModel } from '@/agent/platformTypes';
import { navigateStudio, platformApi } from '@/api/platform';
import type { ComponentVersion } from '@/api/client';
import { attentionCount, useAssistantAttention } from '@/agent/assistantAttention';
import {
  STUDIO_SECTION_DESCS,
  STUDIO_SECTION_LABELS,
  filterAgents,
  managedChatPath,
  sectionForSettingsSection,
  settingsSectionFor,
  settingsPathForTab,
  studioSettingsTabs,
  studioPathForSection,
  visibleSection,
  visibleSettingsTab,
  type AgentStatusFilter,
  type StudioSection,
  type StudioSettingsSection,
  type StudioSettingsTab,
} from '@/agent/studioPresentation';

/**
 * The Studio's management surface. It owns the shared frame — the rail, the
 * page head, the module body — and renders one module at a time: the Agent
 * catalog, the shared resource libraries (their editor is a full-screen
 * route, not a module), the real SettingsDialog inline for the configuration
 * modules (models, MCP, account, settings), and the Skill library with its
 * monitor. Templates are not a module; they are the creation dialog's
 * starting points.
 *
 * Every page has the same frame (ui-details 36): one head row with the title,
 * a count or a sentence, and at most one solid button; under it, where the
 * page has a list, one toolbar. The pieces are StudioPageHead, StudioToolbar
 * and the base components; a module fills them in and draws no header of its
 * own.
 */
const props = withDefaults(
  defineProps<{
    agents: PlatformAgent[];
    models: PlatformModel[];
    templates: AgentTemplate[];
    loading: boolean;
    catalogReady?: boolean;
    saving: boolean;
    error: string;
    canManage: boolean;
    accountName: string;
    buildVersion?: string;
    buildCommit?: string;
    buildTime?: string;
    componentVersions?: ComponentVersion[];
    /** Whether the users.json account system is on. Without it the account
     *  modules fall back to the Agents page instead of rendering orphans. */
    passwordEnabled: boolean;
    computerUse?: boolean;
    /** The viewer holds the operator grant. canManage is "may manage its own
     *  Agents" (every account); this one gates the workspace modules, the
     *  Skill library and curating templates. */
    isAdmin?: boolean;
    section?: StudioSection;
    settingsTab?: string;
    memoryAgentId?: string;
    /** The viewer's Agents still being deleted, and the one asked to go on now. */
    deleting?: DeletingAgent[];
    resumingId?: string;
  }>(),
  { section: 'agents', passwordEnabled: false, catalogReady: undefined, isAdmin: true, buildVersion: '', buildCommit: '', buildTime: '', deleting: () => [], resumingId: '' },
);

const emit = defineEmits<{
  create: [input: PlatformAgentInput, enterChat: boolean];
  update: [id: string, input: PlatformAgentInput, revision: number];
  remove: [agent: PlatformAgent];
  resumeDelete: [agent: DeletingAgent];
  createTemplate: [input: Omit<AgentTemplate, 'id'>];
  removeTemplate: [id: string];
  refresh: [];
  dismissError: [];
}>();

const { t: tr } = useI18n();
// The group chat module, for the header's "new room" button.
const roomsPanel = ref<InstanceType<typeof RoomsPanelComponent> | null>(null);

/* ---------------------------------- chrome ---------------------------------- */

const navOpen = ref(false);
const computerPanel = ref<InstanceType<typeof ComputersPage> | null>(null);

/** The module that actually renders: the route's section, except that the
 *  account surfaces (账号与安全 / 设置) fall back to the Agents page on a
 *  deployment without the account system — the sidebar does not offer them
 *  there either, so a deep link must not land on an orphaned module. */
const catalogSucceeded = computed(() => props.catalogReady ?? !props.error);
const initialLoading = createStudioCatalogLoading(computed(() => props.loading), catalogSucceeded);
// Until the initial catalog/auth pass settles, false is an unknown permission,
// not proof that the requested account module should become the Agents page.
const activeSection = computed<StudioSection>(() => initialLoading.value || !catalogSucceeded.value
  ? props.section
  : visibleSection(props.section, props.passwordEnabled, props.isAdmin, props.computerUse));

// The app owns the URL (including popstate). Tab selection goes through the
// same navigation guard as a sidebar click; the route is the source of truth.
const settingsTabs = computed(() => studioSettingsTabs(props.isAdmin));
const settingsTab = computed<StudioSettingsTab>({
  get: () => visibleSettingsTab(props.settingsTab, props.isAdmin),
  set: tab => { void navigateStudio(settingsPathForTab(tab)); },
});
const preferenceTabs = computed(() => settingsTabs.value.flatMap(tab =>
  tab.value === 'general' || tab.value === 'runtime' ? [] : [{ value: tab.value, label: tab.label }],
));
// A direct link or Back can select a tab beyond the edge of a phone screen.
const settingsTabBar = ref<HTMLElement | null>(null);
watch([settingsTabBar, settingsTab], ([bar]) => {
  bar?.querySelector('[role="tab"][aria-selected="true"]')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
}, { flush: 'post' });

/** The modules opened so far. A module mounts when it is first shown and
 *  stays mounted, only hidden, after that: its chunk loads on demand, and what
 *  the user left in it (a filter, a half-filled form) is there on return. The
 *  five configuration sections share one SettingsDialog. */
const opened = reactive({ information: false, skills: false, preferences: false, config: false });
// An address this account may not open (an operator's page, opened as an
// ordinary account) shows the Agents page — and says why, once, rather than
// leaving the click without an answer (walkthrough #5).
watch(() => (initialLoading.value || !catalogSucceeded.value ? null : props.section), requested => {
  if (!requested || requested === activeSection.value || activeSection.value !== 'agents' || !props.passwordEnabled) return;
  if (requested === 'computers') { toast(tr('computer.disabled')); return; }
  toast(tr('studioAccess.adminOnly', { page: STUDIO_SECTION_LABELS[requested], home: STUDIO_SECTION_LABELS.agents }));
}, { immediate: true });

watch(() => (initialLoading.value ? null : activeSection.value), section => {
  if (section === 'information' || section === 'skills') opened[section] = true;
  else if (section === 'settings') opened.preferences = true;
}, { immediate: true });

const title = computed(() => STUDIO_SECTION_LABELS[activeSection.value]);
/** What follows the title: a count where the page is a list, one sentence
 *  where it is a form. The row of statistics that used to sit here (ready,
 *  draft, available models) said nothing the list and its filter do not. */
const note = computed(() => {
  // The operator's library counts its skills and may upload; an ordinary
  // account reads the list and gives skills to its Agents in their editor,
  // and is told that rather than "upload and manage" (walk of 2026-11-15, 38).
  if (activeSection.value === 'skills') return props.isAdmin ? skillsSummary.value || STUDIO_SECTION_DESCS.skills : tr('studioAccess.skillsReader');
  // Whose usage the page shows: the account's own, every account's, or the one server's.
  if (activeSection.value === 'usage' && props.isAdmin) return tr(props.passwordEnabled ? 'usage.descAdmin' : 'usage.descServer');
  if (activeSection.value === 'settings' && !props.isAdmin) return tr('studioShell.personalSettingsNote');
  if (activeSection.value !== 'agents') return STUDIO_SECTION_DESCS[activeSection.value];
  if (initialLoading.value) return tr('studioManagement.text574');
  if (!catalogSucceeded.value) return '';
  const count = tr('studioShell.agentCount', { count: props.agents.length }, props.agents.length);
  return props.canManage ? count : `${count} · ${tr('studioManagement.text579')}`;
});

/** Personal tabs never open the deployment configuration. Keep the shared
 *  dialog on its last module while hidden so it does not load general's
 *  privileged stores when returning to a personal page or the Agent list. */
const configVisible = computed(() => !initialLoading.value && (
  ['models', 'mcp', 'account', 'memory'].includes(activeSection.value)
  || (activeSection.value === 'settings' && props.isAdmin && settingsTab.value === 'general')
));
const settingsSection = ref<StudioSettingsSection>('general');
watch(() => configVisible.value ? settingsSectionFor(activeSection.value) : null, section => {
  if (!section) return;
  settingsSection.value = section;
  opened.config = true;
}, { immediate: true });

/** What the configuration page on screen has not saved yet (ui-details 36).
 *  With nothing pending the head is the title and one sentence; with edits
 *  pending it says how many, and offers to drop them or save them. The page
 *  itself counts and saves — the head only shows it and asks. */
const settings = ref<{ savePending(): Promise<unknown>; discardPending(): void } | null>(null);
const pending = ref({ count: 0, saving: false });
const unsaved = computed(() => (configVisible.value ? pending.value.count : 0));

/** The embedded settings pages cross-link between modules (a skill's MCP
    trace, …); the answer is a Studio route change, not local state. */
function onSettingsNavigate(section: Parameters<typeof sectionForSettingsSection>[0]) {
  navigateStudio(section === 'general' ? settingsPathForTab('general') : studioPathForSection(sectionForSettingsSection(section)));
}

/* ------------------------------ agents module ------------------------------ */

const query = ref('');
const statusFilter = ref<AgentStatusFilter>('all');
const viewMode = ref<'grid' | 'list'>('grid');

const statusOptions = computed<{ value: AgentStatusFilter; label: string }[]>(() => [
  { value: 'all', label: tr('studioManagement.text213') },
  { value: 'ready', label: tr('studioManagement.text003') },
  { value: 'draft', label: tr('studioManagement.text004') },
]);
const viewOptions = computed<{ value: 'grid' | 'list'; label: string; icon: typeof Grid }[]>(() => [
  { value: 'grid', label: tr('studioManagement.text592'), icon: Grid },
  { value: 'list', label: tr('studioManagement.text593'), icon: List },
]);

const filtered = computed(() => filterAgents(props.agents, query.value, statusFilter.value));
// What waits on the user in sessions their assistants handed work to
// (agent/assistantAttention.ts): a line above the cards and a mark on each
// Agent's card, for the Agents listed here.
const attention = useAssistantAttention();
const attentionRows = computed(() => attention.agents.value.filter(row => props.agents.some(a => a.id === row.id)));
const attentionByAgent = computed(() => new Map(attentionRows.value.map(row => [row.id, row.count])));
const attentionTotal = computed(() => attentionRows.value.reduce((sum, row) => sum + row.count, 0));
function openAttention(id: string, work: string) {
  const item = attentionRows.value.find(row => row.id === id)?.items.find(item => item.work_id === work);
  if (item) navigateStudio(studioPath(id, item.worker_session_id, { managedChat: true }));
}


function clearFilters() {
  query.value = '';
  statusFilter.value = 'all';
}

// The caller's conversations across Agents (walk of 2026-11-15, items 2 and
// 3): the recent ones above the cards, one click back to each; and while
// something is typed in the search field, the ones it is found in, by name or
// by what was said. Read once the catalog is in: a row needs its Agent.
const {
  recent: homeRecent,
  found: homeFound,
  foundFor: homeFoundFor,
  foundTooLong: homeTooLong,
  searching: homeSearching,
  hasMore: homeHasMore,
  loadingMore: homeLoadingMore,
  moreError: homeMoreError,
  loadMore: loadMoreHomeSessions,
} = useHomeSessions(() => ({
  agents: props.agents,
  active: activeSection.value === 'agents' && !initialLoading.value && catalogSucceeded.value,
  query: query.value,
}));
/** The conversations are on show above the cards, so the cards take a heading too. */
const homeSessionsShown = computed(() => !initialLoading.value && catalogSucceeded.value && props.agents.length > 0 && (!!query.value.trim() || homeRecent.value.length > 0));

/* ------------------------------ dialogs & toast ------------------------------ */

const editor = ref<InstanceType<typeof AgentEditorDialogComponent> | null>(null);
/** Set by the first request for the dialog; from then on it stays mounted. */
const editorWanted = ref(false);
/** The editor dialog, fetched and mounted on first use. */
function editorDialog(): Promise<InstanceType<typeof AgentEditorDialogComponent>> {
  editorWanted.value = true;
  if (editor.value) return Promise.resolve(editor.value);
  return new Promise(resolve => {
    const stop = watch(editor, dialog => {
      if (!dialog) return;
      stop();
      resolve(dialog);
    }, { flush: 'post' });
  });
}
const publishDlg = ref<InstanceType<typeof PublishDialog> | null>(null);
/** Whether the editor dialog is up; the server error shows inside it then. */
const editorOpen = ref(false);

/** The checked-capability catalog. It is deliberately not loaded with the
 *  Agent list: only the admin editor needs it, and every create/edit open
 *  refetches so newly uploaded Skills or MCP changes are visible. */
const capabilities = ref<PlatformCapabilities | null>(null);
const capabilitiesLoading = ref(false);
const capabilitiesError = ref('');
let capabilitiesRequest = 0;

async function loadCapabilities() {
  const request = ++capabilitiesRequest;
  // Clear synchronously before the dialog opens: a stale catalog must never
  // seed an edit's legacy inheritance, and a fetch error must never look like
  // an authoritative empty catalog.
  capabilities.value = null;
  capabilitiesLoading.value = true;
  capabilitiesError.value = '';
  try {
    const catalog = await platformApi.capabilities();
    if (request !== capabilitiesRequest) return;
    capabilities.value = catalog;
  } catch (e) {
    if (request !== capabilitiesRequest) return;
    capabilitiesError.value = (e as Error).message || tr('studioManagement.text582');
  } finally {
    if (request === capabilitiesRequest) capabilitiesLoading.value = false;
  }
}

async function openCreate() {
  if (!props.canManage) return;
  void loadCapabilities();
  editorOpen.value = true;
  const dialog = await editorDialog();
  await nextTick();
  dialog.openCreate(props.agents);
}

async function startEdit(agent: PlatformAgent, addSkills: string[] = []) {
  if (!props.canManage) return;
  void loadCapabilities();
  editorOpen.value = true;
  const dialog = await editorDialog();
  // Propagate the cleared catalog before opening; an older dialog's catalog
  // must not initialize this draft while the fresh request is still pending.
  await nextTick();
  dialog.openEdit(agent, props.agents, addSkills);
}

async function createFromSkills(ids: string[], name: string) {
  if (!props.canManage) return;
  await loadCapabilities();
  if (!capabilities.value) { toast(capabilitiesError.value, { tone: 'error' }); return; }
  editorOpen.value = true;
  (await editorDialog()).openCreate(props.agents, ids, name);
}
/** The admin's conversation preview stays inside the Studio, with a way back;
    the published /a/{id} URL is for visitors and is handed out by 发布与嵌入. */
function enterChat(agent: PlatformAgent) {
  if (agent.status !== 'ready') {
    startEdit(agent);
    return;
  }
  navigateStudio(managedChatPath(agent.id));
}

function showPublish(agent: PlatformAgent) {
  publishDlg.value?.open(agent);
}

/** Back to a draft (walk of 2026-11-15, item 39). An update replaces the
 *  whole definition, so the Agent's own record goes back as it is, with only
 *  its status changed; the server ignores the fields that are not input. */
function unpublish(agent: PlatformAgent) {
  if (!props.canManage || agent.status !== 'ready') return;
  emit('update', agent.id, { ...agent, status: 'draft' }, agent.revision);
}

function onEditorClosed() {
  editorOpen.value = false;
}

/** Called by the parent after a successful create/update. Never on failure. */
function creationSucceeded() {
  editor.value?.close();
  toast(tr('studioManagement.text583'), { tone: 'success' });
  if (activeSection.value !== 'agents') void navigateStudio('/manage');
}
defineExpose({ creationSucceeded });

function onCreate(input: PlatformAgentInput, enterChat: boolean) {
  emit('create', input, enterChat);
}

function onUpdate(id: string, input: PlatformAgentInput, revision: number) {
  emit('update', id, input, revision);
}

/* ------------------------------ first visit ------------------------------ */

// The checklist at the top of the Agent list (ui-details 43). An account's
// "don't show again" is kept in the browser; a deployment without accounts
// has the one visitor.
const firstStepsAccount = computed(() => (props.passwordEnabled ? props.accountName : ''));
const firstStepsDismissedNow = ref(false);
const firstStepsView = computed(() => firstSteps({
  isAdmin: props.isAdmin,
  canManage: props.canManage,
  models: props.models,
  agents: props.agents,
  dismissed: firstStepsDismissedNow.value || readFirstStepsDismissed(firstStepsAccount.value),
}));
/** Shown once the catalog is in: before that, "no model" and "no Agent" are
 *  only what has not arrived yet. */
const firstStepsShown = computed(() => !initialLoading.value && props.catalogReady !== false && !props.error && firstStepsView.value.kind !== 'hidden');

function onFirstStep(step: FirstStepId) {
  if (step === 'model') void navigateStudio('/manage/models');
  else if (step === 'agent') void openCreate();
  else {
    const agent = firstConversationAgent(props.agents);
    if (agent) enterChat(agent);
  }
}

function dismissFirstSteps() {
  firstStepsDismissedNow.value = true;
  writeFirstStepsDismissed(firstStepsAccount.value);
}

/* ------------------------------ skills module ------------------------------ */

const skillsTab = ref<'library' | 'monitor'>('library');
const skillsTabs = computed<{ value: 'library' | 'monitor'; label: string }[]>(() => [
  { value: 'library', label: tr('studioManagement.text603') },
  { value: 'monitor', label: tr('studioManagement.text604') },
]);
const skillsRefreshKey = ref(0);
const skillsPanel = ref<InstanceType<typeof SkillLibraryComponent> | null>(null);
/** How many skills there are, reported by the library once it has loaded. */
const skillsSummary = ref('');

function refreshSkills() {
  // A key remount is the honest refresh for both tabs: SkillsPanel refetches
  // its real catalog and the monitor restarts its own polling gate.
  if (skillsTab.value === 'library') void skillsPanel.value?.reload();
  else skillsRefreshKey.value++;
}

function gotoMcpTrace(traceId: string) {
  // The dedicated Skill page is no longer inside SettingsDialog, but the MCP
  // trace target still is; hand the trace over through the same one-shot key.
  sessionStorage.setItem('pogo:skill-mcp-trace', traceId);
  navigateStudio('/manage/mcp');
}

</script>

<template>
  <div class="studio">
    <!-- The first stop: past the rail to the page (ui-details 45). -->
    <PgSkipLink :label="tr('a11y.skipToContent')" :target="['.studio main.page h1', '.studio main.page']" />
    <StudioSidebar
      :open="navOpen"
      :section="activeSection"
      :agent-count="agents.length"
      :account-name="accountName"
      :password-enabled="props.passwordEnabled"
      :computer-use="props.computerUse"
      :is-admin="props.isAdmin"
      @update:open="navOpen = $event"
    />

    <main class="page" data-region="main">
      <StudioPageHead v-if="activeSection !== 'information'" :title="title" :note="unsaved ? '' : note">
        <template #leading>
          <PgIconButton class="nav-toggle" :label="tr('studioManagement.text584')" :tip="false" @click="navOpen = true"><Menu /></PgIconButton>
        </template>
        <!-- At most one solid button: the page's primary action. -->
        <template v-if="activeSection === 'agents' && canManage" #actions>
          <PgButton variant="solid" data-testid="agents-create" @click="openCreate">
            <template #icon><Plus /></template>{{ tr('studioShell.newAgent') }}
          </PgButton>
        </template>
        <template v-else-if="activeSection === 'skills' && isAdmin && skillsTab === 'library' && !initialLoading" #actions>
          <PgButton variant="solid" data-testid="skills-upload" @click="skillsPanel?.openUpload()">{{ tr('studioShell.uploadSkill') }}</PgButton>
        </template>
        <template v-else-if="activeSection === 'computers' && computerUse" #actions>
          <PgButton variant="solid" :disabled="!computerPanel?.canAdd" data-testid="computer-add" @click="computerPanel?.add()">
            <template #icon><Plus /></template>{{ tr('computer.add') }}
          </PgButton>
        </template>
        <template v-else-if="activeSection === 'rooms'" #actions>
          <PgButton variant="solid" data-testid="rooms-create" @click="roomsPanel?.startCreate()">
            <template #icon><Plus /></template>{{ tr('rooms.create') }}
          </PgButton>
        </template>
        <!-- A configuration page with edits not saved yet: how many, and the
             two things to do about them. -->
        <template v-else-if="unsaved" #actions>
          <span class="unsaved-count" role="status">{{ tr('studioShell.unsavedCount', { count: unsaved }, unsaved) }}</span>
          <PgButton data-testid="settings-discard" :disabled="pending.saving" @click="settings?.discardPending()">{{ tr('studioShell.discard') }}</PgButton>
          <PgButton variant="solid" data-testid="settings-save" :loading="pending.saving" @click="settings?.savePending()">
            {{ pending.saving ? tr('studioShell.saving') : tr('studioShell.save') }}
          </PgButton>
        </template>
      </StudioPageHead>

      <div v-if="error && !editorOpen" class="errorbar" role="alert">
        <span class="errorbar-msg">{{ error }}</span>
        <PgButton size="sm" @click="emit('refresh')">{{ tr('studioManagement.text104') }}</PgButton>
        <PgIconButton :size="28" :label="tr('studioManagement.text055')" @click="emit('dismissError')"><Close /></PgIconButton>
      </div>

      <!-- ── 我的 Agent ───────────────────────────────────────────────── -->
      <section v-show="activeSection === 'agents'" class="page-section">
        <StudioToolbar>
          <StudioSearch v-model="query" :placeholder="tr('homeSessions.search')" />
          <PgSegmented v-model="statusFilter" :options="statusOptions" :label="tr('studioManagement.text589')" />
          <template #end>
            <!-- The list keeps itself current (ui-details 36: search and filter
                 on the left, the view switch on the right, nothing else).
                 Its tips open downward: the toggle sits at the page's top, and
                 an upward bubble would cover the head's action above it. -->
            <PgSegmented v-model="viewMode" class="viewtoggle" :options="viewOptions" :label="tr('studioManagement.text591')" icon-only tip-placement="bottom" />
          </template>
        </StudioToolbar>

        <div class="page-body">
          <div v-if="attentionRows.length" class="attention-banner" role="status" data-testid="assistant-attention-banner">
            <span class="ab-dot" aria-hidden="true" />
            <span class="ab-text">{{ tr('assistantMode.attentionBanner', { n: attentionTotal }) }}</span>
            <span class="ab-agents">
              <template v-for="row in attentionRows" :key="row.id">
                <button v-if="row.items.length === 1" type="button" class="ab-agent" :data-agent-id="row.id" @click="openAttention(row.id, row.items[0]!.work_id)">
                  {{ row.name }}<span class="ab-n">{{ row.count }}</span>
                </button>
                <PgMenu v-else :label="row.name" :items="row.items.map(item => ({ key: item.work_id, label: item.title || item.worker_session_id, hint: String(attentionCount(item)) }))" @select="key => openAttention(row.id, key)">
                  <template #trigger="{ props: bind }">
                    <button v-bind="bind" type="button" class="ab-agent" :data-agent-id="row.id">{{ row.name }}<span class="ab-n">{{ row.count }}</span></button>
                  </template>
                </PgMenu>
              </template>
            </span>
          </div>

          <!-- First visit: the next thing to do, above the list. -->
          <FirstSteps v-if="firstStepsShown" class="first-steps-slot" :view="firstStepsView" @act="onFirstStep" @dismiss="dismissFirstSteps" @retry="emit('refresh')" />

          <!-- The recent conversations, or the ones the search finds. -->
          <HomeSessions
            v-if="homeSessionsShown"
            :query="query"
            :recent="homeRecent"
            :found="homeFound"
            :found-for="homeFoundFor"
            :searching="homeSearching"
            :too-long="homeTooLong"
            :has-more="homeHasMore"
            :loading-more="homeLoadingMore"
            :more-error="homeMoreError"
            :load-more="loadMoreHomeSessions"
          />
          <h2 v-if="homeSessionsShown" class="section-heading">{{ tr('homeSessions.agents') }}</h2>

          <!-- Agents being deleted stay here, faded, until they are gone; one
               whose deletion stopped can be asked to go on (agent_purge.go). -->
          <div v-if="!initialLoading && deleting.length" class="cards deleting-cards" :class="viewMode" data-testid="deleting-agents">
            <DeletingAgentCard
              v-for="d in deleting"
              :key="d.id"
              :agent="d"
              :layout="viewMode"
              :busy="resumingId === d.id"
              @resume="(agent) => emit('resumeDelete', agent)"
            />
          </div>

          <div v-if="initialLoading" role="status" :aria-label="tr('studioManagement.text574')" aria-busy="true">
            <StudioEntrySkeleton area="cards" class="agent-catalog-skeleton" :class="viewMode" />
          </div>

          <!-- No Agent yet. While the checklist is up it already says so, with
               the one button; the outline of the missing card waits its turn. -->
          <template v-else-if="catalogReady !== false && !error && !agents.length">
            <div v-if="!firstStepsShown" class="empty">
              <h2>{{ tr('studioManagement.text594') }}</h2>
              <p>{{ tr('studioManagement.text595') }}</p>
              <div class="empty-actions">
                <PgButton v-if="canManage" variant="solid" @click="openCreate">
                  <template #icon><Plus /></template>{{ tr('studioManagement.text596') }}
                </PgButton>
              </div>
            </div>
          </template>

          <!-- A search with conversations above: one quiet line, not the
               empty block that would push them out of sight. -->
          <p v-else-if="catalogReady !== false && !error && !filtered.length && query.trim()" class="agents-none" role="status">{{ tr('studioManagement.text597') }}</p>
          <div v-else-if="catalogReady !== false && !error && !filtered.length" class="empty small">
            <h2>{{ tr('studioManagement.text597') }}</h2>
            <p>{{ tr('studioManagement.text598') }}</p>
            <div class="empty-actions">
              <PgButton @click="clearFilters">{{ tr('studioManagement.text599') }}</PgButton>
            </div>
          </div>

          <div v-else class="cards" :class="viewMode">
            <AgentCard
              v-for="a in filtered"
              :key="a.id"
              :agent="a"
              :can-manage="canManage"
              :layout="viewMode"
              :class="{ 'needs-you': attentionByAgent.has(a.id) }"
              :data-attention="attentionByAgent.has(a.id) ? tr('assistantMode.attentionCard', { n: attentionByAgent.get(a.id) }) : undefined"
              @open="enterChat"
              @edit="startEdit"
              @publish="showPublish"
              @remove="(agent) => emit('remove', agent)"
            />
            <!-- The way to a new Agent is the last card of the list (ui-details 30). -->
            <button v-if="canManage && viewMode === 'grid'" type="button" class="card-new" data-testid="agents-create-card" @click="openCreate">
              <el-icon class="card-new-icon" aria-hidden="true"><Plus /></el-icon>
              <span class="card-new-title">{{ tr('agentCard.newCard.title') }}</span>
              <span class="card-new-hint">{{ tr('agentCard.newCard.hint') }}</span>
            </button>
          </div>
        </div>
      </section>


      <section v-show="activeSection === 'information'" class="page-body information-module" :aria-label="tr('studioManagement.text600')">
        <!-- The library draws its own head (StudioPageHead, ui-details 47): its
             two buttons act on the folder it has open. -->
        <h1 v-if="activeSection === 'information' && (initialLoading || !opened.information)" class="pg-sr-only">{{ tr('studioManagement.text600') }}</h1>
        <div v-if="initialLoading" role="status" :aria-label="tr('common.loading')" aria-busy="true"><StudioEntrySkeleton area="settings" /></div>
        <InformationLibrary v-else-if="opened.information" :active="activeSection === 'information'" :agents="agents"><template #navigation><PgIconButton class="nav-toggle" :label="tr('studioManagement.text584')" :tip="false" @click="navOpen = true"><Menu /></PgIconButton></template></InformationLibrary>
      </section>

      <!-- ── 技能：技能库 + 调用监控 ──────────────────────────────────── -->
      <section v-show="activeSection === 'skills'" class="page-body skills-module" :aria-label="title">
        <div v-if="initialLoading" role="status" :aria-label="tr('common.loading')" aria-busy="true"><StudioEntrySkeleton area="cards" /></div>
        <template v-else-if="opened.skills">
          <div class="module-tabs">
            <PgTabs id="skills" v-model="skillsTab" :tabs="skillsTabs" :label="tr('studioManagement.text602')" />
            <PgIconButton :size="28" :label="tr('studioManagement.text586')" tip-placement="bottom" @click="refreshSkills"><Refresh /></PgIconButton>
          </div>

          <div v-if="skillsTab === 'library'" id="skills-panel-library" class="skills-holder" role="tabpanel" aria-labelledby="skills-tab-library">
            <SkillLibrary :key="`library-${skillsRefreshKey}`" ref="skillsPanel" :can-manage="isAdmin" :agents="canManage ? agents : []" @create="createFromSkills" @add-to="(id, agent) => startEdit(agent, [id])" @open-agent="(agent) => startEdit(agent)" @summary="skillsSummary = $event" />
          </div>
          <div v-else id="skills-panel-monitor" class="monitor-holder" role="tabpanel" aria-labelledby="skills-tab-monitor">
            <SkillMonitorPanel :key="`monitor-${skillsRefreshKey}`" :active="true" @show-mcp-trace="gotoMcpTrace" />
          </div>
        </template>
      </section>

      <section v-if="activeSection === 'computers'" class="page-body" :aria-label="title">
        <StudioEntrySkeleton v-if="initialLoading" area="settings" />
        <ComputersPage v-else-if="computerUse && catalogSucceeded" ref="computerPanel" :key="accountName" />
      </section>

      <section v-if="activeSection === 'plugins'" class="page-body" :aria-label="title">
        <StudioEntrySkeleton v-if="initialLoading" area="settings" />
        <PluginCenter v-else-if="isAdmin && catalogSucceeded" />
      </section>

      <!-- ── 群聊：和"我的 Agent"同样的页边距和宽度 ─────────────────── -->
      <section v-if="activeSection === 'rooms'" class="page-body">
        <RoomsPanel ref="roomsPanel" :agents="agents" />
      </section>

      <!-- ── 配置模块：真实设置内容，内联而非弹窗 ────────────────────── -->
      <!-- An ordinary account's own page (walkthrough #5). -->
      <section v-if="activeSection === 'me'" class="page-body module" :aria-label="title">
        <MyAccount :account-name="accountName" />
      </section>

      <!-- Every account's usage, and an administrator's quotas (parity item 7). -->
      <section v-if="activeSection === 'usage'" class="page-body module" :aria-label="title">
        <div v-if="initialLoading" role="status" :aria-label="tr('common.loading')" aria-busy="true"><StudioEntrySkeleton area="settings" /></div>
        <UsagePage v-else />
      </section>

      <section v-show="activeSection !== 'agents' && activeSection !== 'skills' && activeSection !== 'plugins' && activeSection !== 'computers' && activeSection !== 'information' && activeSection !== 'rooms' && activeSection !== 'me' && activeSection !== 'usage'" class="page-body module config-module">
        <div v-if="initialLoading" role="status" :aria-label="tr('common.loading')" aria-busy="true"><StudioEntrySkeleton area="settings" /></div>
        <template v-else>
          <div v-if="activeSection === 'settings'" ref="settingsTabBar" class="module-tabs">
            <PgTabs id="settings" v-model="settingsTab" :tabs="settingsTabs" :label="title" />
          </div>
          <!-- Keep personal forms mounted on return, including an unsaved
               notification draft. Only the selected panel takes any space. -->
          <template v-if="opened.preferences">
            <div
              v-for="tab in preferenceTabs"
              v-show="activeSection === 'settings' && settingsTab === tab.value"
              :id="`settings-panel-${tab.value}`"
              :key="tab.value"
              class="preferences-holder"
              role="tabpanel"
              :aria-labelledby="`settings-tab-${tab.value}`"
              tabindex="0"
            >
              <StudioPreferences
                :section="tab.value"
                :build-version="props.buildVersion"
                :build-commit="props.buildCommit"
                :build-time="props.buildTime"
                :component-versions="props.componentVersions"
              />
            </div>
          </template>
          <div
            v-if="opened.config && (isAdmin || settingsSection === 'memory')"
            v-show="configVisible"
            :id="settingsSection === 'general' ? 'settings-panel-general' : undefined"
            class="config-holder"
            :role="settingsSection === 'general' ? 'tabpanel' : undefined"
            :aria-labelledby="settingsSection === 'general' ? 'settings-tab-general' : undefined"
            :tabindex="settingsSection === 'general' ? 0 : undefined"
          >
            <SettingsDialog
              ref="settings"
              :model-value="configVisible"
              embedded
              :section="settingsSection"
              :memory-agent-id="memoryAgentId"
              :memory-agents="agents"
              @saved="emit('refresh')"
              @navigate-section="onSettingsNavigate"
              @pending="pending = $event"
            />
          </div>
          <div
            v-if="activeSection === 'settings' && isAdmin"
            v-show="settingsTab === 'runtime'"
            id="settings-panel-runtime"
            class="preferences-holder"
            role="tabpanel"
            aria-labelledby="settings-tab-runtime"
            tabindex="0"
          >
            <RuntimeEnvironment v-if="settingsTab === 'runtime' && catalogSucceeded" />
          </div>
        </template>
      </section>
    </main>

    <AgentEditorDialog
      v-if="editorWanted"
      ref="editor"
      :models="models"
      :templates="templates"
      :capabilities="capabilities"
      :capabilities-loading="capabilitiesLoading"
      :capabilities-error="capabilitiesError"
      :saving="saving"
      :error="editorOpen ? error : ''"
      :templates-read-only="!isAdmin"
      @create="onCreate"
      @update="onUpdate"
      @create-template="emit('createTemplate', $event)"
      @remove-template="emit('removeTemplate', $event)"
      @dismiss-error="emit('dismissError')"
      @retry-capabilities="loadCapabilities"
      @closed="onEditorClosed"
    />
    <PublishDialog ref="publishDlg" :can-manage="canManage" @unpublish="unpublish" />
  </div>
</template>

<style scoped>
/* The Studio styles against the theme tokens only — Paper and Graphite (and
   every borrowed skin) inherit it whole, because nothing here names a colour
   the theme did not provide. */
.studio {
  display: flex;
  height: 100dvh;
  min-height: 0;
  /* The workspace frame never joins the content pane's scrolling. Clip
     overflow here as well as in .page so changing form heights cannot
     create a second, document-level scroll range beside the sidebar. */
  overflow: hidden;
  overflow: clip;
  background: var(--el-bg-color-page);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

/* The rail sits on paper; everything to its right is one sheet of canvas —
   head, toolbar and list — with hairlines between its parts (ui-details 36). */
.page {
  flex: 1;
  min-width: 0;
  min-height: 0;
  height: 100dvh;
  /* Inner bodies own scrolling. Sticky descendants use their own scroll
     panes (.skills-holder, .lib-body, .settings-nav / .settings-pane). */
  overflow: clip;
  display: flex;
  flex-direction: column;
  background: var(--el-bg-color);
}

/* Only a narrow screen needs a button to bring the rail in. */
.page .nav-toggle {
  display: none;
}

/* "2 changes not saved": the amber of something waiting, not the red of
   something wrong. */
.unsaved-count {
  margin-right: 4px;
  color: var(--pg-warning-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  white-space: nowrap;
}

.errorbar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0 24px 12px;
  padding: 8px 8px 8px 12px;
  border: 1px solid var(--el-color-danger-light-7);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-danger-light-9);
  color: var(--pg-danger-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.errorbar-msg {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}

/* A page with a toolbar: the toolbar stays, the list under it scrolls. */
.page-section {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

/* The content region scrolls; the head, the toolbar and the rail do not. */
.page-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 20px 24px 40px;
}
.page-body.information-module {
  display: flex;
  flex-direction: column;
  padding: 0;
  overflow: hidden;
}
.page-body.information-module > :deep(.information-library) {
  flex: 1;
  min-height: 0;
  height: 100%;
  max-height: none;
}
.page-body.module {
  padding: 0;
  display: flex;
  flex-direction: column;
}
.page-body.module > * {
  flex: 1;
  min-height: 0;
}
.page-body.config-module {
  min-width: 0;
  overflow: hidden;
}
/* One selected panel fills the space below the tabs. The content scrolls
   inside that panel; the page head, tabs and Studio frame stay in place. */
.page-body.module > .preferences-holder {
  min-width: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.config-holder {
  display: flex;
  min-width: 0;
  overflow: hidden;
}
.config-holder > :deep(.settings-dialog-embed) {
  flex: 1;
  min-width: 0;
}
.page-body.skills-module {
  padding: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

/* The tabs' own bottom line stops at the page margin; this one carries it
   edge to edge, and the refresh button rides above it. */
.module-tabs,
.page-body.module > .module-tabs {
  flex: none;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 0 24px;
  box-shadow: inset 0 -1px 0 var(--el-border-color-lighter);
}
.module-tabs > :first-child {
  flex: 1 1 auto;
  min-width: 0;
}
.skills-holder,
.monitor-holder {
  flex: 1;
  min-width: 0;
  min-height: 0;
}
.skills-holder {
  overflow-x: hidden;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.monitor-holder {
  overflow-x: hidden;
  overflow-y: auto;
  padding: 20px 24px 40px;
  box-sizing: border-box;
}

.attention-banner {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 10px;
  margin: 0 0 16px;
  padding: 8px 12px;
  border: 1px solid var(--el-color-warning-light-5);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  color: var(--el-text-color-primary);
}
.ab-dot {
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--el-color-warning);
}
.ab-text {
  font-weight: 600;
}
.ab-agents {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.ab-agent {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 240px;
  padding: 2px 4px 2px 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-full);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  cursor: pointer;
}
.ab-agent:hover {
  border-color: var(--el-color-warning);
}
.ab-n {
  min-width: 18px;
  padding: 0 5px;
  border-radius: var(--pg-radius-full);
  background: var(--el-color-warning-light-8);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
  text-align: center;
}
.cards :deep(.card.needs-you) {
  border-color: var(--el-color-warning-light-3);
}
.cards :deep(.card.needs-you)::after {
  content: attr(data-attention);
  position: absolute;
  top: -10px;
  left: 16px;
  padding: 0 8px;
  border: 1px solid var(--el-color-warning-light-5);
  border-radius: var(--pg-radius-full);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
  white-space: nowrap;
  pointer-events: none;
}

.cards.grid,
.agent-catalog-skeleton.grid {
  display: grid;
  /* Three cards per row at most, however wide the window — wider cards carry
     more of each Agent's story than a fifth narrow column would. The max()
     floor keeps cards readable on narrower panes, where the fill drops to
     two columns, then one, on its own. */
  grid-template-columns: repeat(auto-fill, minmax(max(300px, calc((100% - 32px) / 3)), 1fr));
  gap: 16px;
}
.cards.deleting-cards {
  margin-bottom: 16px;
}
.cards.list,
.agent-catalog-skeleton.list {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.agent-catalog-skeleton.grid,
.agent-catalog-skeleton.list {
  padding: 0;
}
@media (min-width: 721px) {
  .agent-catalog-skeleton.list :deep(.entry-card) {
    display: grid;
    grid-template-columns: minmax(0, 1.4fr) minmax(0, 1.8fr) auto;
    align-items: center;
    gap: 16px;
    min-height: 0;
    padding: 13px 16px;
  }
  .agent-catalog-skeleton.list :deep(.entry-card-head) {
    min-width: 0;
    margin-bottom: 0;
  }
  .agent-catalog-skeleton.list :deep(.entry-card > .entry-line:not(:first-of-type):not(:last-child)) {
    display: none;
  }
  .agent-catalog-skeleton.list :deep(.entry-card > .entry-line:last-child) {
    width: 96px;
    height: 30px;
    border-radius: var(--pg-radius-tag);
  }
}

/* Above the cards when the conversations are above them: the conversations'
   heading's twin (HomeSessions.vue). */
.section-heading {
  margin: 0 0 10px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}
.agents-none {
  margin: 0;
  padding: 10px 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

/* The first-visit checklist sits above the list, on the list's left edge. */
.first-steps-slot {
  margin-bottom: 20px;
}

/* Empty states: no illustration, one line of help and the one next action.
   The dashed line is the outline of the card that is not there yet — the only
   thing dashes are used for. */
.empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
  padding: 72px 24px 80px;
  border: 1px dashed var(--el-border-color);
  border-radius: var(--pg-radius-bubble);
}
.empty.small {
  padding: 48px 24px 52px;
}
.empty h2 {
  margin: 0 0 8px;
  font-size: var(--pg-font-body);
  font-weight: 600;
  line-height: 1.5rem;
}
.empty p {
  margin: 0 0 20px;
  color: var(--el-text-color-regular);
  max-width: 380px;
}
.empty-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  justify-content: center;
}

/* The last card of the list: a dashed outline, the one place a dashed line
   is used (ui-details 36), for "add a card here". */
.card-new {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-height: 164px;
  padding: 16px;
  /* Board 30: the same line a pointed-at card takes, dashed. */
  border: 1px dashed color-mix(in srgb, var(--el-border-color-dark), var(--el-border-color-darker));
  border-radius: var(--pg-radius-bubble);
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  cursor: pointer;
  transition: border-color var(--pg-dur-fast) var(--pg-ease), background-color var(--pg-dur-fast) var(--pg-ease);
}
.card-new:hover { border-color: var(--el-text-color-secondary); background: var(--pg-chrome-hover); }
.card-new-icon { font-size: 1.25rem; }
.card-new-title { font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 500; }
.card-new-hint { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }

@media (max-width: 860px) {
  .page .nav-toggle {
    display: inline-flex;
  }
  .errorbar {
    margin: 0 16px 12px;
  }
  .page-body {
    padding: 16px 16px 32px;
  }
  .page-body.module {
    padding: 0;
  }
  .module-tabs {
    padding: 0 16px;
  }
  .monitor-holder {
    padding: 16px 16px 24px;
  }
  .viewtoggle {
    display: none;
  }
}
</style>
