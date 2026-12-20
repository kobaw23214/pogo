<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import RoomBar from "@/components/rooms/RoomBar.vue";
import RoomCreateDialog from "@/components/rooms/RoomCreateDialog.vue";
import { ChevronDown, ChevronLeft, Compose, Menu, More, Server } from "@/components/icons/lineIcons";
import AgentAvatar from "@/components/AgentAvatar.vue";
import AgentMentionIcon from "@/components/AgentMentionIcon.vue";
import WorkspaceChip from "@/views/agent/WorkspaceChip.vue";
import EmptySuggestions from "@/views/agent/EmptySuggestions.vue";
import ImmersiveChatControls from "@/components/ImmersiveChatControls.vue";
import MinimizedSessionBar from "@/components/MinimizedSessionBar.vue";
import DockArea from "@/components/DockArea.vue";
import Unreachable from "@/components/Unreachable.vue";
import ConnectionBar from "@/components/ConnectionBar.vue";
import TokenGate from "@/components/TokenGate.vue";
import WorkspacePicker from "@/components/WorkspacePicker.vue";
import AnswerFilePicker from "@/components/AnswerFilePicker.vue";
import AssistantModeSwitch from "@/components/assistant/AssistantModeSwitch.vue";
import SuperWorkChip from "@/components/SuperWorkChip.vue";
import MemberAgentLabel from "@/components/MemberAgentLabel.vue";
import AssistantWorkbench from "@/components/assistant/AssistantWorkbench.vue";
import AssistantWelcome from "@/components/assistant/AssistantWelcome.vue";
import AssistantSessionPeek from "@/components/assistant/AssistantSessionPeek.vue";
import BackgroundBashPanel from "@/components/BackgroundBashPanel.vue";
import ShareDialog from "@/components/ShareDialog.vue";
import { computed, defineAsyncComponent, nextTick, ref, watch } from "vue";
import { useEventListener, useResizeObserver } from "@vueuse/core";
import { announce, forgetAnnounced } from "@/agent/announcer";
import { focusOnItsWay } from "@/a11y/regions";
import { runEndOf, runEndVoice } from "@/agent/runVoice";
import { retryText } from "@/agent/retryText";
import { PgMenu, PgSkipLink, type PgMenuEntry } from "@/components/base";
import type { AssistantView } from "@/agent/assistantMode";
import { sessionDisplayName } from "@/agent/superAssistantName";
import { vToolbar } from "@/a11y/toolbar";
import { token } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import { wanting, wantedPlace } from "@/components/web-services/attention";
import AgentDialogs from "@/views/agent/AgentDialogs.vue";
import AgentSidebar from "@/views/agent/AgentSidebar.vue";
import AgentConversation from "@/views/agent/AgentConversation.vue";
import AgentComposer from "@/views/agent/AgentComposer.vue";
import { provideAgentPage } from "@/agent/page/context";
import { useAgentPage } from "@/agent/page/useAgentPage";

// A sheet of the dock like those in DockArea, which mounts it when it is first
// opened: its code, and the editors that come with it, are fetched then.
const TaskCenterDialog = defineAsyncComponent(() => import("@/components/TaskCenterDialog.vue"));

// Studio previews and published links mount this same Pogo workbench. The
// classic "/" workbench passes no Agent binding. The session list and
// the browser's session/dock memory are scoped to the one bound Agent (see
// agent/studioContext.ts for the persistence policy); the workspace itself —
// files, dock panels and terminal — remains the signed-in user's shared one.
// Models, Skills and MCP are resolved from each conversation's Agent binding.
const props = defineProps<{ studioAgentId?: string; managedChat?: boolean; embedded?: boolean }>();
const page = useAgentPage(props);
provideAgentPage(page);
// Dive owns the chat area even before the first message.
const welcomeShown = computed(() => page.welcomeShown.value && !page.dive.active.value);
const {
  studioAgentId, isStudio, managedChat, embedded, studioAgent, superAgent, studioError, stream, t,
  delegatedUiError, canUse, sessions, studioToolRevision, studioCapabilityRevision, studioToolPending,
  pickerModels, cwd, workspacePath, workspaceLabel, copyWorkspacePath, current, roomMe, roomsAvailable,
  creatingRoom, currentRoom, leaveCurrentRoom, roomFrom, openCreatedRoom, studioEntryLoading, personalAssistant,
  cancelPendingAnswerFile, mainEl, immersiveChatId, immersive, browserImmersive, browserFullscreen,
  immersiveTitle, activeSheet, internalWorkflowSelection, hubMaximized, workflowImmersiveRequested,
  workflowWorkspaceOpen, workflowCanvasActive, floatingConversationActive, activeConversation, chatMinimized,
  chatVisible, restoreVisible, chatAnimating, chatMotionPhase, chatManipulating, floatingChatStyle,
  workflowConversationOpen, setWorkflowConversationOpen, hubActiveTab, visibleHubTabs, browserClosingTabIds,
  browserMutationBusy, browserRestoreError, browserRestoring, fileOfficeView, toggleImmersive, officeOpened,
  toggleBrowserFullscreen, reconcileBrowserState, recoverBrowser, selectHubTab, selectActiveSheet, addHubTab,
  reopenBrowserTab, claimHTMLBrowserCapability, openCurrentHTMLPreviewBrowser, openHTMLPreviewBrowser,
  openWebsiteBrowser, renameHubTab, navigateHubTab, closeHubTab, liveTabs, panels, hubAt,
  timeline, conversationLoading, busy, immersiveAttention, busyIds, openRoomAgent, tokenRejected, authPassword,
  isAdmin, gated, loadDelegatedPage, backToStudio, retryStudio, answerFileNavigation,
  answerFileChoice, pageAgentTitle, pageAgentMember, pickerOpen, onCreateWorkspace, importInput,
  onImportFile, shareOpen, shareLink, scheduleOpen, bashPanelOpen, bashPanelMaximized, bashSessionId, backgroundTasks, backgroundCount,
  openTaskSheet, taskCommandFocus, assistantLayout, modeShown,
  assistantWaiting, assistantActive, workflowActionsForTurn, assistantSwitching, assistantPeek, peekRef, peekAssistantSession,
  expandAssistantPeek, assistantPeekRoom, assistantPeekTitle, peekHTMLPreviewScope, modeSliding, modeArriving, modeSwapShows,
  switchMode, assistantModeAvailable, requestWorkflowImmersive, openSentinelSession, openSentinelFile,
  onPanelIntent, onPanelDraft, informationInserting, insertDockInformation, insertShortcut, onOfficeReference, onElementPick,
  suggest, flash, roomViewer, referenceWorkspaceFile, openFolderInTree, dockWorkspace, phone, collapsed, expandSidebar,
  collapseSidebar, sidebarEl, startNewSession, statusOf
} = page;
// Bound by ref="..." in the template, which the type checker does not count as a use.
void [mainEl, importInput, peekRef];
const assistantPeekRoomRole = computed(() => sessions.value.find(session => session.id === assistantPeek.value)?.room?.my_role);
const assistantPeekPreviewScope = computed(() => assistantPeek.value ? peekHTMLPreviewScope(assistantPeek.value) : null);

