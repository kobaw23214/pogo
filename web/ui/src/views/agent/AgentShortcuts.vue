<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { Brush, Chat, ChatQuestion, ChatTyping, Compass, Copy, DocumentChecked, Edit, Expand, Fold, FolderOpened, Key, Sliders, Wand } from "@/components/icons/lineIcons";
import { listedSessions } from "@/agent/assistantMode";
import { sessionDisplayName } from "@/agent/superAssistantName";
import { paletteScore, quoteAround, type PaletteGroup, type PaletteItem } from "@/agent/commandPalette";
import { platformApi } from "@/api/platform";
import type { SearchBlock, SessionHit } from "@/api/types";
import { isMacPlatform, lastAnswered, lastAsked, matchShortcut, shortcutKeys, type ShortcutId } from "@/agent/keyboardShortcuts";
import { announce } from "@/agent/announcer";
import { isDelegatedEmbed } from "@/api/delegated";
import { formatRelativeShort } from "@/agent/timeText";
import { lastActive } from "@/agent/sessionGroups";
import { useAgentPageContext } from "@/agent/page/context";
import { THEMES, appearance, applyTheme, chooseAppearance, currentFamily, currentTheme, currentThemeId } from "@/theme";
import CommandPalette from "@/components/palette/CommandPalette.vue";
import ShortcutList from "@/components/palette/ShortcutList.vue";

// The page's keyboard shortcuts and the command palette (ui-details 24). The
// keys are listed in src/agent/keyboardShortcuts.ts; this part does what they
// say on this page. Enter and Shift+Enter stay with the composer; Esc stops a
// run and ↑ brings back the last question only from the composer itself, and
// only when nothing else there has claimed the key first.
const {
  t, sessions, current, open, statusOf, startNewSession, managedChat, studioAgentId, assistantLayout, switchMode,
  selectActiveSheet, activeSheet, collapsed, collapseSidebar, expandSidebar, compactSession, compacting, exchanges,
  copyExchange, editAsk, restoreOrderedDraft, busy, stop, approvalShown, questionShown, canUse,
  isStudio, studioAgent, showFlash, roomViewer, assistantModeAvailable, personalAssistant, input, composerToken, elementPicks, attachments, composerShortcuts,
  composerSkills, composerMcps, composerOffices, composerCard, locateBlock, focusComposer, studioEntryLoading,
  sideQuestionAvailable, sideQuestionEmpty, openSideQuestion, askSideFromComposer, codeReviewAvailable, reviewChanges,
  goal, goalAvailable, goalMenuDisabled, openGoalDialog,
} = useAgentPageContext();

const mac = isMacPlatform();
const paletteOpen = ref(false);
const listOpen = ref(false);
const hiddenShortcuts = computed<ShortcutId[]>(() => personalAssistant.value ? ["sidebar"] : []);

// ── What the shortcuts do ────────────────────────────────────────────────────

const dockAvailable = computed(() => (!isStudio || !!studioAgent.value) && canUse("workspaces"));
// The sheet the right panel shows when it comes back: the last one open.
let lastSheet = activeSheet.value ?? "files";
watch(activeSheet, (sheet) => { if (sheet) lastSheet = sheet; });


function copyLast() {
  const ex = lastAnswered(exchanges.value);
  if (!ex) return showFlash(t("commandPalette.nothingToCopy"));
  void copyExchange(ex, { answerOnly: true }).then((copied) => { if (copied) announce(t("commandPalette.copied")); });
}

function editLast(): boolean {
  const ex = lastAsked(exchanges.value);
  if (!ex?.user) return false;
  if (ex.user.orderedContent) restoreOrderedDraft(ex.user.orderedContent, ex.user.inputLayout);
  else editAsk(ex.user.text);
  return true;
}

function toggleRightPanel() {
  if (!dockAvailable.value) return;
  selectActiveSheet(activeSheet.value ? null : lastSheet);
}

function toggleSidebar() {
  if (personalAssistant.value) return;
  void (collapsed.value ? expandSidebar() : collapseSidebar());
}

const run: Partial<Record<ShortcutId, () => unknown>> = {
  palette: () => { listOpen.value = false; paletteOpen.value = !paletteOpen.value; },
  shortcutList: () => { paletteOpen.value = false; listOpen.value = !listOpen.value; },
  // In the assistant there is no session to start: the key used to leave it
  // for session mode without a word (ux walkthrough #9). It says where new
  // sessions are instead. Chosen by name from the command palette, it still
  // goes there.
  newSession: () => (assistantLayout.value
    ? showFlash(t("agentView.sidebar.newSessionElsewhere", { mode: t("assistantMode.modeSession") }))
    : startNewSession()),
  rightPanel: toggleRightPanel,
  sidebar: toggleSidebar,
  copyLast,
  // The box's words asked on the side, or the side question opened (parity 4).
  sideQuestion: askSideFromComposer,
};

// ── The keys ─────────────────────────────────────────────────────────────────

