import { computed, nextTick, onBeforeUnmount, onMounted, provide, watch } from "vue";
import { useResizeObserver } from "@vueuse/core";
import { inputPartsSkills, inputPartsMcps } from "@/agent/shortcutStructure";
import { captureStarterFiles, prepareStarterFileParts } from "@/agent/starterDraftFiles";
import { shortcutDraftSourceKey } from "@/agent/shortcutDraftSource";
import { composerSuggestions } from "@/agent/composerSuggestions";
import { composerMentionQuery, composerSlashQuery } from "@/agent/composerSlash";
import { availableMcpReference, parseMcpInvocation, pluginPickerPrefix, pluginPrefix } from "@/agent/mcpInvocation";
import type { ComposerPart } from "@/agent/composerParts";
import { blocksComposerParts, inputPartsBlocks, snapshotComposerElementIcons } from "@/agent/orderedInput";
import { composerDraftWithToken, normalizeComposerTokenInput, readComposerToken, readMcpComposerToken, replaceComposerToken } from "@/agent/composerTokens";
import { isRouterSession } from "@/agent/assistantMode";
import { commandsHere, sideQuestionPossible } from "@/agent/sideQuestion";
import { REPORT_ALIASES, REPORT_COMMAND, reportHere, reportRequestText, withReport } from "@/agent/workReport";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { DockApi } from "./useDock";
import type { CatalogsApi } from "./useCatalogs";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "current" | "tokenPickerQuery" | "tokenPickerComposing" | "editingSkillID" | "editingMcpID" |
    "mcpMethods" | "mcpCatalogState" | "mcpCatalogRequest" | "isStudio" | "studioCapabilities" |
    "studioCapabilitySnapshot" | "studioToolSync" | "studioCapabilitiesError" | "studioModelDeferred" |
    "studioModelSyncing" | "studioCapabilitiesRequest" | "skills" | "skillConfigDeferred" |
    "skillConfigError" | "t" | "contextReading" | "locale" | "ctxWindow" | "composerParts" | "input" |
    "COMMANDS" | "attachments" | "viewClosed" | "inlineSlashQuery" | "inlineComposer" |
    "inlineMentionQuery" | "inputBox" | "textareaSlashQuery" | "composerLayout" |
    "textareaMentionQuery" | "composerSkillDescription" | "managedChat" | "sessions" |
    "skillCatalogState" | "busy" | "composerComposing" | "composerSuggestionSkills" |
    "tokenPickerFocused" | "composerFocused" | "dismissedSuggestionInput" | "selectedSuggestionId" |
    "suggestionMenuId" | "tokenPickerSelection" | "tokenPickerInput" | "composerCard" |
    "suggestionPopupStyle" | "superAgent"> &
  Pick<RoomApi,
    "currentRoomBrief" | "roomViewer" | "roomMentionItems"> &
  Pick<DockApi,
    "citationFavicons"> &
  Pick<CatalogsApi,
    "loadMcpMethods" | "refreshStudioConfiguration">;