// Phone-wide (board 13): the top bar is three things — the menu, the name, a
// new conversation — and the session list is a drawer over the page. What the
// bar had no room for (back, the mode switch, the workspace) is in a menu
// under the name. The account assistant goes straight back to Studio.
const drawerUp = computed(() => phone.value && !collapsed.value && !assistantLayout.value && !personalAssistant.value);
// The right panel's sheet lies over the page when the window is too narrow
// for both (DockArea's "covering"): the sidebar and the conversation under it
// are then inert, so Tab does not go where nothing can be seen.
const dockCovering = ref(false);
// Where the right-hand panels' buttons are drawn phone-wide: in the drawer,
// or — assistant mode has no drawer — in the sheet its session strip opens,
// which is that mode's own way on a narrow window (a strip under the top bar,
// a sheet over the page). While a session is open beside the assistant the
// sheet is not on the page; the buttons wait in the (hidden) drawer. The
// account assistant keeps the rail at the right edge on a phone too.
const railTarget = computed(() => !phone.value || personalAssistant.value ? null
  : assistantLayout.value && !assistantPeek.value ? "#pg-assistant-panels" : "#pg-drawer-panels");
// Phone-wide the top bar keeps the menu, the name and a new conversation (board 13), and a fourth button
// only while the Web services want the person (ui-details 66): a version waits for them (the count at its
// corner), or one failed (a red dot at the other). It goes straight there: to the one service, or the list.
const phoneWeb = computed(() => {
  const panel = page.webPanel;
  if (!phone.value || !railTarget.value || panel.support.value !== "on") return null;
  const { confirm, failed } = panel.marks.value;
  if (!confirm && !failed) return null;
  const parts = [confirm ? t("webServicePanel.rail.confirm", { n: confirm }, confirm) : "", failed ? t("webServicePanel.rail.failed", { n: failed }, failed) : ""];
  return { confirm, failed, label: [t("webServicePanel.title"), ...parts.filter(Boolean)].join(t("webServicePanel.separator")) };
});
function openPhoneWeb() {
  const panel = page.webPanel;
  panel.reveal(wantedPlace(wanting(panel.items.value)));
}
const phoneMenuBtn = ref<HTMLButtonElement | null>(null);
const phoneBackBtn = ref<HTMLButtonElement | null>(null);
// The conversation column's width, for the reading column's 80 percent (board 04; see .chat).
const chatEl = ref<HTMLElement | null>(null);
useResizeObserver(chatEl, (entries) => {
  const width = entries[0]?.contentRect.width;
  if (width) chatEl.value?.style.setProperty("--pg-chat-width", `${Math.round(width)}px`);
});
const phoneTitleMenu = computed<PgMenuEntry[]>(() => {
  const groups: PgMenuEntry[][] = [];
  if (isStudio && (managedChat || superAgent.value) && !personalAssistant.value) groups.push([{ key: "back", label: t("uiCoverage.app.backToStudio"), icon: ChevronLeft }]);
  if (managedChat && studioAgentId && assistantModeAvailable.value) {
    groups.push([
      { heading: t("assistantMode.modeLabel") },
      { key: "mode:assistant", label: t("assistantMode.modeAssistant"), checked: modeShown.value === "assistant" },
      { key: "mode:session", label: t("assistantMode.modeSession"), checked: modeShown.value === "session" },
    ]);
  }
  if ((!isStudio || managedChat) && workspacePath.value) {
    groups.push([
      { heading: t("agentView.topbar.workspaceOf", { name: workspaceLabel.value }) },
      { key: "ws:copy", label: t("agentView.topbar.copyPath") },
      { key: "ws:files", label: t("agentView.topbar.openFiles") },
    ]);
  }
  return groups.flatMap((group, i) => (i ? [{ separator: true } as PgMenuEntry, ...group] : group));
});
function onPhoneTitleMenu(key: string) {
  if (key === "back") backToStudio();
  else if (key.startsWith("mode:")) void switchMode(key.slice(5) as AssistantView);
  else if (key === "ws:copy") void copyWorkspacePath();
  else if (key === "ws:files") selectActiveSheet("files");
}
// The drawer takes focus when it opens and gives it back to the button that
// opened it, unless focus has already gone somewhere on the page. The drawer
// is hidden while shut, and in the frame it opens its buttons can still count
// as hidden: a focus that did not take is tried again on the next frame.
async function focusWhenShown(el: HTMLElement | null | undefined) {
  for (let tries = 0; el && tries < 4; tries++) {
    el.focus({ preventScroll: true });
    if (document.activeElement === el) return;
    await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
  }
}
watch(drawerUp, async (up) => {
  await nextTick();
  if (up) {
    await focusWhenShown(sidebarEl.value?.querySelector<HTMLElement>(".srow.active .srow-open, .new-row"));
    return;
  }
  // A step that said where focus goes next (a copy: its box) is waiting for
  // the page behind the drawer, which was inert until now: focus is its.
  if (focusOnItsWay()) return;
  const at = document.activeElement;
  if (!at || at === document.body || sidebarEl.value?.contains(at)) await focusWhenShown(phoneMenuBtn.value ?? phoneBackBtn.value);
});
// Esc shuts the drawer from wherever focus is — unless the key was for
// something else: a field that used it (cancelling a rename, clearing the
// search), or a menu or dialog lying over the drawer, which goes first.
useEventListener(document, "keydown", (event: KeyboardEvent) => {
  if (event.key !== "Escape" || !drawerUp.value || event.defaultPrevented) return;
  const target = event.target instanceof Element ? event.target : null;
  if (target?.closest("[role=dialog], [role=alertdialog], [role=menu], .el-overlay, .el-popper")) return;
  if (document.querySelector(".pg-menu, .el-overlay:not([style*='display: none']) .el-dialog")) return;
  if (target instanceof HTMLInputElement && target.value) return;
  void collapseSidebar();
});
// A panel opened from the drawer (or the menu under the name) closes back to
// the page with nothing focused: focus goes to the button the way in started
// from — or, in assistant mode, to its sheet when that is what the panel lay
// over.
watch(activeSheet, async (sheet, before) => {
  if (sheet || !before || !phone.value) return;
  await nextTick();
  // Focus is lost when it is on the page body, or still on the panel's own
  // close button, which is leaving with the panel.
  const at = document.activeElement;
  if (at && at !== document.body && (!at.closest("[data-region='panel']") || at.matches(".rail-btn"))) return;
  const sheetBack = document.querySelector<HTMLElement>("[data-testid='assistant-sessions'] .wb-back");
  await focusWhenShown(sheetBack && sheetBack.offsetParent ? sheetBack : phoneMenuBtn.value ?? phoneBackBtn.value ?? document.querySelector<HTMLElement>("[data-testid='phone-title']"));
});

