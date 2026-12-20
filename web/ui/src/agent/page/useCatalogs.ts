import { onBeforeUnmount, onMounted, watch } from "vue";
import { validMcpReference } from "@/agent/mcpInvocation";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import { studioCapabilityFingerprint, syncStudioMcpCapabilities } from "@/agent/studioCapabilitySync";
import type { PageStateApi } from "./usePageState";
import type { DockApi } from "./useDock";
import type { StudioEntryApi } from "./useStudioEntry";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "models" | "current" | "skillCatalogState" | "skillConfigError" | "isStudio" | "skills" |
    "studioAgentId" | "viewClosed" | "skillConfigDeferred" | "mcpCatalogRequest" | "mcpCatalogState" |
    "mcpMethods" | "studioCapabilitiesRequest" | "studioCapabilitiesError" | "studioModelSyncing" |
    "studioModelDeferred" | "studioToolSync" | "studioToolState" | "studioCapabilitySnapshot" |
    "studioCapabilityRevision" | "studioCapabilities" | "busy" | "stream"> &
  Pick<DockApi,
    "panels"> &
  Pick<StudioEntryApi,
    "entered">;

// Loading what the composer offers: models, skills, MCP methods and Studio capabilities,
// refreshed when the configuration changes.
export function useCatalogs(page: Needs) {
  const {
    models, current, skillCatalogState, skillConfigError, isStudio, skills, studioAgentId, viewClosed,
    skillConfigDeferred, mcpCatalogRequest, mcpCatalogState, mcpMethods, studioCapabilitiesRequest,
    studioCapabilitiesError, studioModelSyncing, studioModelDeferred, studioToolSync, studioToolState,
    studioCapabilitySnapshot, studioCapabilityRevision, studioCapabilities, busy, stream, panels, entered
  } = page;

  async function loadModels() {
    try {
      models.value = (await api.models()).models;
    } catch {
      // Non-fatal: the picker just stays empty.
    }
  }

  async function loadSkills() {
    const sid = current.value;
    const request = ++skillCatalogRequest;
    skillCatalogState.value = "loading";
    skillConfigError.value = "";
    if (isStudio && !sid) { skills.value = []; return; }
    try {
      if (isStudio) {
        const synced = await api.syncStudioSkillConfig(studioAgentId, sid!);
        if (viewClosed.value || request !== skillCatalogRequest || current.value !== sid) return;
        skillConfigDeferred.value = synced.deferred;
      }
      const result = await api.skills(isStudio ? sid! : undefined);
      if (viewClosed.value || request !== skillCatalogRequest || (isStudio && current.value !== sid)) return;
      skills.value = result.skills;
      skillCatalogState.value = "ready";
    } catch (error) {
      // No fallback to a global list when a scoped request fails.
      if (request === skillCatalogRequest && (!isStudio || current.value === sid)) {
        skillConfigError.value = error instanceof Error ? error.message : String(error);
        skillCatalogState.value = "failed";
      }
    }
  }

  // The invocation catalog contains only methods callable under the effective
  // conversation policy; the MCP panel's display catalog is intentionally broader.
  async function loadMcpMethods() {
    if (isDelegatedEmbed) return;
    const sid = current.value;
    const request = ++mcpCatalogRequest.value;
    mcpCatalogState.value = "loading";
    try {
      const result = await api.tools(sid ?? undefined, isStudio ? studioAgentId : undefined);
      if (viewClosed.value || request !== mcpCatalogRequest.value || current.value !== sid) return;
      // An older host has no invocation catalog. Do not suggest methods from a
      // broader display catalog that may include disabled or conflicting entries.
      if (!Array.isArray(result.mcp_methods)) throw new Error("MCP invocation catalog unavailable");
      mcpMethods.value = result.mcp_methods.filter(method => validMcpReference(method) && method.name).map(method => ({
        server: method.server, name: method.name, ...(method.plugin_id ? { plugin_id: method.plugin_id } : {}), description: typeof method.description === "string" ? method.description : "",
      }));
      mcpCatalogState.value = "ready";
    } catch {
      if (viewClosed.value || request !== mcpCatalogRequest.value || current.value !== sid) return;
      mcpMethods.value = [];
      mcpCatalogState.value = "failed";
    }
  }

  async function loadStudioCapabilities() {
    if (!isStudio || !current.value || viewClosed.value) return;
    const sid = current.value;
    const request = ++studioCapabilitiesRequest.value;
    const isCurrent = () => !viewClosed.value && current.value === sid && request === studioCapabilitiesRequest.value;
    studioCapabilitiesError.value = "";
    studioModelSyncing.value = true;
    try {
      let result = await api.studioSessionCapabilities(studioAgentId, sid);
      if (!isCurrent()) return;
      if (result.model_sync) {
        const synced = await api.syncStudioModelConfig(studioAgentId, sid);
        if (!isCurrent()) return;
        // The response reports effective state, never a busy run's desired model.
        result = { ...result, model: synced.model, models: synced.models };
        studioModelDeferred.value = synced.deferred;
      } else studioModelDeferred.value = false;
      result = await syncStudioMcpCapabilities(result, () => api.syncStudioMcpConfig(studioAgentId, sid));
      if (!isCurrent()) return;
      studioToolSync.observeCapabilities(sid, result);
      if (result.tools_sync) await studioToolSync.sync();
      if (!isCurrent()) return;
      const toolState = studioToolState.value;
      if (toolState?.sessionId === sid) result = { ...result, tools: toolState.tools, tools_revision: toolState.revision, tools_pending: toolState.pending, tools_desired_revision: toolState.desiredRevision };
      const fingerprint = studioCapabilityFingerprint(result);
      if (fingerprint !== studioCapabilitySnapshot.value) {
        studioCapabilitySnapshot.value = fingerprint;
        studioCapabilityRevision.value++;
      }
      studioCapabilities.value = result;
    } catch (err) {
      if (!isCurrent()) return;
      studioCapabilitiesError.value = (err as Error).message;
    } finally {
      if (isCurrent()) studioModelSyncing.value = false;
    }
  }

  // Saves may emit one signal per committed policy. Coalesce them while retaining
  // a trailing refresh, so a commit during an HTTP request cannot be lost.
  let studioConfigurationRefresh: { sessionId: string; again: boolean; work: Promise<void> } | null = null;
  function refreshStudioConfiguration(): Promise<void> {
    const sid = current.value;
    if (!isStudio || !sid || viewClosed.value) return Promise.resolve();
    if (studioConfigurationRefresh?.sessionId === sid) {
      studioConfigurationRefresh.again = true;
      return studioConfigurationRefresh.work;
    }
    const refresh = { sessionId: sid, again: false, work: Promise.resolve() };
    studioConfigurationRefresh = refresh;
    refresh.work = (async () => {
      do {
        refresh.again = false;
        await loadSkills();
        if (viewClosed.value || current.value !== sid) return;
        await loadStudioCapabilities();
        if (viewClosed.value || current.value !== sid) return;
        await loadMcpMethods();
      } while (refresh.again && !viewClosed.value && current.value === sid);
    })().finally(() => { if (studioConfigurationRefresh === refresh) studioConfigurationRefresh = null; });
    return refresh.work;
  }

  // Refresh on return to a conversation and after a busy run. The server applies
  // model, MCP, Skill and native-tool policies at idle boundaries; instructions remain pinned.
  watch([busy, () => stream.switching.value], ([running, switching], [wasRunning, wasSwitching]) => {
    if (isStudio && !running && !switching && (wasRunning || wasSwitching)) {
      void refreshStudioConfiguration();
    }
  });
  watch(stream.modelChangeVersion, () => {
    // run_end may precede the server clearing its active slot. The subsequent
    // model event is the commit signal for both the model and its allowlist.
    if (current.value && !viewClosed.value && !stream.switching.value) {
      void loadModels();
      if (isStudio) {
        void refreshStudioConfiguration();
      }
    }
  });
  watch(stream.toolConfig, receipt => {
    if (!isStudio || viewClosed.value || !receipt || current.value !== receipt.sessionId) return;
    if (!studioToolSync.accept(receipt.sessionId, receipt.config)) return;
    const tools = studioToolState.value;
    if (tools && studioCapabilities.value) studioCapabilities.value = { ...studioCapabilities.value, tools: tools.tools, tools_revision: tools.revision, tools_pending: tools.pending, tools_desired_revision: tools.desiredRevision };
  });
  watch(stream.capabilitiesChanged, change => {
    if (isStudio && !viewClosed.value && change?.sessionId === current.value && !stream.switching.value) void refreshStudioConfiguration();
  });
  watch(stream.connected, connected => {
    // Replayed policy events are not current authority; reconcile after reconnect.
    if (connected && isStudio && current.value && !viewClosed.value) void refreshStudioConfiguration();
    else if (connected && !isStudio && !viewClosed.value) void loadMcpMethods();
  });
  function refreshStudioModelOnFocus() {
    // A page standing at its gate refreshes nothing: it would only be refused.
    if (!entered.value) return;
    if (isStudio && current.value && !viewClosed.value && !stream.switching.value && document.visibilityState === "visible") {
      void refreshStudioConfiguration();
    }
    else if (!viewClosed.value && !isDelegatedEmbed && document.visibilityState === "visible") void loadMcpMethods();
  }
  onMounted(() => { window.addEventListener("focus", refreshStudioModelOnFocus); document.addEventListener("visibilitychange", refreshStudioModelOnFocus); });
  onBeforeUnmount(() => { studioCapabilitiesRequest.value++; studioToolSync.select(null); window.removeEventListener("focus", refreshStudioModelOnFocus); document.removeEventListener("visibilitychange", refreshStudioModelOnFocus); });

  async function loadPanels() {
    try {
      const result = await api.panels(AbortSignal.timeout(15_000));
      if (!viewClosed.value) panels.value = result.panels;
    } catch {
      // Non-fatal: the hub just has no external tenants.
    }
  }

  let skillCatalogRequest = 0;

  return {
    loadModels, loadSkills, loadMcpMethods, loadStudioCapabilities, refreshStudioConfiguration, loadPanels,
  };
}

export type CatalogsApi = ReturnType<typeof useCatalogs>;