/** The composer's own field, where Esc and ↑ belong to this page. */
function inComposer(target: EventTarget | null): boolean {
  return target instanceof HTMLElement && !!composerCard.value?.contains(target) && (target.isContentEditable || target instanceof HTMLTextAreaElement);
}
// The same rule as the composer's own (useComposerKeys): no text and nothing attached.
const draftEmpty = computed(() => !(input.value.trim() || composerToken.value || elementPicks.value.length || attachments.value.length ||
  composerShortcuts.value.length || composerSkills.value.length || composerMcps.value.length || composerOffices.value.length));

function onKeydown(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || event.keyCode === 229) return;
  const target = event.target;
  // Another dialog has the keyboard: its keys are its own.
  if (target instanceof Element && target.closest('[aria-modal="true"]') && !target.closest('[data-testid="command-palette"]')) return;
  const id = matchShortcut(event, mac);
  if (id && run[id] && !hiddenShortcuts.value.includes(id)) {
    event.preventDefault();
    run[id]!();
    return;
  }
  if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
  if (event.key === "Escape" && busy.value && !approvalShown.value && !questionShown.value && !roomViewer.value
    && (inComposer(target) || target === document.body)) {
    event.preventDefault();
    void stop();
    return;
  }
  if (event.key === "ArrowUp" && !event.repeat && inComposer(target) && draftEmpty.value && editLast()) event.preventDefault();
  // Typing with nothing in particular focused writes in the message box
  // (walkthrough 5): the focus moves before the key is handled, so the
  // character lands there. A printable character only, on the page itself:
  // a control's keys are its own (Space presses a button, a letter jumps in a
  // list), Space on the page scrolls it, a dialog has the keyboard, modified
  // keys are shortcuts (handled above), and a screen reader's own keys never
  // reach the page.
  if (target === document.body && event.key.length === 1 && event.key !== " " && !roomViewer.value && !studioEntryLoading.value
    && !dialogShowing()) focusComposer();
}

/** A dialog on screen. Element keeps a closed one in the page, still marked modal. */
function dialogShowing(): boolean {
  return [...document.querySelectorAll('[aria-modal="true"]')].some((el) => el.getClientRects().length > 0);
}

onMounted(() => { if (!isDelegatedEmbed) window.addEventListener("keydown", onKeydown); });
onBeforeUnmount(() => window.removeEventListener("keydown", onKeydown));

// ── The palette's rows ───────────────────────────────────────────────────────

const sessionGroup = computed<PaletteGroup>(() => ({
  id: "sessions",
  heading: t("commandPalette.sessions"),
  items: listedSessions(sessions.value, current.value)
    .slice()
    .sort((a, b) => lastActive(b) - lastActive(a))
    .map((s): PaletteItem => {
      // The sidebar's own rule (sessionGroups.ts rowStatus), so the two never disagree.
      const status = statusOf(s);
      return {
        id: s.id,
        label: sessionDisplayName(studioAgent.value, s.title, t) || t("agentView.sidebar.emptySession"),
        icon: s.room ? Chat : ChatTyping,
        ...(status === "waiting" || status === "running" ? { status } : {}),
        detail: status === "fresh" ? t("agentView.sidebar.statusFresh") : lastActive(s) ? formatRelativeShort(lastActive(s)) : undefined,
      };
    }),
}));

// Following the system first (the family in use, each side at its hour), then
// the eight skins: naming one holds the page to it. A skin is "current" only
// while the page is held to it; following, the current thing is the following.
const themeItems = computed<PaletteItem[]>(() => {
  const following = appearance.value === "system";
  const held = (id: string) => !following && id === currentThemeId.value;
  return [
    {
      id: "system",
      label: t("theme.system"),
      swatch: [currentFamily.value.light.canvas, currentFamily.value.dark.canvas, currentTheme.value.accent],
      current: following,
      ...(following ? { detail: t("commandPalette.themeCurrent") } : {}),
    },
    ...THEMES.map((theme) => ({
      id: theme.id,
      label: theme.name,
      swatch: [theme.page, theme.canvas, theme.accent],
      current: held(theme.id),
      ...(held(theme.id) ? { detail: t("commandPalette.themeCurrent") } : {}),
    })),
  ];
});