// Keyboard and screen reader (ui-details 45, 46). The page's areas carry
// data-region for F6 (a11y/regions.ts); the first stop skips to the
// composer; the conversation's name is the page's h1, for a reader.
const SKIP_TO_COMPOSER = [".compose-col .input-card textarea", ".compose-col .input-card [contenteditable=true]"];
const COMPOSER_ENTRY = SKIP_TO_COMPOSER.join(", ");
const sessionTitle = computed(() => sessionDisplayName(studioAgent.value, sessions.value.find((s) => s.id === current.value)?.title ?? "", t).trim() || t("agentView.sidebar.newSession"));
// Opening an Agent is said once, like any other milestone.
watch(studioEntryLoading, (loading) => { if (loading) announce(t("uiCoverage.app.openingAgent")); }, { immediate: true });
// A run is said twice (ui-details 46): politely when it starts, and when it
// ends — politely when it is done, at once when it stopped on an error or a
// limit (agent/runVoice.ts). Nothing in between: not the steps, not the answer
// as it is written; the lines inside a turn are read where they stand and do
// not announce on their own (conv-events' d95d3c0c). A provider being retried
// is said at the first attempt only.
const say = (key: string, values: Record<string, unknown> = {}, count?: number) => (count === undefined ? t(key, values) : t(key, values, count));
let retrySaid = false;
let runSession: string | null = null;
// Another conversation on show: what the page said for the last one is no
// repeat of what this one will say (a run here starts with its own 正在运行).
watch(() => stream.displaySessionId.value, (now, before) => { if (now !== before) forgetAnnounced(); });
watch(busy, (running, was) => {
  if (running && !was) {
    runSession = stream.displaySessionId.value;
    if (!stream.retry.value) retrySaid = false;
    announce(t("a11y.voiceRunning"));
  }
  if (!running && was) {
    retrySaid = false;
    // Leaving a session while it runs is not its end.
    if (stream.switching.value || stream.displaySessionId.value !== runSession) return;
    void nextTick(() => {
      const exchanges = page.exchanges.value;
      const voice = runEndVoice(say, runEndOf(stream.run.value.end_reason, exchanges[exchanges.length - 1]));
      if (voice) announce(voice.text, { now: voice.now });
    });
  }
});
watch(() => stream.retry.value, (retry) => {
  if (!retry || retrySaid) return;
  retrySaid = true;
  announce(retryText(retry));
});
// A compaction asked for here and done: its card said it started, and goes
// when it succeeds — a line in the conversation takes its place, which says
// nothing on its own. So the page says it ended. One that could not be done
// keeps its card, which says why (components/CompactionCard.vue).
watch(() => page.compaction.value, (now, before) => {
  if (now || before?.state !== "running" || before.sessionId !== page.current.value) return;
  const latest = stream.compactions.value[stream.compactions.value.length - 1];
  const result = latest?.before ? t("agentView.compact.result", { before: latest.before }) : "";
  announce(result ? `${t("agentView.compact.doneTitle")}：${result}` : t("agentView.compact.doneTitle"));
});
</script>