// Skill and MCP tokens in the composer, and the suggestion menu that inserts them.
export function useComposerTokens(page: Needs) {
  const {
    current, tokenPickerQuery, tokenPickerComposing, editingSkillID, editingMcpID, mcpMethods, mcpCatalogState,
    mcpCatalogRequest, isStudio, studioCapabilities, studioCapabilitySnapshot, studioToolSync,
    studioCapabilitiesError, studioModelDeferred, studioModelSyncing, studioCapabilitiesRequest, skills,
    skillConfigDeferred, skillConfigError, t, contextReading, locale, ctxWindow, composerParts, input, COMMANDS,
    attachments, viewClosed, inlineSlashQuery, inlineComposer, inlineMentionQuery, inputBox, textareaSlashQuery,
    composerLayout, textareaMentionQuery, composerSkillDescription, managedChat, sessions, skillCatalogState,
    busy, composerComposing, composerSuggestionSkills, tokenPickerFocused, composerFocused,
    dismissedSuggestionInput, selectedSuggestionId, suggestionMenuId, tokenPickerSelection, tokenPickerInput,
    composerCard, suggestionPopupStyle, currentRoomBrief, roomViewer, roomMentionItems, citationFavicons, loadMcpMethods,
    refreshStudioConfiguration, superAgent
  } = page;

  // The commands that become a chip in the box (/btw stays words: they are its question).
  const chipCommands = COMMANDS.filter(command => !command.noChip);
  // What "/" offers: /btw only where a side question can be asked, /report
  // only on the account's own assistant page, where it is a card in the box.
  const reportOffered = computed(() => reportHere({ superAgent: superAgent.value, room: !!currentRoomBrief.value || roomViewer.value }));
  const offeredCommands = computed(() => withReport(commandsHere(COMMANDS, sideQuestionPossible({
    conversation: current.value, room: !!currentRoomBrief.value || roomViewer.value, embedded: isDelegatedEmbed,
  })), reportOffered.value));

  watch(current, () => {
    tokenPickerQuery.value = null;
    tokenPickerComposing.value = false;
    editingSkillID.value = null;
    editingMcpID.value = null;
    mcpMethods.value = [];
    mcpCatalogState.value = "loading";
    mcpCatalogRequest.value++;
    if (!isStudio || !current.value) void loadMcpMethods();
    if (!isStudio) return;
    studioCapabilities.value = null;
    studioCapabilitySnapshot.value = "";
    studioToolSync.select(current.value);
    studioCapabilitiesError.value = "";
    studioModelDeferred.value = false;
    studioModelSyncing.value = false;
    studioCapabilitiesRequest.value++;
    skills.value = [];
    skillConfigDeferred.value = false;
    skillConfigError.value = "";
    void refreshStudioConfiguration();
  }, { flush: "sync" });
  const compactSuggestionDescription = computed(() => t("agentView.commands.compactContext", {
    used: contextReading.value.source === "unknown" ? "—" : `${contextReading.value.source === "estimated" ? t("uiCoverage.app.approximateValue", { value: contextReading.value.used.toLocaleString(locale.value) }) : contextReading.value.used.toLocaleString(locale.value)}`,
    total: ctxWindow.value > 0 ? ctxWindow.value.toLocaleString(locale.value) : "—",
  }));
  // The canonical draft remains plain text for starters, retries and the server.
  // Only the native textarea's displayed value excludes the selected prefix.
  // A typed MCP identity survives a catalog outage or revocation. Availability
  // controls validation below, rather than changing the editable draft's shape.
  const composerToken = computed(() => composerParts.value.some(part => part.type === "skill" || part.type === "mcp") ? null
    : readMcpComposerToken(input.value, mcpMethods.value) ?? readComposerToken(input.value, skills.value, chipCommands.map(command => command.name), mcpMethods.value,
      reportOffered.value ? [REPORT_COMMAND, ...REPORT_ALIASES] : []));
  provide(shortcutDraftSourceKey, () => {
    const sid = current.value;
    const parts = JSON.parse(JSON.stringify(composerDraftWithToken(composerParts.value, composerToken.value))) as ComposerPart[];
    const files = captureStarterFiles(parts, attachments.value);
    return {
      sessionId: sid,
      parts,
      async prepare() {
        if (!sid || viewClosed.value || current.value !== sid) throw new Error(t("shortcuts.scopeChanged"));
        const icons = await snapshotComposerElementIcons(parts, citationFavicons);
        const wire = await prepareStarterFileParts(icons, files, (file, name, dir) => {
          if (viewClosed.value || current.value !== sid) throw new Error(t("shortcuts.scopeChanged"));
          return api.uploadAttachment(sid, file, name, dir);
        });
        if (viewClosed.value || current.value !== sid) throw new Error(t("shortcuts.scopeChanged"));
        const prepared = blocksComposerParts(inputPartsBlocks(wire));
        const fileParts = wire.filter(part => part.type === "file");
        let fileIndex = 0;
        for (const part of prepared) if (part.type === "file") part.asFile = fileParts[fileIndex++]?.as_file;
        return prepared;
      },
    };
  });
  const composerSkills = computed(() => composerParts.value.filter(part => part.type === "skill"));
  const composerMcps = computed(() => composerParts.value.filter(part => part.type === "mcp"));
  const composerShortcuts = computed(() => composerParts.value.filter(part => part.type === "shortcut"));
  const composerOffices = computed(() => composerParts.value.filter(part => part.type === "office"));
  function updateInlineSelection() {
    inlineSlashQuery.value = inlineComposer.value?.getSlashQuery() ?? null;
    inlineMentionQuery.value = currentRoomBrief.value ? inlineComposer.value?.getMentionQuery() ?? null : null;
  }
  function updateTextareaSelection() {
    const editor = inputBox.value;
    textareaSlashQuery.value = composerLayout.value === "top" && editor && !editor.readOnly
      ? composerSlashQuery(editor.value, editor.selectionStart, editor.selectionEnd, composerParts.value) : null;
    textareaMentionQuery.value = currentRoomBrief.value && composerLayout.value === "top" && editor && !editor.readOnly
      ? composerMentionQuery(editor.value, editor.selectionStart, editor.selectionEnd) : null;
  }
  const composerBody = computed({
    get: () => composerToken.value?.body ?? input.value,
    set: (body: string) => { input.value = composerToken.value ? replaceComposerToken(composerToken.value, body) : body; },
  });
  const composerTokenLabel = computed(() => composerToken.value?.kind === "command" ? t("agentView.commands.compactTokenLabel")
    : composerToken.value?.kind === "report" ? t("superAssistant.reportMenu") : composerToken.value?.name ?? "");
  // What the report card will ask for, its days written out, as the words
  // after it stand (agent/workReport.ts).
  const composerReportPreview = computed(() => composerToken.value?.kind === "report" ? reportRequestText(composerToken.value.body, new Date(), t) : "");
  const composerTokenDescription = computed(() => composerToken.value?.kind === "command" ? compactSuggestionDescription.value
    : composerToken.value?.kind === "report" ? t("superAssistant.reportMenuDescription")
    : composerToken.value?.kind === "mcp" ? mcpMethods.value.find(method => method.server === composerToken.value?.mcp?.server && method.name === composerToken.value?.mcp?.name)?.description ?? ""
    : composerSkillDescription(composerToken.value?.name ?? ""));
  // The assistant's conversation runs no Skill or MCP method: a shortcut's
  // references go on with the work it hands to a session, which checks them
  // (web/assistant_refs.go), so they neither block nor wait here.
  const composerForRouter = computed(() => managedChat && isRouterSession(sessions.value, current.value));
  const nestedSkillNames = computed(() => composerForRouter.value ? [] : composerShortcuts.value.flatMap(part => inputPartsSkills(part.parts ?? [])));
  const skillInvocation = computed(() => composerSkills.value.length > 0 || input.value.trimStart().startsWith("/skill:"));
  const skillInvocationName = computed(() => /^\/skill:([^ \t\r\n\f\v]+)(?:[ \t\r\n\f\v]|$)/.exec(input.value.trimStart())?.[1] ?? "");
  const composerSkillError = computed(() => {
    if (!skillInvocation.value && !nestedSkillNames.value.length) return "";
    if (skillCatalogState.value === "loading") return t("agentView.commands.skillsLoading");
    if (skillCatalogState.value === "failed") return t("agentView.commands.skillsFailed");
    if (composerSkills.value.length || nestedSkillNames.value.length) {
      const unavailable = [...composerSkills.value.map(part => part.name), ...nestedSkillNames.value].find(name => !skills.value.some(skill => skill.name === name || skill.aliases?.includes(name)));
      return unavailable ? t("agentView.commands.unknownSkill", { name: unavailable }) : "";
    }
    if (!skillInvocationName.value) return t("agentView.commands.selectSkill");
    if (!skills.value.some(skill => skill.name === skillInvocationName.value || skill.aliases?.includes(skillInvocationName.value))) return t("agentView.commands.unknownSkill", { name: skillInvocationName.value });
    return "";
  });
  const composerSkillWaiting = computed(() => skillInvocation.value && busy.value);
  const nestedMcpMethods = computed(() => composerShortcuts.value.flatMap(part => inputPartsMcps(part.parts ?? [])));
  const typedPlugin = computed(() => pluginPrefix.test(input.value.trimStart()));
  const mcpInvocation = computed(() => composerMcps.value.length > 0 || (!composerForRouter.value && nestedMcpMethods.value.length > 0) || input.value.trimStart().startsWith("/mcp:") || typedPlugin.value);
  const composerMcpError = computed(() => {
    if (!mcpInvocation.value) return "";
    if (mcpCatalogState.value === "loading") return t("agentView.commands.mcpLoading");
    if (mcpCatalogState.value === "failed") return t("agentView.commands.mcpFailed");
    const references = [...composerMcps.value, ...nestedMcpMethods.value];
    if (input.value.trimStart().startsWith("/mcp:") || typedPlugin.value) {
      const invocation = parseMcpInvocation(input.value.trimStart(), mcpMethods.value);
      if (!invocation) return t(typedPlugin.value ? "agentView.commands.selectPlugin" : "agentView.commands.selectMcpMethod");
      references.push(invocation);
    }
    const unavailable = references.find(reference => !availableMcpReference(reference, mcpMethods.value));
    if (unavailable?.plugin_id) return t("agentView.commands.selectPlugin");
    if (!mcpMethods.value.length) return t("agentView.commands.noMcp");
    return unavailable ? t("agentView.commands.unknownMcpMethod", { name: `${unavailable.server}/${unavailable.name}` }) : "";
  });
  const composerMcpWaiting = computed(() => mcpInvocation.value && busy.value);
  const composerInvocationError = computed(() => composerSkillError.value || composerMcpError.value);
  const composerInvocationWaiting = computed(() => composerSkillWaiting.value || composerMcpWaiting.value);
  const composerWaitingMessage = computed(() => t(composerMcpWaiting.value ? "agentView.commands.mcpWaiting" : "agentView.commands.skillWaiting"));
  watch([input, skills, composerComposing], () => {
    if (composerComposing.value) return;
    const normalized = normalizeComposerTokenInput(input.value, skills.value);
    if (normalized !== input.value) input.value = normalized;
  }, { flush: "post" });

  const pickerPrefix = computed(() => {
    if (composerToken.value?.kind === "command") return "/";
    const active = editingMcpID.value
      ? composerMcps.value.find(part => part.id === editingMcpID.value)
      : composerToken.value?.mcp;
    return active?.plugin_id ? "/plugin:" : active ? "/mcp:" : "/skill:";
  });
  const suggestionQuery = computed(() => tokenPickerQuery.value !== null
    ? pickerPrefix.value + tokenPickerQuery.value
    : composerLayout.value === "inline" ? inlineSlashQuery.value?.text ?? "" : textareaSlashQuery.value?.text ?? "");
  const suggestionItems = computed(() => isDelegatedEmbed ? [] : roomMentionItems.value ?? composerSuggestions(suggestionQuery.value,
    (tokenPickerQuery.value !== null
      ? composerToken.value?.kind === "command" ? chipCommands : []
      : composerToken.value || composerParts.value.some(part => part.type !== "text") || input.value.trim() !== suggestionQuery.value ? [] : offeredCommands.value).map(command => ({ name: command.name, label: t(command.labelKey), description: command.name === "/compact" ? compactSuggestionDescription.value : t(command.hintKey), noChip: command.noChip, aliases: command.aliases })), composerSuggestionSkills.value,
    { label: t("agentView.commands.skillEntryName"), description: t("agentView.commands.skillEntry") }, mcpMethods.value,
    { label: t("agentView.commands.mcpEntryName"), description: t("agentView.commands.mcpEntry") },
    { label: t("agentView.commands.pluginEntryName"), description: t("agentView.commands.pluginEntry") }));
  // What the menu marks in each row (ui-details 23): the part typed after the
  // "/" (or "/skill:", "/mcp:"), or after the "@" in a room.
  const suggestionHighlight = computed(() => {
    if (roomMentionItems.value) {
      const mention = composerLayout.value === "inline" ? inlineMentionQuery.value : textareaMentionQuery.value;
      return mention?.text.replace(/^@/, "") ?? "";
    }
    const query = suggestionQuery.value;
    return pluginPickerPrefix.test(query) ? query.replace(pluginPickerPrefix, "") : query.replace(/^\/(?:skill:|mcp:)?/i, "");
  });
  watch(suggestionQuery, (query, previous) => {
    // Connections may finish after the initial catalog request. Opening the
    // method picker reconciles cached capabilities once, rather than on every key.
    const inPicker = (text: string) => pluginPickerPrefix.test(text) || /^\/mcp:/i.test(text);
    if ((query === "/" || (inPicker(query) && !inPicker(previous) && previous !== "/")) && mcpCatalogState.value !== "loading") void loadMcpMethods();
  });
  const suggestionMenuVisible = computed(() => tokenPickerQuery.value !== null
    ? tokenPickerFocused.value
    : !composerComposing.value && composerFocused.value && dismissedSuggestionInput.value !== input.value && suggestionItems.value.length > 0);
  const mcpPickerActive = computed(() => !!editingMcpID.value || composerToken.value?.kind === "mcp");
  const emptySuggestionMessage = computed(() => mcpPickerActive.value
    ? mcpCatalogState.value === "loading" ? t("agentView.commands.mcpLoading")
      : mcpCatalogState.value === "failed" ? t("agentView.commands.mcpFailed")
      : !mcpMethods.value.length ? t("agentView.commands.noMcp") : t("agentView.commands.noMatchingSkill")
    : t("agentView.commands.noMatchingSkill"));
  const selectedSuggestionOption = computed(() => suggestionMenuVisible.value && selectedSuggestionId.value ? `${suggestionMenuId}-${selectedSuggestionId.value}` : undefined);
  watch([input, tokenPickerQuery], () => {
    dismissedSuggestionInput.value = null;
    selectedSuggestionId.value = suggestionItems.value[0]?.id ?? null;
  }, { flush: "sync" });
  watch(suggestionItems, items => {
    if (!items.some(item => item.id === selectedSuggestionId.value)) selectedSuggestionId.value = items[0]?.id ?? null;
  }, { flush: "sync" });
  watch([input, composerToken, composerLayout], () => { void nextTick(updateTextareaSelection); }, { flush: "post" });

  function highlightSuggestion(id: string) {
    if (suggestionItems.value.some(item => item.id === id)) selectedSuggestionId.value = id;
  }

  function changeComposerToken() {
    // The report card has nothing to swap: its words are in the box after it.
    if (composerToken.value?.kind === "report") {
      inputBox.value?.focus();
      return;
    }
    editingSkillID.value = null;
    editingMcpID.value = null;
    if (composerToken.value?.kind === "mcp") void loadMcpMethods();
    tokenPickerSelection.value = [inputBox.value?.selectionStart ?? 0, inputBox.value?.selectionEnd ?? 0];
    tokenPickerQuery.value = "";
    tokenPickerFocused.value = true;
    tokenPickerComposing.value = false;
    void nextTick(() => tokenPickerInput.value?.focus());
  }

  function measureSuggestionPopup() {
    if (!suggestionMenuVisible.value || !composerCard.value) return;
    const rect = composerCard.value.getBoundingClientRect();
    const viewport = window.visualViewport;
    const left = viewport?.offsetLeft ?? 0, top = viewport?.offsetTop ?? 0;
    const width = viewport?.width ?? window.innerWidth, height = viewport?.height ?? window.innerHeight;
    const gap = 8, edge = 8;
    const above = rect.top - top - gap - edge;
    const below = top + height - rect.bottom - gap - edge;
    const placeAbove = above >= 120 || above >= below;
    suggestionPopupStyle.value = {
      left: `${Math.max(left + edge, Math.min(rect.left, left + width - Math.min(rect.width, width - 2 * edge) - edge))}px`,
      width: `${Math.min(rect.width, width - 2 * edge)}px`,
      ...(placeAbove ? { bottom: `${window.innerHeight - rect.top + gap}px` } : { top: `${rect.bottom + gap}px` }),
      "--composer-menu-height": `${Math.max(60, placeAbove ? above : below)}px`,
    };
  }

  useResizeObserver(composerCard, measureSuggestionPopup);
  onMounted(() => {
    window.addEventListener("resize", measureSuggestionPopup);
    window.addEventListener("scroll", measureSuggestionPopup, true);
    window.visualViewport?.addEventListener("resize", measureSuggestionPopup);
    window.visualViewport?.addEventListener("scroll", measureSuggestionPopup);
  });
  onBeforeUnmount(() => {
    window.removeEventListener("resize", measureSuggestionPopup);
    window.removeEventListener("scroll", measureSuggestionPopup, true);
    window.visualViewport?.removeEventListener("resize", measureSuggestionPopup);
    window.visualViewport?.removeEventListener("scroll", measureSuggestionPopup);
  });

  return {
    compactSuggestionDescription, composerToken, composerReportPreview, composerSkills, composerMcps, composerShortcuts,
    composerOffices, updateInlineSelection, updateTextareaSelection, composerBody, composerTokenLabel,
    composerTokenDescription, skillInvocation, composerSkillError, mcpInvocation, composerMcpError,
    composerInvocationError, composerInvocationWaiting, composerWaitingMessage, suggestionItems, suggestionQuery,
    suggestionMenuVisible, suggestionHighlight, mcpPickerActive, emptySuggestionMessage, selectedSuggestionOption,
    highlightSuggestion, changeComposerToken, measureSuggestionPopup,
  };
}

export type ComposerTokensApi = ReturnType<typeof useComposerTokens>;