const actionGroup = computed<PaletteGroup>(() => {
  const keys = (id: ShortcutId) => shortcutKeys(id, mac);
  const items: PaletteItem[] = [];
  if (!isDelegatedEmbed) items.push({ id: "newSession", label: t("commandPalette.action.newSession"), icon: Edit, keys: keys("newSession") });
  if (managedChat && studioAgentId && assistantModeAvailable.value) items.push(assistantLayout.value
    ? { id: "toSession", label: t("commandPalette.action.toSession"), icon: ChatTyping }
    : { id: "toAssistant", label: t("commandPalette.action.toAssistant"), icon: Wand });
  if (dockAvailable.value) items.push({ id: "files", label: t("commandPalette.action.files"), icon: FolderOpened });
  if (current.value && !busy.value && !compacting.value) items.push({ id: "compact", label: t("commandPalette.action.compact"), icon: Sliders });
  if (sideQuestionAvailable.value && !sideQuestionEmpty.value) items.push({ id: "sideQuestion", label: t("commandPalette.action.sideQuestion"), icon: ChatQuestion, keys: keys("sideQuestion") });
  // A goal (parity 8): set one, or change the one there is; setting waits for the round that is going.
  if (goalAvailable.value && !goalMenuDisabled.value) items.push({ id: "goal", label: t(goal.value ? "goal.menuEdit" : "goal.menuSet"), icon: Compass });
  // A review of the conversation's changes (core-permissions): in the side panel's changes view.
  if (codeReviewAvailable.value && dockAvailable.value && !sideQuestionEmpty.value) items.push({ id: "codeReview", label: t("codeReview.action"), icon: DocumentChecked });
  items.push({
    id: "theme", label: t("commandPalette.action.theme"), icon: Brush,
    submenu: { heading: t("commandPalette.themes"), placeholder: t("commandPalette.themePlaceholder"), hint: t("commandPalette.themeHint"), items: themeItems.value },
  });
  if (dockAvailable.value) items.push({ id: "rightPanel", label: t("commandPalette.action.rightPanel"), icon: Expand, keys: keys("rightPanel") });
  if (!personalAssistant.value) items.push({ id: "sidebar", label: t("commandPalette.action.sidebar"), icon: Fold, keys: keys("sidebar") });
  if (lastAnswered(exchanges.value)) items.push({ id: "copyLast", label: t("commandPalette.action.copyLast"), icon: Copy, keys: keys("copyLast") });
  items.push({ id: "shortcuts", label: t("commandPalette.action.shortcuts"), icon: Key, keys: keys("shortcutList") });
  return { id: "actions", heading: t("commandPalette.actions"), items };
});

// What was said, not only what a session is called: ⌘K searched names alone,
// so a remembered sentence got "nothing matched" here while the sidebar's
// search found it. The server searches the caller's own conversations with
// this Agent (the sidebar's call); a hit opens on the sentence that matched.
const said = ref<{ query: string; hits: { hit: SessionHit; block: SearchBlock }[] }>({ query: "", hits: [] });
const saidSearching = ref(false);
let saidSeq = 0;
let saidTimer: ReturnType<typeof setTimeout> | undefined;
function searchSaid(text: string) {
  clearTimeout(saidTimer);
  const seq = ++saidSeq;
  const query = text.trim();
  said.value = { query, hits: [] };
  saidSearching.value = false;
  if (!query || !isStudio || !studioAgentId || isDelegatedEmbed) return;
  saidSearching.value = true;
  saidTimer = setTimeout(() => {
    void platformApi.sessionSearch(studioAgentId, query, 12).then(
      (res) => {
        if (seq !== saidSeq) return;
        said.value = { query, hits: res.hits.flatMap((hit) => (hit.blocks?.length ? [{ hit, block: hit.blocks[0]! }] : [])) };
      },
      // Refused (too long to search) or failed: the names stand on their own.
      () => {},
    ).finally(() => { if (seq === saidSeq) saidSearching.value = false; });
  }, 250);
}
watch(paletteOpen, (isOpen) => { if (!isOpen) searchSaid(""); });
onBeforeUnmount(() => clearTimeout(saidTimer));
const foundGroup = computed<PaletteGroup>(() => {
  const listed = new Set(listedSessions(sessions.value, current.value).map((s) => s.id));
  return {
    id: "found",
    heading: t("commandPalette.found"),
    items: said.value.hits
      // On this page's list, and not one its name already answers for.
      .filter(({ hit }) => listed.has(hit.id) && paletteScore(said.value.query, sessionDisplayName(studioAgent.value, hit.title, t)) === null)
      .map(({ hit, block }): PaletteItem => ({
        id: hit.id, label: sessionDisplayName(studioAgent.value, hit.title, t) || t("agentView.sidebar.emptySession"), icon: hit.room ? Chat : ChatTyping,
        quote: quoteAround(block.text, said.value.query),
      })),
  };
});

function onPick(group: string, id: string, parent?: string) {
  const found = group === "found" ? said.value.hits.find((entry) => entry.hit.id === id) : undefined;
  paletteOpen.value = false;
  if (found) return locateBlock(found.hit, found.block);
  if (group === "sessions" || group === "found") return open(id);
  if (group === "sub" && parent === "theme") return id === "system" ? chooseAppearance("system") : applyTheme(id);
  switch (id) {
    case "newSession": return void startNewSession();
    case "toAssistant": return void switchMode("assistant");
    case "toSession": return void switchMode("session");
    case "files": return selectActiveSheet("files");
    case "compact": return void compactSession();
    case "sideQuestion": return void openSideQuestion();
    case "goal": return void openGoalDialog();
    case "codeReview": selectActiveSheet("files"); return reviewChanges();
    case "rightPanel": return toggleRightPanel();
    case "sidebar": return toggleSidebar();
    case "copyLast": return copyLast();
    case "shortcuts": listOpen.value = true; return;
  }
}
</script>

<template>
  <CommandPalette v-model:open="paletteOpen" :sessions="sessionGroup" :actions="actionGroup" :found="foundGroup" :searching="saidSearching" @pick="onPick" @query="searchSaid" />
  <ShortcutList v-model:open="listOpen" :mac="mac" :hidden="hiddenShortcuts" />
</template>