<template>
  <!-- Studio's hard gate is reserved for an Agent that failed to load.
       Ordinary entry keeps the workbench frame visible and fills its data
       regions with skeletons until the selected snapshot is known. -->
  <div v-if="isStudio && studioError" class="studio-gate">
    <div class="studio-gate-card">
      <span class="studio-gate-eyebrow">{{ managedChat ? "AGENT STUDIO" : "POGO" }}</span>
      <h1>{{ t("uiCoverage.app.agentUnavailable") }}</h1>
      <p>{{ studioError }}</p>
      <div class="studio-gate-actions">
        <button v-if="managedChat" class="studio-gate-btn" @click="backToStudio">{{ t("uiCoverage.app.backToStudio") }}</button>
        <button class="studio-gate-btn primary" @click="retryStudio">{{ t("common.retry") }}</button>
      </div>
    </div>
  </div>
  <div v-else class="shell" :class="{ 'browser-immersive': browserImmersive, 'hub-max': (hubMaximized && activeSheet === 'hub' || bashPanelMaximized && activeSheet === 'tasks') && !browserImmersive, 'workflow-workspace': workflowCanvasActive, 'workflow-conversation-open': workflowCanvasActive && workflowConversationOpen, 'agent-embedded': embedded, 'agent-surface': isStudio, 'mode-sliding': modeSliding, 'mode-arriving-session': modeArriving === 'to-session', 'mode-arriving-assistant': modeArriving === 'to-assistant' }" :aria-busy="studioEntryLoading || undefined">
    <!-- Announce milestones or entry loading, never the streaming transcript. -->
    <PgSkipLink :label="t('a11y.skipToComposer')" :target="SKIP_TO_COMPOSER" />
    <ShareDialog v-if="canUse('sharing')" v-model="shareOpen" :path="shareLink?.url" :session-id="current" />
    <AgentSidebar v-if="!personalAssistant" data-region="sessions" role="navigation" :aria-label="t('a11y.regionSessions')" :inert="dockCovering || undefined" />
    <!-- Phone-wide: what the open drawer lies over; a tap on it shuts the drawer. -->
    <Transition name="drawer-scrim">
      <div v-if="drawerUp" class="drawer-scrim" aria-hidden="true" data-testid="drawer-scrim" @click="collapseSidebar" />
    </Transition>

    <main :id="immersiveChatId" ref="mainEl" v-show="!floatingConversationActive || chatVisible" class="main" :class="{ 'floating-chat': floatingConversationActive, manipulating: chatManipulating, 'chat-animating': chatAnimating, 'assistant-layout': assistantLayout, 'assistant-peeking': assistantLayout && !!assistantPeek }" :data-chat-motion="chatMotionPhase" :data-testid="workflowCanvasActive ? 'workflow-conversation-overlay' : undefined" :inert="(floatingConversationActive && chatMinimized) || drawerUp || dockCovering" :aria-hidden="floatingConversationActive && chatMinimized ? true : undefined" :style="floatingChatStyle" :aria-label="floatingConversationActive ? t('immersiveBrowser.chat') : undefined" data-region="conversation">
      <h1 class="pg-sr-only">{{ sessionTitle }}</h1>
      <header v-if="floatingConversationActive" class="immersive-chat-head" tabindex="0" v-tip="t('immersiveBrowser.move')" :aria-label="t('immersiveBrowser.move')" aria-describedby="immersive-chat-help" @pointerdown="activeConversation.begin($event)" @keydown="activeConversation.adjustKey($event)">
        <span id="immersive-chat-help" class="sr-only">{{ t(workflowCanvasActive ? 'agentWorkflow.switchFloatingFocus' : 'immersiveBrowser.switchFocus') }} · {{ t('immersiveBrowser.exitTip') }}</span>
        <span class="immersive-status-dot" :class="{ working: busy, attention: immersiveAttention }" aria-hidden="true" />
        <div class="immersive-chat-title"><strong>{{ immersiveTitle }}</strong><span>{{ t(immersiveAttention ? 'immersiveBrowser.attention' : busy ? 'immersiveBrowser.working' : 'immersiveBrowser.ready') }}</span></div>
        <ImmersiveChatControls :controls-id="immersiveChatId" :minimize-tip="workflowCanvasActive ? t('agentWorkflow.minimizeConversationTip') : undefined" @minimize="activeConversation.minimize" @exit="activeConversation.exit()" />
      </header>
      <!-- The shortcut cards open from the composer's plus menu (detail 45),
           where saving the draft as a card is the panel's last row: the tab
           that floated at the column's edge, and its own small "+", are gone. -->
      <!-- One stop, ← → inside (ui-details 45; a11y/toolbar.ts). -->
      <header v-show="!floatingConversationActive" class="topbar" :class="{ phone }" role="toolbar" :aria-label="t('a11y.topBar')" v-toolbar>
        <!-- Phone-wide (board 13): the menu, the name, a new conversation. -->
        <template v-if="phone">
          <button v-if="personalAssistant" ref="phoneBackBtn" type="button" class="phone-btn" :aria-label="t('uiCoverage.app.backToStudio')" @click="backToStudio">
            <ChevronLeft width="20" height="20" />
          </button>
          <button v-else-if="!assistantLayout" ref="phoneMenuBtn" type="button" class="phone-btn" :aria-label="t('agentView.topbar.openMenu')" :aria-expanded="!collapsed" data-testid="phone-menu" @click="expandSidebar">
            <Menu width="20" height="20" />
          </button>
          <span v-else class="phone-btn-gap" aria-hidden="true" />
          <PgMenu v-if="phoneTitleMenu.length" :items="phoneTitleMenu" placement="bottom-start" :width="260" :label="t('agentView.topbar.titleMenu', { name: pageAgentTitle || sessionTitle })" @select="onPhoneTitleMenu">
            <template #trigger="{ props: menu }">
              <button v-bind="menu" type="button" class="phone-title" :aria-label="t('agentView.topbar.titleMenu', { name: pageAgentTitle || sessionTitle })" data-testid="phone-title">
                <AgentMentionIcon v-if="personalAssistant" class="super-assistant-icon" />
                <AgentAvatar v-else-if="studioAgent" :icon="studioAgent.icon" :color="studioAgent.color" :size="22" :radius="6" :glyph="14" />
                <span class="phone-name">{{ pageAgentTitle || sessionTitle }}</span>
                <ChevronDown class="phone-caret" />
              </button>
            </template>
          </PgMenu>
          <span v-else class="phone-title">
            <AgentMentionIcon v-if="personalAssistant" class="super-assistant-icon" />
            <AgentAvatar v-else-if="studioAgent" :icon="studioAgent.icon" :color="studioAgent.color" :size="22" :radius="6" :glyph="14" />
            <span class="phone-name">{{ pageAgentTitle || sessionTitle }}</span>
          </span>
          <button v-if="phoneWeb" type="button" class="phone-btn phone-web" :aria-label="phoneWeb.label" data-testid="phone-web-services" @click="openPhoneWeb">
            <Server class="phone-web-icon" />
            <span v-if="phoneWeb.confirm" class="phone-web-count" aria-hidden="true">{{ phoneWeb.confirm > 99 ? "99+" : phoneWeb.confirm }}</span>
            <span v-if="phoneWeb.failed" class="phone-web-dot" aria-hidden="true" />
          </button>
          <!-- Not in the assistant: there is no session to start there, and the
               wide top bar has no such button either (ux walkthrough #9). -->
          <button v-if="!superAgent && !assistantLayout" type="button" class="phone-btn" :aria-label="t('agentView.sidebar.newSession')" :disabled="studioEntryLoading" data-testid="phone-new" @click="startNewSession">
            <Compose width="20" height="20" />
          </button>
          <span v-else class="phone-btn-gap" aria-hidden="true" />
        </template>
        <template v-else>
        <!-- Published/embed pages identify the Agent without management links. -->
        <div v-if="isStudio" class="studio-context">
          <button
            v-if="managedChat || superAgent"
            class="studio-back"
            v-tip="t('uiCoverage.app.backToStudio')"
            :aria-label="t('uiCoverage.app.backToStudio')"
            @click="backToStudio"
          >
            <ChevronLeft width="16" height="16" />
          </button>
          <span class="studio-agent" v-tip="pageAgentTitle">
            <template v-if="studioAgent">
              <AgentMentionIcon v-if="personalAssistant" class="super-assistant-icon" />
              <AgentAvatar v-else :icon="studioAgent.icon" :color="studioAgent.color" :size="22" :radius="6" :glyph="14" />
              <MemberAgentLabel v-if="pageAgentMember" :name="pageAgentTitle" :member="pageAgentMember" />
              <span v-else class="studio-agent-name">{{ pageAgentTitle }}</span>
            </template>
            <StudioEntrySkeleton v-else area="agent" />
          </span>
          <SuperWorkChip v-if="personalAssistant" :busy="busy" />
          <AssistantModeSwitch v-if="managedChat && studioAgentId && assistantModeAvailable" :mode="modeShown" :waiting="assistantWaiting"
            :active="assistantActive" :busy="assistantSwitching" @select="switchMode" />
        </div>
        <!-- The workspace by name (board 08); the full path is in its popover.
             When the bar is narrow it moves into "more". -->
        <template v-if="(!isStudio || managedChat) && workspacePath">
          <span class="topbar-ws"><WorkspaceChip :path="workspacePath" :label="workspaceLabel" @open-files="selectActiveSheet('files')" @copy="copyWorkspacePath" /></span>
          <el-dropdown class="topbar-more" trigger="click" placement="bottom-end" @command="(cmd: string) => cmd === 'files' ? selectActiveSheet('files') : copyWorkspacePath()">
            <button type="button" class="topbar-more-btn" v-tip="t('agentView.sidebar.more')" :aria-label="t('agentView.sidebar.more')">
              <el-icon><More /></el-icon>
            </button>
            <template #dropdown>
              <el-dropdown-menu>
                <el-dropdown-item disabled class="topbar-more-ws">{{ t("agentView.topbar.workspaceOf", { name: workspaceLabel }) }}</el-dropdown-item>
                <el-dropdown-item command="copy">{{ t("agentView.topbar.copyPath") }}</el-dropdown-item>
                <el-dropdown-item command="files">{{ t("agentView.topbar.openFiles") }}</el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
        </template>
        </template>
      </header>
      <RoomBar
        v-if="currentRoom && !assistantLayout && !floatingConversationActive"
        :room="currentRoom"
        :me="roomMe"
        :present="stream.present.value"
        :driver="stream.run.value.driver"
        :busy="busy"
        :page-agent="studioAgentId"
        @changed="room => (currentRoom = room)"
        @left="leaveCurrentRoom()"
        @dissolved="leaveCurrentRoom(t('roomMembers.dissolved'))"
        @open-agent="openRoomAgent"
      />

      <div v-if="flash" class="notice" :class="{ bad: flash.kind === 'error' }">{{ flash.text }}</div>
      <div v-if="stream.policyReverted.value" class="notice">
        {{ t("agentView.notice.policyReverted", { reason: stream.policyReverted.value }) }}
      </div>
      <!-- The connection, as one thin bar above the conversation (board 17).
           A model request being retried, and a run that did not finish, are
           said at the end of the turn they happened in (RunNotice). -->
      <ConnectionBar :connected="stream.connected.value" :switching="stream.switching.value" :attached="!!current" :outage="stream.outage.value" @reconnect="stream.retryNow()" />

      <!-- Conversation above, composer below: a plain vertical stack. -->
      <div ref="chatEl" class="chat" :class="{ welcome: welcomeShown }">
      <AgentConversation />

      <AgentComposer data-region="composer" :data-region-entry="COMPOSER_ENTRY" role="region" :aria-label="t('a11y.regionComposer')" />
      <EmptySuggestions v-if="welcomeShown" />
      <!-- Assistant mode's right column (the Agent's sessions) and its
           empty-window welcome, both laid over the chat column so the
           conversation markup stays as it is. -->
      <AssistantSessionPeek v-if="assistantLayout && assistantPeek" ref="peekRef" class="assistant-workbench-col assistant-peek-col"
        :agent-id="studioAgentId" :session-id="assistantPeek" :workflow-actions-for-turn="workflowActionsForTurn" :title="assistantPeekTitle" :room="assistantPeekRoom" :room-role="assistantPeekRoomRole"
        :me="roomMe" :agent-name="studioAgent?.name ?? ''" :html-preview-scope="assistantPeekPreviewScope" @close="assistantPeek = null" @expand="expandAssistantPeek" />
      <AssistantWorkbench v-else-if="assistantLayout" class="assistant-workbench-col"
        :agent-id="studioAgentId" :enabled="!studioEntryLoading" :sessions="sessions" :busy-ids="busyIds" :status-of="statusOf" @open="peekAssistantSession" />
      <AssistantWelcome v-if="assistantLayout && !conversationLoading && !stream.switching.value && !modeSwapShows && !timeline.length" class="assistant-welcome-layer"
        :agent-name="studioAgent?.name ?? ''" @suggest="suggest" />
      </div>
      <button v-if="floatingConversationActive" class="immersive-chat-resize" v-tip="t('immersiveBrowser.resize')" :aria-label="t('immersiveBrowser.resize')" @pointerdown="activeConversation.begin($event, true)" @keydown="activeConversation.adjustKey($event, true)"><svg width="12" height="12" viewBox="0 0 12 12" aria-hidden="true"><path d="M3 10l7-7M7 10l3-3" stroke="currentColor"/></svg></button>
    </main>

    <MinimizedSessionBar v-if="floatingConversationActive && restoreVisible" :title="immersiveTitle" :controls-id="immersiveChatId"
      :events="stream.progressEvents.value" :busy="busy" :attention="immersiveAttention" :disconnected="stream.unreachable.value"
      @restore="activeConversation.restore()" @exit="activeConversation.exit()" />

    <!-- The dock is a sheet container docked on the right at full height:
         workspace files, skills, and the hub — a browser-style tab strip
         holding the shell, each registered -web-panel, and every subagent
         transcript opened from the timeline. -->
    <DockArea
      v-if="(!isStudio || studioAgent) && (canUse('workspaces') || canUse('terminal'))"
      data-region="panel"
      @covering="dockCovering = $event"
      :rail-target="railTarget"
      :sidebar-element="sidebarEl"
      :inert="drawerUp || undefined"
      :immersive="browserImmersive"
      :fullscreen="browserFullscreen"
      :fullscreen-available="immersive.fullscreenAvailable"
      :active="activeSheet"
      :tabs="visibleHubTabs"
      :browser-busy="browserMutationBusy"
      :browser-closing-tab-ids="browserClosingTabIds"
      :browser-restoring="browserRestoring"
      :browser-restore-error="browserRestoreError"
      :panels="panels"
      :active-tab="hubActiveTab"
      :live-tabs="liveTabs"
      :at="hubAt"
      :maximized="activeSheet === 'tasks' ? bashPanelMaximized : hubMaximized"
      :items="timeline"
      :workspace="dockWorkspace"
      :session-id="current"
      :file-revision="stream.workspaceRevision.value"
      :studio-bound="isStudio"
      :tool-revision="studioToolRevision"
      :capability-revision="studioCapabilityRevision"
      :tools-pending="studioToolPending"
      :agent-id="studioAgentId || undefined"
      :agent-name="studioAgent?.name ?? ''"
      :workflow-selection="internalWorkflowSelection"
      :workflow-conversation-open="workflowConversationOpen"
      :workflow-immersive="workflowImmersiveRequested"
      @update:workflow-immersive="requestWorkflowImmersive"
      :shortcuts-disabled="isDelegatedEmbed"
      :information-busy="informationInserting"
      @insert-shortcut="insertShortcut"
      @insert-information="insertDockInformation"
      @office-reference="onOfficeReference"
      :show-background-tasks="!isDelegatedEmbed"
      :background-count="backgroundCount"
      @update:active="selectActiveSheet"
      @update:active-tab="selectHubTab"
      @navigate-file="cancelPendingAnswerFile.value"
      :referenceable-files="canUse('attachments') && !roomViewer"
      @reference-file="referenceWorkspaceFile"
      @open-folder="openFolderInTree"
      @open-sentinel-file="openSentinelFile"
      @close-tab="closeHubTab"
      @update:maximized="hubMaximized = $event"
      @workflow-workspace="workflowWorkspaceOpen = $event"
      @workflow-conversation="setWorkflowConversationOpen"
      @update:immersive="toggleImmersive"
      @file-office-editing="fileOfficeView = $event"
      @office-opened="officeOpened"
      @fullscreen="toggleBrowserFullscreen"
      @intent="onPanelIntent"
      @draft="onPanelDraft"
      @pick="onElementPick"
      @add-tab="addHubTab"
      @rename-tab="renameHubTab"
      @navigate-tab="navigateHubTab"
      @browser-state="reconcileBrowserState"
      @browser-recover="recoverBrowser"
      @browser-reopen="reopenBrowserTab"
      @open-html-browser="openHTMLPreviewBrowser"
      @open-website-browser="openWebsiteBrowser"
      @open-current-html-browser="openCurrentHTMLPreviewBrowser"
      @claim-html-capability="claimHTMLBrowserCapability"
    >
      <template #tasks>
        <BackgroundBashPanel
          v-model="bashPanelOpen"
          v-model:maximized="bashPanelMaximized"
          :session-id="bashSessionId"
          :shell-tasks="backgroundTasks"
          :focus-command="taskCommandFocus"
          @shell-updated="stream.acceptShellTask"
        />
      </template>
      <template #automations>
        <TaskCenterDialog
          v-if="canUse('schedules') && studioAgentId"
          v-model="scheduleOpen"
          :agent-id="studioAgentId"
          :agent-name="studioAgent?.name"
          :agents="studioAgent ? [studioAgent] : []"
          :session-id="current"
          :models="pickerModels"
          :is-admin="isAdmin"
          @open-task="openTaskSheet"
          @open-sentinel="openSentinelSession"
        />
      </template>
    </DockArea>

    <WorkspacePicker v-if="canUse('workspaces') && pickerOpen" :cwd="cwd" @create="onCreateWorkspace" @close="pickerOpen = false" />
    <RoomCreateDialog v-if="roomsAvailable" v-model="creatingRoom" :agent-id="studioAgentId" :from="roomFrom" @created="openCreatedRoom" />
    <AnswerFilePicker :choice="answerFileChoice" @choose="answerFileNavigation.choose" @close="answerFileNavigation.cancel" />
    <!-- The import "dialog" is a bare file picker; importSession remembers
         the workspace of the conversation on screen, where the import lands. -->
    <input
      v-if="!isDelegatedEmbed"
      ref="importInput"
      type="file"
      accept=".md,.markdown,.json"
      class="sr-only"
      tabindex="-1"
      aria-hidden="true"
      :aria-label="t('agentView.sidebar.importSession')"
      @change="onImportFile"
    />

    <AgentDialogs />

    <!-- An embedded page whose parent's sign-in lapsed has nothing to show
         until it is signed in again. An ordinary outage is the connection
         bar above the conversation, which leaves the page readable. -->
    <Unreachable
      v-if="isDelegatedEmbed && gated"
      :outage="{ attempts: 1, gaveUp: true, message: delegatedUiError || t('uiCoverage.app.parentSignInExpired') }"
      @retry="loadDelegatedPage()"
    />

    <!-- No usable token: the API answers 401 by design, so the page gives way
         to the token gate until one is entered (see client.ts setToken). -->
    <TokenGate v-if="gated && !isDelegatedEmbed" :rejected="tokenRejected && (!isStudio || !!token)" :password="authPassword" :published="isStudio && !managedChat" />
  </div>
