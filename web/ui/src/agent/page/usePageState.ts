import { computed, nextTick, onBeforeUnmount, onScopeDispose, provide, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { approvalUiKey } from "@/agent/approvalState";
import type { AttachmentBinding } from "@/agent/attachmentRefs";
import { provideCardDisclosure } from "@/agent/cardDisclosure";
import { provideToolIdentityCatalog } from "@/agent/toolIdentity";
import { provideActivityReading } from "@/agent/activityReading";
import { createActivityExecutionLedger } from "@/agent/activityExecution";
import { provideActivityExecution } from "@/agent/activityExecutionContext";
import { usualWait, usualWaitKey } from "@/agent/runActions";
import { useActivityAttention } from "@/agent/activityAttention";
import { announce } from "@/agent/announcer";
import type { ShortcutSnapshot } from "@/api/shortcuts";
import StarterCardsDialog from "@/components/StarterCardsDialog.vue";
import { agentWorkflowUpdatesKey } from "@/agent/agentWorkflowUpdates";
import { createInboxDraftLedger } from "@/agent/conversationInbox";
import { builtinSkillDescription } from "@/agent/builtinToolCopy";
import type { OfficeReferenceSnapshot } from "@/api/types";
import type { ComposerMcpMethod } from "@/agent/composerSuggestions";
import type { ComposerSlashQuery } from "@/agent/composerSlash";
import ComposerToken from "@/components/ComposerToken.vue";
import { provideFullContent } from "@/agent/fullContent";
import InlineComposer from "@/components/InlineComposer.vue";
import { createDraftFiles } from "@/agent/composerDraftFiles";
import { normalizeComposerParts, type ComposerPart } from "@/agent/composerParts";
import { contextUsageWindow, createContextUsageReader } from "@/agent/contextUsage";
import { CONTEXT_HIGH_PCT } from "@/agent/contextEstimate";
import { SIDE_QUESTION_COMMAND } from "@/agent/sideQuestion";
import { REPORT_ALIASES, REPORT_COMMAND } from "@/agent/workReport";
import { useAgentStream } from "@/agent/useAgentStream";
import { browserBookmarkAgentKey } from "@/agent/accountBrowserBookmarks";
import { buildTimeline, projectTaskTodos } from "@/agent/timeline";
import { buildConversationExchanges, spanStartLabel, type Exchange } from "@/agent/exchanges";
import type { ElementPick } from "@/agent/elementPicker";
import { pickFollowups } from "@/agent/followupPick";
import { trackFollowup } from "@/agent/followupTelemetry";
import { api } from "@/api/client";
import { startActivityStream } from "@/agent/activityStream";
import { isDelegatedEmbed, getDelegatedUi } from "@/api/delegated";
import type { InputLayout, ModelInfo, PolicyMode, ConversationPolicyMode, SessionInfo, SkillInfo, Starters } from "@/api/types";
import type { Locale } from "@/i18n";
import type { PlatformAgent } from "@/agent/platformTypes";
import { studioSessionModels, type StudioSessionCapabilities } from "@/agent/studioSessionCapabilities";
import { createStudioToolSync } from "@/agent/studioToolSync";
import { studioKey, studioPath } from "@/agent/studioContext";
import type { AgentViewProps } from "./useAgentPage";

type OptionalUiFeature = "conversation" | "settings" | "workspaces" | "terminal" | "attachments" | "schedules" | "sharing" | "model_selection";

// Attachments waiting in the composer. A chip is LOCAL until send: dropping
// a file on the composer never touches the workspace — the bytes sit in
// `file` (images already downscaled by prepareImage) and the upload happens
// as part of send(), which is when `path` (and uploads/) comes to exist.
// kind comes from the filename while local and from the server's
// classification after the upload; it picks the chip's icon.
export interface Attachment extends AttachmentBinding {
  key: string;
  name: string;
  kind: string;
  status: "uploading" | "ready" | "error";
  error?: string;
  /** The reason in a few words, for the face of an error card ("超过 20 MB"); `error` is the whole sentence. */
  note?: string;
  path?: string;
  file?: Blob;
  preview?: string;
  // Folder upload: the tree is ONE chip no matter how many files it holds.
  // Members carry their own bytes plus the subdir they land under (relative
  // to the drop root); `folder` is the chip's live progress while send()
  // uploads them. Members that already carry a path were uploaded by an
  // earlier send attempt that failed afterwards — a retry sends only the
  // rest, matching how plain chips keep their path. Rewind-restored members
  // carry ONLY a path (the bytes stayed on the server); send() skips them
  // the same way.
  members?: (AttachmentBinding & { file?: File; name: string; dir: string; path?: string })[];
  folder?: { total: number; done: number; failed: number; skipped: number };
}

interface ComposerDraftSnapshot {
  input: string; parts: ComposerPart[]; layout: InputLayout;
  attachments: Attachment[]; picks: ElementPick[]; catalog: Map<string, Attachment>;
}

type StoredComposerDraftSnapshot = Omit<ComposerDraftSnapshot, "catalog">;

export interface CompactionView {
  sessionId: string;
  state: "running" | "done" | "info" | "error";
  startedAt: number;
  finishedAt?: number;
  instructions?: string;
  result?: string;
  message?: string;
  summary?: string;
}

export type InformationInsertionOrigin = { session: string; draft: string; selection?: { from: number; to: number } };

/** What this area reads from the ones before it. */
type Needs = { props: AgentViewProps };

// The page's shared state: who and where (props, the Studio identity, the session stream),
// the conversation as the server last sent it, the composer's draft and token state, and the
// small leaves everything uses (the flash message, the boxed flags).
export function usePageState(page: Needs) {
  const {
    props
  } = page;

  const studioAgentId = props.studioAgentId?.trim() ?? "";
  provide(browserBookmarkAgentKey, studioAgentId);
  // Constant for the life of the instance: StudioShell keys the component by
  // agentId, so switching Agents remounts rather than mutating this prop.
  const isStudio = studioAgentId !== "";
  const managedChat = isStudio && props.managedChat === true;
  const embedded = isStudio && !managedChat && props.embedded === true;
  const conversationPath = (sid?: string | null) => studioPath(studioAgentId, sid, { managedChat, embedded });
  const studioAgent = ref<PlatformAgent | null>(null);
  // The account's own assistant ("我的助理"): its page is its one conversation,
  // so no new conversation, no room, and a way back to the Studio. In a room
  // it is a member's own Agent ("<name>的Agent"), whoever's page this is.
  const superAgent = computed(() => isStudio && !!studioAgent.value?.super);
  // Boot failure that must surface as a page, not silently fall back to the
  // generic workbench: Agent unavailable/draft/forbidden. Auth failures instead
  // go through the ordinary gate (tokenRejected) below.
  const studioError = ref<string | null>(null);
  // Iframes remember their compact layout independently from the full workbench.
  // Each surface still restores only sessions owned by this same Agent.
  const storeKey = (base: string) => isStudio
    ? studioKey(studioAgentId, embedded ? `pogo:embed:${base.replace(/^pogo:/, "")}` : base)
    : base;

  const stream = useAgentStream();
  provide(agentWorkflowUpdatesKey, stream.agentWorkflowUpdate);
  provideCardDisclosure(() => stream.displaySessionId.value ?? undefined);
  // Opening a shortened part of a lite snapshot brings it back whole (agent/fullContent.ts).
  provideFullContent(stream.fullContent);
  const { t, locale } = useI18n();
  const currentLocale = computed(() => locale.value as Locale);
  const delegatedUi = ref<Awaited<ReturnType<typeof getDelegatedUi>> | null>(null);
  const delegatedUiError = ref<string | null>(null);

  const viewClosed = { value: false };

  function canUse(feature: OptionalUiFeature): boolean {
    return !isDelegatedEmbed || delegatedUi.value?.capabilities[feature] === true;
  }
  const unavailableTip = computed(() => t("uiCoverage.app.unavailable"));
  function unsupported(): void {
    showFlash(unavailableTip.value, "error");
  }

  const sessions = ref<SessionInfo[]>([]);
  const models = ref<ModelInfo[]>([]);
  const studioCapabilities = ref<StudioSessionCapabilities | null>(null);
  const studioCapabilitiesError = ref("");
  const studioModelSyncing = ref(false);
  const studioModelDeferred = ref(false);
  const studioCapabilitiesRequest = { value: 0 };
  const studioToolSync = createStudioToolSync(sid => api.syncStudioToolConfig(studioAgentId, sid));
  const studioToolState = studioToolSync.state, studioToolSyncing = studioToolSync.syncing, studioToolRevision = studioToolSync.catalogVersion;
  const studioCapabilityRevision = ref(0);
  const studioCapabilitySnapshot = { value: "" };
  const skillConfigError = ref("");
  const studioToolPending = computed(() => studioToolState.value?.pending === true || skillConfigDeferred.value
    || studioCapabilities.value?.skills_pending === true || studioCapabilities.value?.mcp_pending === true);
  const studioConfigurationError = computed(() => skillConfigError.value || studioCapabilitiesError.value || studioToolState.value?.error || "");
  const studioConfigurationSyncing = computed(() => studioToolSyncing.value || studioModelSyncing.value || skillCatalogState.value === "loading");
  const studioModelTip = computed(() => t(studioCapabilities.value ? "uiCoverage.app.singleModel" : "uiCoverage.app.loadingModels"));
  const cwd = ref("");
  const current = ref<string | null>(null);
  // The models a conversation may switch among. A draft has no conversation
  // to ask: the Agent's own allowlist is what its first message may start on
  // (walkthrough 8).
  const pickerModels = computed(() => {
    if (!isStudio) return models.value;
    if (!current.value && studioAgent.value) {
      const allowed = new Set(studioAgent.value.models?.length ? studioAgent.value.models : [studioAgent.value.model]);
      return models.value.filter((model) => allowed.has(model.id));
    }
    return studioSessionModels(models.value, studioCapabilities.value);
  });

  provideToolIdentityCatalog(() => stream.displaySessionId.value ?? undefined, () => `${studioToolRevision.value}:${studioCapabilityRevision.value}`);
  useActivityAttention(() => ({
    sessionId: stream.displaySessionId.value ?? undefined,
    enabled: !stream.switching.value,
    approvalIds: stream.live.value.pending_gates.map(gate => gate.gate_id),
    answerIds: stream.live.value.pending_user_inputs.map(question => question.request_id),
  }));
  const NEW_SESSION_DRAFT_KEY = "__new_session__";
  const pendingWorkspace = ref<string | null>(null);
  const draftPolicyMode = ref<ConversationPolicyMode>("standard");
  // The model chosen on the draft, sent with its first message the way the
  // ask mode is (walkthrough 8); null is the Agent's default.
  const draftModel = ref<string | null>(null);
  // A draft shows the mode the user last chose for this Agent (the assistant
  // status names it: web/approval.go) and sends a mode only when they pick one
  // on the draft; otherwise the server starts the conversation from the same
  // default. Set once the status source exists, below.
  const draftPolicyChosen = { value: false };
  const draftPolicyDefault = { value: (): PolicyMode => "standard" };
  const inboxChanges = ref<string[]>([]);
  const inboxErrors = ref<Record<string, string>>({});
  // Keep the same id after an uncertain HTTP result: retry must not duplicate a
  // message already accepted by the server. Snapshot/SSE owns the visible queue.
  const inboxDrafts = createInboxDraftLedger();
  watch(current, () => { inboxChanges.value = []; inboxErrors.value = {}; });

  const input = ref("");
  const sending = ref(false);
  const scroller = ref<HTMLElement | null>(null);
  const inputBox = ref<HTMLTextAreaElement | null>(null);
  const inlineComposer = ref<InstanceType<typeof InlineComposer> | null>(null);
  const composerLayout = ref<InputLayout>("top");
  // Textarea and inline editor are two views over the same ordered document.
  const composerParts = ref<ComposerPart[]>([]);
  const syncingComposer = { value: false };

  const attachments = ref<Attachment[]>([]);
  // Undo may restore a local file after its last visible occurrence was removed.
  const composerFileCatalog = new Map<string, Attachment>();

  const composerDrafts = new Map<string, ComposerDraftSnapshot>();
  let composerDraftTimer: ReturnType<typeof setTimeout> | undefined;
  let composerDraftStorageKey = "";
  let workspaceKey = "";
  let draftFiles: ReturnType<typeof createDraftFiles> | undefined;
  let warned = false;
  function warnDraftStorage() {
    if (!warned && !viewClosed.value) showFlash(t("agentView.attach.draftStorage"), "error");
    warned = true;
  }
  // Wait for the authenticated account before reading any local draft. Agent
  // and embedded views already have separate storage keys via storeKey().
  function bindComposerDrafts(account: string) {
    const base = storeKey("pogo:composer-drafts");
    const workspace = storeKey("pogo:new-session-workspace");
    const suffix = ":user:" + encodeURIComponent(account);
    composerDraftStorageKey = base + suffix;
    workspaceKey = workspace + suffix;
    draftFiles = createDraftFiles(composerDraftStorageKey, () => t("agentView.attach.draftMissing"), warnDraftStorage);
    try {
      // Older entries contain only text and already-uploaded paths.
      for (const [legacy, scoped] of [[base, composerDraftStorageKey], [workspace, workspaceKey]]) {
        const previous = localStorage.getItem(legacy);
        if (previous !== null && localStorage.getItem(scoped) === null) {
          localStorage.setItem(scoped, previous);
          localStorage.removeItem(legacy);
        }
      }
      const parsed = JSON.parse(localStorage.getItem(composerDraftStorageKey) ?? "{}") as Record<string, StoredComposerDraftSnapshot>;
      for (const [key, draft] of Object.entries(parsed)) {
        // The catalog and the visible chips must refer to the same objects:
        // undo / inline edits must see the bytes once restoration completes.
        const catalog = new Map(draft.attachments.map(chip => [chip.key, chip]));
        for (const chip of draft.attachments) draftFiles.track(key, chip);
        composerDrafts.set(key, { ...draft, catalog });
      }
      pendingWorkspace.value = localStorage.getItem(workspaceKey);
    } catch { warnDraftStorage(); }
  }
  watch(pendingWorkspace, workspace => {
    if (!workspaceKey) return;
    if (workspace === null) localStorage.removeItem(workspaceKey);
    else localStorage.setItem(workspaceKey, workspace);
  }, { flush: "sync" });
  function activeDraftKey(): string | null { return current.value ?? (pendingWorkspace.value !== null ? NEW_SESSION_DRAFT_KEY : null); }
  function persistComposerDrafts() {
    if (composerDraftTimer !== undefined) { clearTimeout(composerDraftTimer); composerDraftTimer = undefined; }
    if (!composerDraftStorageKey) return;
    try {
      // Don't serialize object URLs, blob handles or the undo-only catalog.
      const stored = Object.fromEntries([...composerDrafts.entries()].map(([key, draft]) => {
        const { input, parts, layout, picks } = draft;
        const attachments = draft.attachments.map(({ file: _file, preview: _preview, members, ...chip }) => ({
          ...chip, members: members?.map(({ file: _bytes, ...member }) => member),
        }));
        return [key, { input, parts, layout, picks, attachments }];
      }));
      localStorage.setItem(composerDraftStorageKey, JSON.stringify(stored));
      draftFiles?.sync(composerDrafts);
    } catch { warnDraftStorage(); }
  }
  function releaseDraftPreviews(draft?: ComposerDraftSnapshot) {
    if (draft) for (const file of draft.catalog.values()) if (file.preview) URL.revokeObjectURL(file.preview);
  }
  function discardComposerDrafts(ids: string[]) {
    for (const id of ids) {
      releaseDraftPreviews(composerDrafts.get(id));
      composerDrafts.delete(id);
    }
    persistComposerDrafts();
  }
  onScopeDispose(() => {
    draftFiles?.dispose();
    for (const draft of composerDrafts.values()) releaseDraftPreviews(draft);
  });
  function saveComposerDraft(key = activeDraftKey()) {
    if (!key) return;
    composerDrafts.set(key, { input: input.value, parts: normalizeComposerParts(composerParts.value), layout: composerLayout.value, attachments: [...attachments.value], picks: [...elementPicks.value], catalog: new Map(composerFileCatalog) });
    if (composerDraftTimer !== undefined) clearTimeout(composerDraftTimer);
    composerDraftTimer = setTimeout(persistComposerDrafts, 150);
  }
  function restoreComposerDraft(key = activeDraftKey()) {
    const draft = key ? composerDrafts.get(key) : undefined;
    syncingComposer.value = true;
    try {
      input.value = draft?.input ?? "";
      composerParts.value = normalizeComposerParts(draft?.parts ?? []);
      composerLayout.value = draft?.layout ?? "top";
      attachments.value = [...(draft?.attachments ?? [])];
      elementPicks.value = [...(draft?.picks ?? [])];
      composerFileCatalog.clear();
      for (const [fileKey, file] of draft?.catalog ?? []) composerFileCatalog.set(fileKey, file);
    } finally { syncingComposer.value = false; }
    if (key && draftFiles) for (const file of attachments.value) void draftFiles.restore(key, file);
  }

  // Empty-state cards contributed by the loaded skills. Absent for a plain pogo,
  // which then keeps its one-line hint.
  const starters = ref<Starters | null>(null);
  const starterCards = computed(() => starters.value?.cards ?? []);
  const starterDialogOpen = ref(false);
  const starterCardsDialog = ref<InstanceType<typeof StarterCardsDialog> | null>(null);
  const savingStarterDraft = ref(false);
  const pickingStarter = ref(false);

  const focusAfterStarterPick = ref(false);

  // Sheets always dock on the right at full height with the conversation on
  // the left — the split workflow and shortcut sheets already established.
  // The stacked "bottom" dock tore the composer out of the conversation and
  // shrank the sheet into the bottom-right corner, so it is retired; clear
  // the legacy preference so it cannot resurrect that layout.
  localStorage.removeItem("pogo:files-layout");

  // stickToBottom follows new output only while the user is already at the bottom.
  // Scrolling up to read history and being yanked back down is the single most
  // annoying thing a streaming UI can do.
  const stickToBottom = ref(true);
  const scrollIntentUntil = { value: 0 };
  watch(stickToBottom, value => { if (!value) scrollIntentUntil.value = 0; }, { flush: "sync" });
  provideActivityReading({
    following: computed(() => stickToBottom.value && !stream.switching.value),
    pause: () => { scrollIntentUntil.value = 0; stickToBottom.value = false; },
  });

  const timeline = computed(() => {
    // liveVersion is throttled by the stream, so streaming deltas rebuild this at
    // a bounded rate instead of once per token.
    void stream.liveVersion.value;
    // pendingUser trails the settled messages: the stream's optimistic bubbles,
    // drawn on click and retired when the server echoes their client id.
    return buildTimeline(
      [...stream.messages.value, ...stream.pendingUser.value],
      stream.results.value,
      stream.live.value,
      stream.bgTasks.value,
      stream.answerReview.value,
      stream.shellTasks.value,
    );
  });

  // Plans belong to accepted user tasks, not to the entire conversation. Upload
  // placeholders and queued inbox messages have not started a task: only the
  // server's user_message can move ownership; steering keeps its parent plan.
  const todoState = computed(() => projectTaskTodos(timeline.value, new Set(stream.pendingUser.value.map(item => item.id))));
  const todos = computed(() => todoState.value.current?.todos.length ? todoState.value.current.todos : undefined);

  const busy = computed(() => stream.busy.value);
  // A run is going and its message is in the conversation (useAgentStream):
  // which exchange is the live one is decided by this, not by busy.
  const working = computed(() => stream.working.value);

  const immersiveAttention = computed(() => stream.live.value.pending_gates.length > 0);

  // Next-step chips under the latest turn: the server's generated row when it
  // names that turn, else the skills' rule matches (agent/followupPick.ts).
  // Hidden while a run is in flight or a gate is waiting: a suggestion competing
  // with an approval card is asking the user to do two things at once, and one of
  // them blocks the agent. Lives below busy/timeline on purpose: the watch below
  // evaluates it once during setup, and a computed that reads a later-declared
  // const is a blank app (TDZ).
  const followupPick = computed(() => {
    if (busy.value || !timeline.value.length) return null;
    if (stream.live.value.pending_gates.length > 0) return null;
    return pickFollowups(stream.followups.value, timeline.value, starters.value?.followups ?? []);
  });
  const followupChips = computed(() => followupPick.value?.chips ?? []);

  // Coarse local counters (agent/followupTelemetry.ts): was the row shown at all?
  // Once per turn per session — message ids restart per session, hence the prefix —
  // so streaming recomputes and reconnects cannot inflate the count.
  const followupsShownFor = new Set<string>();
  watch(followupPick, (pick) => {
    if (!pick) return;
    const key = `${current.value ?? ""}:${pick.messageId}`;
    if (followupsShownFor.has(key)) return;
    followupsShownFor.add(key);
    trackFollowup("followup.shown");
  });

  // The exchange grouping is the foldable view of the same timeline: finished
  // exchanges with a conclusion render as a work log (folded line + answer),
  // the live one stays flat. The timeline itself is untouched — the rail, the
  // todo bar and the follow-up chips all still read it.
  const exchanges = computed(() => buildConversationExchanges(timeline.value, stream.compactions.value, working.value));
  const executionLedger = createActivityExecutionLedger();
  const executionEvidence = ref<ReturnType<typeof executionLedger.update>>({ callOrigins: new Map(), endReasons: new Map() });
  provideActivityExecution(executionEvidence);
  watch([exchanges, stream.run, stream.liveVersion, stream.displaySessionId, stream.switching], () => {
    executionEvidence.value = executionLedger.update({
      sessionId: stream.switching.value ? undefined : stream.displaySessionId.value ?? undefined,
      exchanges: exchanges.value, live: stream.live.value, runInfo: stream.run.value,
    });
  }, { immediate: true });
  // What waiting for the model usually takes in this conversation, so that the
  // live line calls a wait slow only when it is (agent/runActions.ts).
  provide(usualWaitKey, computed(() => usualWait(exchanges.value.slice(-20).flatMap(exchange => exchange.turns))));
  const waitingForModel = computed(() => {
    const live = stream.live.value;
    return busy.value && stream.connected.value && !stream.switching.value && !stream.retry.value && !stream.streamError.value &&
      !live.pending_tools.length && !live.pending_gates.length && !live.pending_user_inputs.length && !live.incoming?.length &&
      !live.text && !live.thinking && stream.answerReview.value?.state !== "running" &&
      !compacting.value;
  });

  // runStartedAt backs the live header's clock for exchanges whose user message
  // carries no ts; the exchange's own startedAt wins whenever it exists.
  const runStartedAt = ref<number | undefined>(undefined);
  const liveExchangeId = computed(() =>
    working.value ? exchanges.value[exchanges.value.length - 1]?.id : null,
  );
  const liveState = computed(() => stream.live.value);
  // The live header's clock runs on estimated server time, so a skewed server
  // clock cancels out instead of showing runs as pre-aged.
  const serverClockOffset = computed(() => stream.serverOffset.value);
  const approvalPending = ref<Record<string, boolean>>({});
  const approvalErrors = ref<Record<string, string>>({});
  const approvalScope = { value: 0 };
  const approvalGateIds = computed<ReadonlySet<string>>(() => new Set(stream.switching.value ? [] : stream.live.value.pending_gates.map(g => g.gate_id)));
  provide(approvalUiKey, { pending: approvalPending, errors: approvalErrors, activeGateIds: approvalGateIds,
    serverOffset: serverClockOffset, sessionId: current, canDecide: !isDelegatedEmbed });
  watch(current, () => { approvalScope.value++; approvalPending.value = {}; approvalErrors.value = {}; }, { flush: "sync" });
  // The vision helper's per-image describes for the running exchange: step one
  // of an image turn on a text-only conversation model (see DescribeCards).
  const liveDescribes = computed(() => stream.describes.value);
  watch([busy, stream.displaySessionId], ([now, sid], [before, previousSid]) => {
    if (sid !== previousSid || (now && !before)) runStartedAt.value = now ? stream.serverNow() : undefined;
  });

  // The sidebar's working indicators: which sessions have a run in flight, keyed
  // by session id. Three sources keep it honest — loadSessions seeds it (the
  // list carries the server's busy flags), the open session's own stream updates
  // its row with no polling delay, and a slow poll reconciles runs started
  // elsewhere (a second tab, a script). Anything that leaves the sidebar a few
  // seconds stale is only ever the poll's fault, and only for other tabs' work.
  const busyIds = ref<Record<string, boolean>>({});

  const isBusy = (id: string) => busyIds.value[id] === true;

  // Of the runs in flight, those held up by a confirmation or a question —
  // from the same activity poll (GET /api/sessions/activity "waiting"). Only a
  // busy session can be waiting, so a stale entry never outlives its run.
  const waitingIds = ref<Record<string, boolean>>({});
  const isWaitingRemote = (id: string) => waitingIds.value[id] === true && isBusy(id);
  function adoptWaiting(ids: readonly string[]) {
    const next: Record<string, boolean> = {};
    for (const id of ids) next[id] = true;
    waitingIds.value = next;
  }

  // Conversations that go on by themselves at a time, after a provider's
  // usage limit (core-finish's resume_later.go): when, in Unix ms, from the
  // list rows' resume_at and the activity poll's "resuming", and the limit
  // each waits on (resume_kind, "resume_kinds"). A run starting drops the
  // plan on the server, so a busy row says it is running instead.
  const resumingAt = ref<Record<string, number>>({});
  const resumingKind = ref<Record<string, string>>({});
  const resumeAtOf = (id: string): number | undefined => (isBusy(id) ? undefined : resumingAt.value[id]);
  const resumeKindOf = (id: string): string => resumingKind.value[id] ?? "";
  function adoptResuming(plans: Readonly<Record<string, number>>, kinds: Readonly<Record<string, string>> = {}) {
    const next: Record<string, number> = {};
    const nextKinds: Record<string, string> = {};
    for (const [id, at] of Object.entries(plans)) {
      if (typeof at !== "number" || at <= 0) continue;
      next[id] = at;
      if (typeof kinds[id] === "string" && kinds[id]) nextKinds[id] = kinds[id];
    }
    resumingAt.value = next;
    resumingKind.value = nextKinds;
  }

  // adoptActivity replaces the map from the server's ids. The open session's
  // stream is the fresher source for its own row, so a poll that raced that
  // run's start must not switch the indicator back off.
  function adoptActivity(ids: string[]) {
    const next: Record<string, boolean> = {};
    for (const id of ids) next[id] = true;
    if (current.value && busy.value) next[current.value] = true;
    busyIds.value = next;
  }

  const nudgeTimer: { value: ReturnType<typeof setTimeout> | undefined } = { value: undefined };
  // A plain variable, not a ref: its `connected` must stay a ref to be read.
  const activityStream: { value: ReturnType<typeof startActivityStream> | null } = { value: null };

  onBeforeUnmount(() => {
    clearTimeout(nudgeTimer.value);
    activityStream.value?.stop();
  });

  watch(busy, (now) => {
    // switching means the value still belongs to the session being left; the
    // row it lands on after the snapshot is the new session's own business.
    if (!current.value || stream.switching.value) return;
    busyIds.value = { ...busyIds.value, [current.value]: now };
  });

  // waiting covers the gap between sending and the first token, and the same
  // gap between turns: the run is active but nothing new is on screen for it
  // yet. Tools and gate cards are their own feedback, so they suppress it.
  const waiting = computed(() => {
    const l = stream.live.value;
    return (
      busy.value &&
      !(l.text ?? "") &&
      !(l.thinking ?? "") &&
      l.pending_tools.length === 0 &&
      l.pending_gates.length === 0 &&
      (l.incoming?.length ?? 0) === 0
    );
  });

  // Context occupancy for the warning strip. The meter itself lives in the
  // composer bar; this is only the "act now" threshold.
  const ctxWindow = computed(() => contextUsageWindow(stream.run.value));
  const readContextUsage = createContextUsageReader();
  const contextReading = computed(() => readContextUsage({ used: stream.contextTokens.value, window: ctxWindow.value,
    overhead: stream.overheadTokens.value, estimated: stream.contextEstimated.value, messages: stream.messages.value, results: stream.results.value }));
  const ctxPct = computed(() => Math.round(contextReading.value.percent ?? 0));
  const ctxHigh = computed(() => (contextReading.value.percent ?? 0) >= CONTEXT_HIGH_PCT);

  // The slash-command list, in the order the hint row prints it. The web keeps
  // two: /compact, and /btw, the side question (parity 4, under Claude Code's
  // name for it). Everything the TUI's other commands did has a dedicated
  // control here (policy and model pickers, the context meter's usage popover),
  // so they lived on only as TUI habits — the TUI's own table in
  // tui/lineedit.go is untouched.
  //
  // noChip keeps a command the words typed in the box rather than a chip: the
  // words after /btw are its question, and a command chip turns back into
  // words at the first letter typed after it (readComposerToken).
  //
  // /report is offered only on the account's own assistant page, where it is
  // sent as a request rather than run (agent/workReport.ts); aliases are
  // other words the menu finds it by. It is no command chip: in the box it is
  // the report card (useComposerTokens), which keeps the period's words.
  const COMMANDS: { name: string; labelKey: string; hintKey: string; noAbbrev?: boolean; noChip?: boolean; aliases?: readonly string[] }[] = [
    { name: "/compact", labelKey: "agentView.commands.compactName", hintKey: "agentView.commands.compact", noAbbrev: true },
    { name: SIDE_QUESTION_COMMAND, labelKey: "sideQuestion.menu", hintKey: "sideQuestion.menuDescription", noChip: true },
    { name: REPORT_COMMAND, labelKey: "superAssistant.reportMenu", hintKey: "superAssistant.reportMenuDescription", noAbbrev: true, noChip: true, aliases: REPORT_ALIASES },
  ];

  // resolveCommand maps what was typed to a command: exact match wins, else the
  // first command the prefix matches. A lone "/" resolves to nothing — running
  // the first command on it would make one stray keystroke dangerous.
  //
  // noAbbrev entries are exempt from the prefix pass for the same reason, one step
  // further: "/c" matches nothing else, so without this it would expand to /compact
  // and replace model context off two keystrokes. They still appear in the hint
  // row, which is the version of the shortcut that shows the full name first.
  function resolveCommand(word: string): string | null {
    const exact = COMMANDS.find((c) => c.name === word);
    if (exact) return exact.name;
    if (word.length < 2) return null;
    return COMMANDS.find((c) => !c.noAbbrev && c.name.startsWith(word))?.name ?? null;
  }

  // Skill completion for the composer. Suggestions appear once the line is on
  // the way to the word ("/skill" without the colon counts, so the list greets
  // the typist instead of demanding exact grammar), while a path or a sentence
  // is never interrupted.
  const skills = ref<SkillInfo[]>([]);
  const skillCatalogState = ref<"loading" | "ready" | "failed">("loading");
  const mcpMethods = ref<ComposerMcpMethod[]>([]);
  const mcpCatalogState = ref<"loading" | "ready" | "failed">("loading");
  const mcpCatalogRequest = { value: 0 };
  const skillConfigDeferred = ref(false);

  const composerTokenControl = ref<InstanceType<typeof ComposerToken> | null>(null);
  const tokenPickerQuery = ref<string | null>(null);
  const tokenPickerInput = ref<HTMLInputElement | null>(null);
  const tokenPickerFocused = ref(false);
  const tokenPickerComposing = ref(false);
  const editingSkillID = ref<string | null>(null);
  const editingMcpID = ref<string | null>(null);
  const suggestionPopover = ref<HTMLElement | null>(null);
  const tokenPickerSelection = { value: [0, 0] };

  const suggestionMenuId = `composer-suggestions-${useId()}`;
  const composerCard = ref<HTMLElement | null>(null);
  const composerFocused = ref(false);
  const composerComposing = ref(false);
  const dismissedSuggestionInput = ref<string | null>(null);
  const selectedSuggestionId = ref<string | null>(null);
  const suggestionPopupStyle = ref<Record<string, string>>({});

  const officePreview = ref<OfficeReferenceSnapshot | null>(null);
  const shortcutPreview = ref<ShortcutSnapshot | null>(null);
  function updateShortcutPreview(visible: boolean) { if (!visible) shortcutPreview.value = null; }
  const inlineSlashQuery = ref<{ text: string; from: number; to: number } | null>(null);
  // In a group conversation, `@` at the caret opens the member picker.
  const inlineMentionQuery = ref<ComposerSlashQuery | null>(null);

  const textareaSlashQuery = ref<ComposerSlashQuery | null>(null);
  const textareaMentionQuery = ref<ComposerSlashQuery | null>(null);

  const composerSkillDescription = (name: string) => {
    const skill = skills.value.find(skill => skill.name === name || skill.aliases?.includes(name));
    return skill ? builtinSkillDescription(skill.name, skill.description, skill.source === "embedded") : "";
  };
  const composerSuggestionSkills = computed(() => skills.value.map(skill => ({ ...skill, description: composerSkillDescription(skill.name) })));

  function onTokenPickerBlur() {
    tokenPickerFocused.value = false;
    tokenPickerComposing.value = false;
    void nextTick(() => {
      if (!suggestionPopover.value?.contains(document.activeElement)) {
        tokenPickerQuery.value = null;
        editingSkillID.value = null;
        editingMcpID.value = null;
      }
    });
  }

  // compacting is exposed to the meter so the button can show progress: this is a
  // model call on the whole conversation and takes about as long as a turn does.
  const compacting = ref(false);

  const compaction = ref<CompactionView | null>(null);

  // The line a compaction leaves says what was summarised. One the person
  // aimed "from" a message (docs/compact-at.md) says from which: the line sits
  // where that part ends, and everything above the message is as it was.
  function compactionResult(c: NonNullable<Exchange["compaction"]>): string | undefined {
    if (c.scope === "from") {
      const start = spanStartLabel(exchanges.value, c.from);
      return start ? t("askActions.summarizedFrom", { start }) : t("askActions.summarizedFromPlain");
    }
    if (!c.before) return undefined;
    return t("agentView.compact.result", { before: c.before });
  }

  async function stop() {
    try {
      await api.cancel(current.value!);
    } catch (err) {
      showFlash(t("agentView.flash.cancelFailed", { msg: (err as Error).message }), "error");
    }
  }

  const userInputPending = ref<Record<string, boolean>>({});
  const userInputErrors = ref<Record<string, string>>({});
  const userInputScope = { value: 0 };
  watch(current, () => { userInputScope.value++; userInputPending.value = {}; userInputErrors.value = {}; }, { flush: "sync" });

  // ── Picked page elements ───────────────────────────────────────────────────
  // The picker's counterpart in the composer: picked elements wait as chips, are
  // never sent by themselves (filling, not sending — the composerIntent rule),
  // and join the message as labelled blocks after the user's own words.
  const elementPicks = ref<ElementPick[]>([]);

  const informationInserting = ref(false);
  const informationInsertSequence = { value: 0 };

  // No floating alerts in this UI: transient feedback (command output, action
  // failures) shows as one inline strip next to the retry/error notices, and
  // state feedback shows in the control that changed (picker labels, the copy
  // icon below). The strip self-clears; sticky is reserved for the fatal ones.
  const flash = ref<{ kind: "info" | "error"; text: string } | null>(null);
  let flashTimer: ReturnType<typeof setTimeout> | undefined;

  function showFlash(text: string, kind: "info" | "error" = "info", sticky = false) {
    flash.value = { kind, text };
    // The strip is drawn, not read: a reader hears it through the page's
    // live regions — a failure at once, a note when the reader is free
    // (已归档, 已复制到新会话 and the like had said nothing).
    announce(text, kind === "error" ? { now: true } : {});
    clearTimeout(flashTimer);
    if (!sticky) {
      flashTimer = setTimeout(() => (flash.value = null), kind === "error" ? 6000 : 4000);
    }
  }

  // Copy feedback is the icon itself turning into a check for a moment.
  const copiedAsk = ref<string | null>(null);

  return {
    studioAgentId, isStudio, managedChat, embedded, conversationPath, studioAgent, superAgent, studioError,
    storeKey, stream, t, locale, currentLocale, delegatedUi, delegatedUiError, viewClosed, canUse,
    unavailableTip, unsupported, sessions, models, studioCapabilities, studioCapabilitiesError,
    studioModelSyncing, studioModelDeferred, studioCapabilitiesRequest, studioToolSync, studioToolState,
    studioToolRevision, studioCapabilityRevision, studioCapabilitySnapshot, skillConfigError, studioToolPending,
    studioConfigurationError, studioConfigurationSyncing, pickerModels, studioModelTip, cwd, current,
    NEW_SESSION_DRAFT_KEY, pendingWorkspace, draftPolicyMode, draftModel, draftPolicyChosen, draftPolicyDefault,
    inboxChanges, inboxErrors, inboxDrafts, input, sending, scroller, inputBox, inlineComposer, composerLayout,
    composerParts, syncingComposer, attachments, composerFileCatalog, composerDrafts, persistComposerDrafts,
    bindComposerDrafts, discardComposerDrafts, saveComposerDraft, restoreComposerDraft, starters, starterCards, starterDialogOpen, starterCardsDialog,
    savingStarterDraft, pickingStarter, focusAfterStarterPick, stickToBottom, scrollIntentUntil, timeline,
    todoState, todos, busy, immersiveAttention, followupPick, followupChips, exchanges, executionEvidence,
    waitingForModel, runStartedAt, liveExchangeId, liveState, serverClockOffset, approvalPending, approvalErrors,
    approvalScope, approvalGateIds, liveDescribes, busyIds, isBusy, adoptActivity, waitingIds, isWaitingRemote,
    adoptWaiting, resumingAt, resumeAtOf, resumeKindOf, adoptResuming, nudgeTimer, activityStream,
    waiting, ctxWindow, contextReading, ctxPct, ctxHigh, COMMANDS, resolveCommand, skills, skillCatalogState,
    mcpMethods, mcpCatalogState, mcpCatalogRequest, skillConfigDeferred, composerTokenControl, tokenPickerQuery,
    tokenPickerInput, tokenPickerFocused, tokenPickerComposing, editingSkillID, editingMcpID, suggestionPopover,
    tokenPickerSelection, suggestionMenuId, composerCard, composerFocused, composerComposing,
    dismissedSuggestionInput, selectedSuggestionId, suggestionPopupStyle, officePreview, shortcutPreview,
    updateShortcutPreview, inlineSlashQuery, inlineMentionQuery, textareaSlashQuery, textareaMentionQuery,
    composerSkillDescription, composerSuggestionSkills, onTokenPickerBlur, compacting, compaction,
    compactionResult, stop, userInputPending, userInputErrors, userInputScope, elementPicks,
    informationInserting, informationInsertSequence, flash, showFlash, copiedAsk,
  };
}

export type PageStateApi = ReturnType<typeof usePageState>;