</template>

<style scoped lang="scss">
/* The standard visually-hidden-but-announced clip, for the status region. */
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
  border: 0;
}

.shell {
  position: relative;
  display: flex;
  height: 100dvh;
  /* clip, not hidden. hidden still makes a scroll container: nothing shows a
     scrollbar, but scrollIntoView and focus() scroll it whenever anything
     inside sticks out, and the top bar slides off the window. clip cuts the
     same way and cannot be scrolled at all. (hidden stays for a browser that
     does not know clip.) */
  overflow: hidden;
  overflow: clip;
  background: var(--el-bg-color-page);

  /* While the hub is maximized it owns the whole post-sidebar area and the
     conversation underneath is fully covered — but a zero-width flex child
     still paints its positioned pieces (sticky bar, notices) through the
     sheet, so it leaves the layout entirely until the dock shrinks back. */
  &.hub-max .main {
    display: none;
  }
}

.sidebar {
  /* 260 wide, on its own ground, with one light line down its right side
     (board 00). */
  width: 260px;
  flex: 0 0 260px;
  border-right: 1px solid var(--el-border-color-lighter);
  /* Both states are absolute layers inside. No overflow: hidden here: while
     collapsing, the full layer keeps its 260px box and slides out to the
     left of the 56px-wide aside (collapseSidebar) — clipping would cut that
     ghost off. In the steady collapsed state the full layer is opacity: 0 +
     pointer-events: none, so nothing leaks visually or interactively. */
  position: relative;
  /* Paper, one step below the conversation's white. That surface step is what
     separates chrome from content here; the border beside it only has to be
     strong enough to hold the edge while the sidebar is sliding. */
  background: var(--el-bg-color-page);
  /* No width transition here, on purpose: width/flex-basis are layout
     properties, so animating them re-lays out the whole page every frame —
     and the unvirtualized conversation re-wraps with it while the rail's
     ResizeObserver forces a synchronous layout read on top. That was the
     visible stutter on expand. The slide in both directions is a
     transform-only WAAPI animation (expandSidebar/collapseSidebar); the
     layout itself flips instantly. */

  &.collapsed {
    width: 56px;
    flex-basis: 56px;
  }
}

:deep(.room-line-found) .bubble,
:deep(.room-line-found) .shared-file {
  outline: 2px solid var(--el-color-warning);
  outline-offset: 2px;
  transition: outline-color var(--pg-dur-slow) var(--pg-ease);
}

/* The workspace chip (board 08) and, when the bar is narrow, the "more" menu
   that takes its place: under 560px the chip folds away and nothing overlaps. */
.topbar-ws {
  display: inline-flex;
  min-width: 0;
}

.topbar-more {
  display: none;
  margin-left: auto;
}

.topbar-more-btn {
  display: inline-grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  cursor: pointer;

  .el-icon {
    font-size: 1rem;
  }

  &:hover {
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }
}

@container topbar (max-width: 560px) {
  .topbar-ws {
    display: none;
  }

  .topbar-more {
    display: inline-flex;
  }
}

/* ── Agent Studio context ─────────────────────────────────────────────────
   The topbar's left side at /a/{id}: the way back to Agent Studio and the
   bound Agent's name in its own color. "/" never renders these. */
.studio-context {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}

/* The way back is an icon (board 08); its name is the tip and the label. */
.studio-back {
  display: inline-grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  cursor: pointer;
  flex: none;
  transition: background var(--pg-transition), color var(--pg-transition);

  /* 16, as boards 00 and 08 draw the bar's own icons (the tool row's and the
     rail's are the 18s). */
  .el-icon {
    font-size: 1rem;
  }

  &:hover {
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }
}

/* The Agent: its avatar and its name, the name giving way first. */
.studio-agent {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  font-size: 0.875rem;
  line-height: 1.375rem;
  font-weight: 600;
  color: var(--el-text-color-primary);
  white-space: nowrap;
}

.studio-agent-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

.super-assistant-icon {
  flex: none;
  margin-inline: 3px;
  font-size: 1rem;
}

/* Agent failures replace the workbench; ordinary loading never reaches this gate. */
.studio-gate {
  height: 100dvh;
  display: grid;
  place-items: center;
  background: var(--el-bg-color-page, #f7f8fc);
  padding: 24px;
  box-sizing: border-box;
}

.studio-gate-card {
  width: min(430px, 100%);
  text-align: center;

  h1 {
    font-size: 1.3125rem;
    margin: 14px 0 10px;
    color: var(--el-text-color-primary);
  }

  p {
    font-size: 0.8125rem;
    line-height: 1.9;
    color: var(--el-text-color-secondary);
    margin: 0 0 8px;
  }
}

.studio-gate-eyebrow {
  font-size: var(--pg-font-note);
  font-weight: 650;
  letter-spacing: 2.5px;
  color: var(--el-text-color-secondary);
}

.studio-gate-actions {
  display: flex;
  gap: 12px;
  justify-content: center;
  margin-top: 22px;
}

.studio-gate-btn {
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  padding: 9px 16px;
  font: inherit;
  font-size: 0.75rem;
  background: var(--el-bg-color);
  color: var(--el-text-color-regular);
  cursor: pointer;

  &.primary {
    background: var(--pg-solid);
    border-color: var(--pg-solid);
    color: var(--pg-on-solid);
  }
}

/* A working row is marked by the breathing dot beside its title (SessionPulse)
   and says "运行中" to a screen reader. The title itself is left alone: the
   sheen that used to cross it was a second drawing of the same fact. */

.ws-tag {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 0 5px;
  border-radius: 3px;
  background: var(--el-fill-color);
  max-width: 110px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;

  .el-icon {
    font-size: var(--pg-font-note);
    flex: 0 0 auto;
  }
}

.main {
  position: relative;
  flex: 1;
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

/* 48 high (board 08); a container, so the workspace can fold into "more"
   by the bar's own width rather than the window's. */
.topbar {
  container: topbar / inline-size;
  display: flex;
  align-items: center;
  gap: 12px;
  box-sizing: border-box;
  height: 48px;
  padding: 0 16px;
  border-bottom: 1px solid var(--el-border-color-lighter);
  background: var(--el-bg-color);
  font-size: 0.75rem;
}

.notice {
  padding: 7px 20px;
  font-size: 0.75rem;
  color: var(--pg-warning-text);
  background: var(--el-color-warning-light-9);
  border-bottom: 1px solid color-mix(in srgb, var(--el-color-warning) 18%, transparent);

  &.bad {
    color: var(--pg-danger-text);
    background: var(--el-color-danger-light-9);
    border-bottom-color: color-mix(in srgb, var(--el-color-danger) 18%, transparent);
  }
}

.chat {
  // Both the transcript and composer measure this column, after either side
  // panel takes its space (board 04). Its width comes from a ResizeObserver
  // (--pg-chat-width, set in the script) rather than container units: a size
  // container is the containing block of every position: fixed thing inside
  // it, and the phone's confirmation sheet, the menus and a full-window block
  // must cover the window, not this column. Until the first measurement it
  // is a width that gives the measure the page had before (840).
  --pg-conversation-gutters: 56px;
  --pg-composer-gutters: 50px;
  --pg-chat-w: var(--pg-chat-width, 1050px);
  --pg-measure: clamp(min(var(--pg-chat-w) - var(--pg-conversation-gutters), 720px), calc(var(--pg-chat-w) * 0.8), 1200px);
  --pg-measure-wide: min(var(--pg-chat-w) - var(--pg-composer-gutters), calc(var(--pg-measure) + 48px));
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--el-bg-color);
}

/* The empty page (board 09): welcome, composer and suggestions together in the
   middle; the first message turns this off and the composer is back at the
   bottom. */
.chat.welcome {
  justify-content: center;
  padding-bottom: 6vh;

  > .conv-wrap {
    flex: 0 0 auto;
  }
}

/* Assistant mode: the session panel holds the right of the chat column, the
   conversation and composer keep their own measure to its left, and an empty
   window shows the assistant's welcome instead of the starter cards. */
.main.assistant-layout {
  --assistant-panel-width: 340px;
}
.main.assistant-layout .chat {
  position: relative;
  padding-right: var(--assistant-panel-width);
}
.assistant-workbench-col {
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  width: var(--assistant-panel-width);
}
/* A session opened beside the conversation takes a wider column. */
.main.assistant-layout.assistant-peeking {
  --assistant-panel-width: min(560px, 46%);
}
.assistant-welcome-layer {
  position: absolute;
  top: 0;
  left: 0;
  right: var(--assistant-panel-width);
  bottom: 190px;
}

/* The column that comes with the new mode (the session list on the left, the
   assistant's session column on the right) eases in from its own side, only
   once the switch has begun: started any earlier, the column that leaves
   would show at the animation's first frame (invisible) in the picture the
   transition starts from, and blink out. */
.shell.mode-arriving-session .sidebar {
  animation: mode-side-in-left var(--pg-dur-slow) var(--pg-ease);
}
.shell.mode-arriving-assistant .assistant-workbench-col {
  animation: mode-side-in-right var(--pg-dur-slow) var(--pg-ease);
}
@keyframes mode-side-in-left {
  from { opacity: 0; transform: translate3d(-14px, 0, 0); }
}
@keyframes mode-side-in-right {
  from { opacity: 0; transform: translate3d(14px, 0, 0); }
}
@media (prefers-reduced-motion: reduce) {
  .shell.mode-arriving-session .sidebar,
  .shell.mode-arriving-assistant .assistant-workbench-col {
    animation: none;
  }
}
@media (max-width: 900px) {
  .main.assistant-layout,
  .main.assistant-layout.assistant-peeking {
    --assistant-panel-width: 0px;
  }
  /* No room beside the conversation: the session column is a strip above it
     that opens the list as a sheet (AssistantWorkbench, ui-details 13)… */
  .main.assistant-layout .chat {
    padding-top: 45px;
  }
  .assistant-workbench-col {
    bottom: auto;
    left: 0;
    width: auto;
    height: 45px;
  }
  .assistant-welcome-layer {
    top: 45px;
  }
  /* …and an opened session lies over the whole page. */
  .assistant-workbench-col.assistant-peek-col {
    display: flex;
    position: fixed;
    inset: 0;
    width: auto;
    height: auto;
    z-index: 40;
  }
}

.conv-wrap {
  flex: 1;
  min-height: 0;
  position: relative;
  display: flex;
  flex-direction: column;
}

.empty {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-ui);
  line-height: 1.7;
  padding: 48px 0 24px;
  text-align: center;
}

.ask-skill {
  width: 100%;
}

/* A harness nudge (soft-cap checkpoint, todo nudge): one quiet system line,
   icon + muted small text — it must not read as something anyone typed. */
.sys-notice {
  display: flex;
  align-items: baseline;
  gap: 6px;
  margin: 4px 0;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);

  .nico {
    font-size: var(--pg-font-note);
    flex: 0 0 auto;
    position: relative;
    top: 1px;
  }

  .ntext {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
}

/* The confirm dialogs render in place (not teleported), so scoped styles
   reach them; :deep() is for the el-dialog chrome itself. */
:deep(.confirm-dialog) {
  border-radius: var(--pg-radius-card);

  .el-dialog__header {
    display: none; // the body carries its own head
  }

  .el-dialog__body {
    padding: 18px 20px 4px;
  }

  .el-dialog__footer {
    padding: 10px 20px 16px;
  }
}

/* The chip quick-look: the bar carries the file's name and close, the body
   the local rendering — image, PDF frame, spreadsheet, or code. */
:deep(.chip-preview-dialog) {
  border-radius: var(--pg-radius-card);
  max-width: 94vw;

  .el-dialog__header {
    display: none;
  }

  .el-dialog__body {
    height: 74vh;
    padding: 0;
  }
}

/* Immersion changes only geometry: the browser, draft and live transcript keep
   their original DOM nodes and subscriptions. App dialogs remain above this. */
.shell[data-immersive-motion] :deep(.dock) {
  /* The compositor moves live surfaces. Their real layout reaches the final
     size once, so the remote viewport does not follow intermediate widths. */
  transition: none;
}
.shell.browser-immersive {
  position: fixed;
  inset: 0;
  z-index: 100;
  height: 100dvh;
  display: block;

  > .sidebar { display: none; }
}
.shell:is(.browser-immersive, .workflow-workspace) {
  > .main.floating-chat {
    container-type: inline-size;
    container-name: pogo-floating-chat;
    position: fixed;
    z-index: 120;
    display: flex;
    min-width: 0;
    min-height: 0;
    border: 1px solid color-mix(in srgb, var(--el-text-color-primary) 16%, transparent);
    border-radius: var(--pg-radius-bubble);
    overflow: hidden;
    background: var(--el-bg-color);
    box-shadow: 0 20px 72px #0004, 0 3px 12px #0002;
    .compose-col:not(.dive-active) { flex: 0 1 auto; width: 100%; box-sizing: border-box; padding: 8px 12px 10px; max-height: calc(100% - 48px); overflow: visible; }
    .chat { --pg-conversation-gutters: 36px; --pg-composer-gutters: 24px; }
    .notice { padding: 7px 16px; }
    &.manipulating { user-select: none; }
  }
}
.immersive-chat-head {
  display: flex;
  align-items: center;
  gap: 10px;
  flex: 0 0 auto;
  min-height: 60px;
  padding: 0 13px 0 18px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  cursor: grab;
  touch-action: none;
  user-select: none;
  &:active { cursor: grabbing; }
  &:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -3px; }
}
.immersive-chat-title {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  strong { font-size: 0.8125rem; font-weight: 550; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  > span { font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
}
@container pogo-floating-chat (max-width: 400px) {
  .immersive-chat-head { flex-wrap: wrap; gap: 10px; padding: 12px 14px; }
  .immersive-chat-title { flex-basis: calc(100% - 24px); }
  .immersive-chat-actions { flex-basis: 100%; }
  .shell:is(.browser-immersive, .workflow-workspace) > .main.floating-chat .input-card textarea { height: 44px; min-height: 44px; }
  .shell:is(.browser-immersive, .workflow-workspace) > .main.floating-chat .input-bar { display: grid; grid-template-columns: minmax(0, 1fr) auto auto; gap: 5px; }
  .input-bar > .actions { grid-column: 1 / -1; width: 100%; }
  .input-bar :deep(.picker-btn) { min-width: 0; max-width: 100%; }
  .input-bar :deep(.picker-btn), .input-bar :deep(.meter-btn), .input-bar :deep(.policy-btn) { padding-left: 5px; padding-right: 5px; }
  .input-bar :deep(.picker-btn .name) { max-width: 90px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .input-bar :deep(.meter-btn .mini) { width: 28px; }
}
.immersive-status-dot {
  display: inline-block;
  width: 7px;
  height: 7px;
  flex: 0 0 7px;
  border-radius: 50%;
  background: var(--el-text-color-placeholder);
  &.working { background: var(--el-color-primary); box-shadow: 0 0 0 4px color-mix(in srgb, var(--el-color-primary) 12%, transparent); }
  &.attention { background: var(--el-color-warning); box-shadow: 0 0 0 4px var(--el-color-warning-light-9); }
}
.immersive-chat-resize {
  position: absolute;
  bottom: 0;
  right: 0;
  width: 19px;
  height: 19px;
  display: grid;
  place-items: center;
  border: 0;
  background: transparent;
  color: var(--el-text-color-placeholder);
  cursor: nwse-resize;
  touch-action: none;
}
@media (max-width: 720px) {
  .shell:is(.browser-immersive, .workflow-workspace) > .main.floating-chat { border-radius: var(--pg-radius-bubble); }
  /* A portrait viewer otherwise centers the landscape screenshot behind the
     floating sheet. Size the actual frame box, preserving the same contain
     geometry for remote clicks and annotations. */
  .shell.browser-immersive :deep(.native-page) { flex: 0 0 auto; min-height: 0; aspect-ratio: 8 / 5; width: 100%; }
  .immersive-chat-head { min-height: 48px; cursor: default; padding-left: 14px; }
  .immersive-chat-resize { display: none; }
}

/* ── Phone-wide (board 13): under 600 the page is one column ──────────────
   The two icon rails are gone: the session list is a drawer the top bar's
   menu button opens, with the right-hand panels' entries at its foot. The top
   bar is 52 high and holds the menu, the name and a new conversation, each a
   44px target. */
.topbar.phone {
  gap: 0;
  height: 52px;
  padding: 0 4px;
  border-bottom-color: var(--el-border-color-extra-light);
}

.phone-btn {
  display: inline-grid;
  place-items: center;
  flex: 0 0 44px;
  width: 44px;
  height: 44px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-card);
  background: transparent;
  color: var(--el-text-color-regular);
  cursor: pointer;
  transition: background var(--pg-transition), color var(--pg-transition);

  &:hover:not(:disabled),
  &:active:not(:disabled) {
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }

  &:disabled {
    opacity: 0.5;
    cursor: default;
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

.phone-btn-gap {
  flex: 0 0 44px;
}

/* The Web services, while they want the person (ui-details 66): the count of
   what waits for them at the top right, a red dot at the bottom right for
   what failed, as on the rail's button (50). */
.phone-web {
  position: relative;
}

.phone-web-icon {
  width: 20px;
  height: 20px;
}

.phone-web-count {
  position: absolute;
  top: 6px;
  right: 4px;
  box-sizing: border-box;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: var(--pg-radius-tag);
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
  font-size: var(--pg-font-note);
  line-height: 1rem;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  text-align: center;
  pointer-events: none;
}

.phone-web-dot {
  position: absolute;
  right: 9px;
  bottom: 9px;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--el-color-danger);
  pointer-events: none;
}

@media (forced-colors: active) {
  .phone-web-count,
  .phone-web-dot {
    forced-color-adjust: none;
  }
}

/* The menu wraps its button in an anchor of its own: that is the bar's
   flexible middle. */
.topbar.phone :deep(.pg-menu-anchor) {
  display: flex;
  flex: 1 1 auto;
  min-width: 0;
}

.phone-title {
  display: inline-flex;
  flex: 1 1 auto;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-width: 0;
  height: 44px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-card);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
}

button.phone-title {
  cursor: pointer;
  transition: background var(--pg-transition);

  &:hover,
  &:active {
    background: var(--el-fill-color-light);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

.phone-name {
  min-width: 0;
  overflow: hidden;
  font-size: 1rem;
  line-height: 1.5rem;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.phone-caret {
  flex: none;
  width: 14px;
  height: 14px;
  color: var(--el-text-color-secondary);
}

/* What the open drawer lies over. */
.drawer-scrim {
  position: fixed;
  inset: 0;
  z-index: 69;
  background: var(--el-mask-color);
}

.drawer-scrim-enter-active {
  transition: opacity var(--pg-dur-slow) var(--pg-ease);
}

.drawer-scrim-leave-active {
  transition: opacity var(--pg-dur-mid) var(--pg-ease);
}

.drawer-scrim-enter-from,
.drawer-scrim-leave-to {
  opacity: 0;
}

@media (max-width: 599px) {
  /* The drawer: over the page, off to the left when shut (it takes no room
     either way). It arrives in 240 ms and leaves in 180 (board 32). */
  .shell .sidebar.drawer {
    position: fixed;
    inset: 0 auto 0 0;
    z-index: 70;
    flex: none;
    width: min(320px, 86vw);
    height: 100dvh;
    border-right: 0;
    box-shadow: var(--el-box-shadow-dark);
    transition: transform var(--pg-dur-slow) var(--pg-ease), visibility 0s;
  }

  .shell .sidebar.drawer.collapsed {
    width: min(320px, 86vw);
    box-shadow: none;
    transform: translateX(-100%);
    visibility: hidden;
    transition: transform var(--pg-dur-mid) var(--pg-ease), visibility 0s linear var(--pg-dur-mid);
  }

  /* One column: the conversation and what is typed keep sixteen from the
     window's edges. */
  .shell .conversation {
    padding: 16px 16px 0;
  }
}

@media (max-width: 599px) and (prefers-reduced-motion: reduce) {
  .shell .sidebar.drawer,
  .shell .sidebar.drawer.collapsed {
    transition: none;
  }
}
</style>

<!-- Unscoped because the chip tooltip's popper is teleported to <body>, out of
     the scoped style's reach — same arrangement as the follow-up chip tips. -->
<style lang="scss">
/* The floating attachments popover teleports to body, so its styles live
   here, outside the scoped block — same rule as echip-tip below. */
.attach-pop-list {
  max-height: 300px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.attach-pop-head {
  margin: 0 0 6px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--el-text-color-primary);
}

.attach-pop-count {
  min-width: 18px;
  padding: 1px 6px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: 1rem;
  text-align: center;
}

.attach-pop-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 18px 12px 14px;
  text-align: center;

  p {
    margin: 0;
    font-size: 0.75rem;
    line-height: 1.6;
    color: var(--el-text-color-secondary);
  }
}

.attach-pop-empty-icon {
  font-size: 2.125rem;
  color: var(--el-text-color-placeholder);
  opacity: 0.7;
}

.attach-pop-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 6px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: none;
  text-align: left;
  font-size: 0.75rem;
  color: var(--el-text-color-regular);
  cursor: pointer;
  transition: background-color var(--pg-transition);

  &:hover {
    background: var(--el-fill-color-light);
  }
}

.attach-pop-thumb {
  width: 28px;
  height: 28px;
  object-fit: cover;
  border-radius: var(--pg-radius-tag);
  border: 1px solid var(--el-border-color-lighter);
  flex: none;
}

/* A non-image file sits its type icon on a quiet tinted tile the same size
   as the image thumb, so every row's leading edge aligns. */
.attach-pop-tile {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  flex: none;
}

.attach-pop-kind {
  width: 18px;
  height: 18px;
}

.attach-pop-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Revealed on hover: the row opens a preview, the arrow says so. */
.attach-pop-go {
  flex: none;
  font-size: 0.75rem;
  color: var(--el-text-color-placeholder);
  opacity: 0;
  transition: opacity var(--pg-transition);

  .attach-pop-row:hover & {
    opacity: 1;
  }
}

.echip-tip {
  max-width: 420px;
  white-space: pre-wrap;
  word-break: break-all;
  line-height: 1.5;
  font-family: var(--el-font-family-mono, monospace);
  font-size: var(--pg-font-note);
}

/* The published workbench must also fit a narrow iframe. Keep the same Pogo
   controls and give the prompts one readable column. The composer's tool row
   needs nothing here: it never wraps (board 05), and under 600 the page has
   its own one-column form (board 13, in the scoped block above). */
@media (max-width: 720px) {
  .agent-surface {
    .chat { --pg-conversation-gutters: 28px; --pg-composer-gutters: 24px; }
    .topbar:not(.phone) { padding: 0 12px; }
    .studio-context { gap: 8px; }
    .conversation { padding: 18px 14px; }
    .compose-col { padding: 0 12px; }
    .studio-starters .starters { padding: 30px 0 8px; gap: 18px; }
    .studio-starters .heading { font-size: 1.125rem; line-height: 1.5; }
    .studio-starters .cards { grid-template-columns: 1fr; }
    .studio-starters .card { min-height: 48px; padding: 12px; }
    .sidebar:not(.collapsed) {
      position: absolute;
      inset: 0 auto 0 0;
      z-index: 70;
      height: 100dvh;
      box-shadow: 12px 0 36px color-mix(in srgb, var(--el-text-color-primary) 12%, transparent);
    }
  }
}
</style>
