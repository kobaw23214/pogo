import { computed, reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { toast } from "@/components/base";
import { confirmAction } from "@/components/base/confirm";
import { api } from "@/api/client";
import { mcpEvents } from "@/api/mcpEvents";
import { skillStateLabel } from "@/agent/skillSelection";
import type {
  MCPInfo,
  MCPProbeResult,
  MCPServeCatalog,
  MCPServeConfig,
  MCPServerConfig,
  MCPServerStatus,
} from "@/api/types";
import { buildCurlPreview } from "../mcpCurl";
import type { Unmodeled } from "./carry";
import { connectionState, type ConnectionState } from "./mcpPresentation";
import { blankMCPRow, buildMCPServer, draftProblems, mcpFileRest, rowFromMCPConfig, serveRest, type McpDraftProblems, type MCPRow } from "./mcpRows";

export type { MCPRow } from "./mcpRows";
import {
  buildServeConfig,
  rowFromServeConfig,
  serveRowProblems,
  serveStatusParts,
  type MCPServeRow,
  type ServeRowProblems,
} from "../mcpServe";
import { suggestServeURL } from "../mcpExport";
import {
  serveChecksFromInclude,
  serveIncludeFromChecks,
  servePickerModel,
  type ServePickerGroup,
  type ServePickerTool,
} from "../mcpServePicker";
import { parseMCPImport, type MCPImportEntry, type MCPImportResult } from "../mcpImport";

// ── MCP 服务 / MCP servers ───────────────────────────────────────────────────
// The mcp.json editor: the external MCP servers this agent connects to. Like
// storage and sandbox it is its own store with its own save; every edit here
// saves at once — the enabled switch, a delete, and the add/edit dialog, which
// connects once with what was typed before it saves. A file that does not
// parse still renders (with an empty config and the error on top), the same
// stance prefs takes: a broken file is when the editor is needed most.


/** The state of both MCP pages — the servers this agent connects to and how
 *  it serves others — which are two sections of one mcp.json and save
 *  together. One instance per settings dialog. */
export function useMcpSettings() {
  const { t } = useI18n();

  // The name/endpoint/filter rules live in mcpImport.ts (shared with the JSON
  // importer, so form and importer cannot drift apart) and are imported above.

  const mcpPath = ref("");
  const mcpConfigRevision = ref(0);
  const mcpLoadError = ref("");
  const mcpError = ref("");
  const mcpLoading = ref(false);
  const mcpReady = ref(false);
  const mcpSaving = ref(false);
  const mcpServers = ref<MCPRow[]>([]);
  const mcpStatusList = ref<MCPServerStatus[]>([]);
  // The saved servers map exactly as GET /api/mcp returned it: the export
  // dialog's source of truth, so an unsaved edit form can never leak into an
  // exported file.
  const mcpSavedServers = ref<Record<string, MCPServerConfig>>({});
  // mcp.json's top-level fields beyond the two sections these pages edit,
  // written back untouched by every save (carry.ts).
  const mcpTopRest = ref<Unmodeled>({});

  // ── The add / edit dialog ──────────────────────────────────────────────────
  // One dialog adds a connection three ways — an address, a command, a pasted
  // configuration — and edits an existing one. Its draft is a deep copy:
  // nothing in the list moves until the save lands. The name is the
  // servers-map key, so it can be typed only while adding; renaming is
  // delete-plus-add.
  const mcpEditing = ref<MCPRow | null>(null);
  const mcpEditingNew = ref(false);
  const mcpDialogTab = ref<"url" | "command" | "paste">("url");
  const mcpProbing = ref(false);
  const mcpProbe = ref<MCPProbeResult | null>(null);
  // Up once a save was tried, so a field is not called wrong before anyone
  // has had the chance to fill it in.
  const mcpChecked = ref(false);

  const mcpDialogOpen = computed({
    get: () => mcpEditing.value !== null,
    set: (open: boolean) => {
      if (!open) closeMCPDialog();
    },
  });

  // The first two tabs are the two kinds of entry; the third is another way in.
  watch(mcpDialogTab, (tab) => {
    if (mcpEditing.value && tab !== "paste") mcpEditing.value.kind = tab === "url" ? "http" : "stdio";
  });
  // A verdict describes what was tested: any edit of the draft retires it.
  watch(
    () => JSON.stringify(mcpEditing.value),
    () => (mcpProbe.value = null),
  );

  const mcpStatusMap = computed(() => new Map(mcpStatusList.value.map((s) => [s.name, s])));

  function statusFor(name: string): MCPServerStatus | undefined {
    return mcpStatusMap.value.get(name);
  }

  /** How one connection is doing, as the pool reports it (mcpPresentation.ts). */
  function mcpConnection(row: MCPRow): ConnectionState {
    return connectionState(row, statusFor(row.name));
  }



  /** What keeps the draft from being saved, by field (mcpRows.ts). */
  const mcpProblems = computed<McpDraftProblems>(() =>
    mcpEditing.value ? draftProblems(mcpEditing.value, { isNew: mcpEditingNew.value, taken: mcpNameSet.value }) : {},
  );

  function applyMCPView(v: MCPInfo) {
    mcpPath.value = v.path;
    mcpTopRest.value = mcpFileRest(v.config);
    mcpLoadError.value = v.load_error ?? "";
    mcpStatusList.value = v.status ?? [];
    mcpSrvCatalog.value = v.serve_catalog ?? null;
    mcpSavedServers.value = v.config?.servers ?? {};
    mcpServers.value = Object.entries(v.config?.servers ?? {})
      .map(([name, sc]) => rowFromMCPConfig(name, sc))
      .sort((a, b) => a.name.localeCompare(b.name));
    // The serve section resets only when the saved value actually moved —
    // otherwise a client-side quick save (a card's switch) would clobber the
    // operator's half-edited serve edits with the section's own echo.
    const savedJSON = JSON.stringify(v.config?.server ?? {});
    if (savedJSON !== mcpSrvSavedJSON.value) {
      mcpSrvSavedJSON.value = savedJSON;
      const row = rowFromServeConfig(v.config?.server);
      // The allowlist's live value rides server_state (it is hot-applied); the
      // file section is the fallback for backends that do not report it.
      const include = v.server_state?.include_tools ?? v.config?.server?.include_tools;
      row.includeText = (include ?? []).join(", ");
      mcpSrv.value = row;
      mcpSrvChecks.value = serveChecksFromInclude(include ?? [], v.serve_catalog);
      mcpSrvRowSnapshot.value = JSON.stringify(row);
    }
    mcpSrvState.value = v.server_state ?? null;
  }

  // ── 本机作为 MCP 服务端 / This machine as an MCP server ──────────────────────
  // mcp.json's second section: how this agent serves *others* over /mcp and
  // /sse. One form with its own save (no immediate PUTs here, unlike the card
  // switches); every save anywhere on the sheet is wholesale over both
  // sections, so the client saves re-send the serve section's last *saved*
  // shape (mcpSrvSavedJSON), never the half-edited form.

  const mcpSrv = ref<MCPServeRow>(rowFromServeConfig(undefined));
  const mcpSrvSavedJSON = ref("");
  const mcpSrvRowSnapshot = ref("");
  const mcpSrvState = ref<MCPInfo["server_state"] | null>(null);
  const mcpSrvAdvOpen = ref(false);

  // The grouped check tree over GET /api/mcp's serve_catalog (null on older
  // backends or a failed load — the comma box stays as the fallback then).
  // includeText remains the save's source of truth: every toggle rewrites it
  // through serveIncludeFromChecks, so validation and the save path are
  // exactly the text box's.
  const mcpSrvCatalog = ref<MCPServeCatalog | null>(null);
  const mcpSrvChecks = ref<Set<string>>(new Set());

  const mcpSrvPickSects = computed(() => {
    const groups = servePickerModel(mcpSrvCatalog.value);
    const byKind = (k: ServePickerGroup["kind"]) => groups.filter((g) => g.kind === k);
    const sects: { id: string; title: string; empty: string; groups: ServePickerGroup[] }[] = [];
    const builtin = byKind("builtin");
    if (builtin.length) sects.push({ id: "builtin", title: t("settingsDialog.mcpSrvPickBuiltin"), empty: "", groups: builtin });
    sects.push({ id: "skill", title: t("settingsDialog.mcpSrvPickSkills"), empty: t("settingsDialog.mcpSrvPickNoSkills"), groups: byKind("skill") });
    sects.push({ id: "forward", title: t("settingsDialog.mcpSrvPickForward"), empty: t("settingsDialog.mcpSrvPickNoServers"), groups: byKind("forward") });
    // The runtime section renders only when the catalog carries the field at
    // all — older backends without it get exactly the old three sections.
    if (mcpSrvCatalog.value?.runtime) {
      sects.push({ id: "runtime", title: t("settingsDialog.mcpSrvPickRuntime"), empty: t("settingsDialog.mcpSrvPickNoRuntime"), groups: byKind("runtime") });
    }
    return sects;
  });

  // A forward group whose server is not connected greys out (the tools are
  // stale at best, and the pool will re-list them on reconnect); a runtime
  // package greys out unless it is available (revoked / needs_configuration …).
  function serveGroupDown(g: ServePickerGroup): boolean {
    if (g.kind === "forward") return g.serverState !== "connected";
    if (g.kind === "runtime") return g.serverState !== "available";
    return false;
  }

  function serveGroupStateText(g: ServePickerGroup): string {
    return t(g.serverState === "connecting" ? "mcpSettings.stateConnecting" : "mcpSettings.stateDownPlain");
  }

  function serveGroupDownHint(g: ServePickerGroup): string {
    if (g.kind === "runtime") return t("settingsDialog.mcpSrvPickRuntimeDown", { state: skillStateLabel(g.serverState) || g.serverState });
    return t("settingsDialog.mcpSrvPickServerDown", { state: serveGroupStateText(g) });
  }

  function serveGroupOn(g: ServePickerGroup): boolean {
    return g.tools.length > 0 && g.tools.every((x) => mcpSrvChecks.value.has(x.name));
  }

  function serveGroupPart(g: ServePickerGroup): boolean {
    const n = serveGroupCount(g);
    return n > 0 && n < g.tools.length;
  }

  function serveGroupCount(g: ServePickerGroup): number {
    return g.tools.filter((x) => mcpSrvChecks.value.has(x.name)).length;
  }

  function serveGroupLabel(g: ServePickerGroup): string {
    if (g.kind === "forward") return g.serverName ?? g.id;
    if (g.kind === "runtime") return g.version ? `${g.packageName}@${g.version}` : (g.packageName ?? g.id);
    return g.wildcard ?? g.tools.map((x) => x.name).join(", ");
  }

  function serveToolSub(tool: ServePickerTool): string {
    return tool.description || (tool.title && tool.title !== tool.name ? tool.name : "");
  }

  function applyServeChecks(next: Set<string>) {
    mcpSrvChecks.value = next;
    mcpSrv.value.includeText = serveIncludeFromChecks(next, mcpSrvCatalog.value).join(", ");
  }

  function toggleServeTool(name: string, on: boolean) {
    const next = new Set(mcpSrvChecks.value);
    if (on) next.add(name);
    else next.delete(name);
    applyServeChecks(next);
  }

  function toggleServeGroup(g: ServePickerGroup, on: boolean) {
    const next = new Set(mcpSrvChecks.value);
    for (const x of g.tools) {
      if (on) next.add(x.name);
      else next.delete(x.name);
    }
    applyServeChecks(next);
  }

  const mcpSrvDirty = computed(() => JSON.stringify(mcpSrv.value) !== mcpSrvRowSnapshot.value);
  /** How many fields of the serving form a save would change. */
  const mcpSrvChangeCount = computed(() => {
    if (!mcpSrvRowSnapshot.value) return 0;
    const saved = JSON.parse(mcpSrvRowSnapshot.value) as Record<string, unknown>;
    const now = mcpSrv.value as unknown as Record<string, unknown>;
    return Object.keys({ ...saved, ...now }).filter((key) => JSON.stringify(saved[key]) !== JSON.stringify(now[key])).length;
  });
  /** The serving form back to what was last loaded or saved. */
  function discardMCPServe() {
    mcpSrvChecked.value = false;
    if (!mcpSrvRowSnapshot.value) return;
    const row = JSON.parse(mcpSrvRowSnapshot.value) as MCPServeRow;
    mcpSrv.value = row;
    const include = row.includeText.split(",").map((s) => s.trim()).filter(Boolean);
    mcpSrvChecks.value = serveChecksFromInclude(include, mcpSrvCatalog.value ?? undefined);
  }
  const mcpSrvParts = computed(() => serveStatusParts(mcpSrvState.value));
  // An env-sourced effective config means the POGO_MCP* variables have taken
  // over: editing the file changes nothing, so the form says so and disables.
  const mcpSrvEnvTaken = computed(() => mcpSrvParts.value.source === "env");

  /** How the service is doing, as the server runs it (not as the form reads):
   *  the words at the right of the panel's head. */
  const mcpSrvStatus = computed(() => {
    const p = mcpSrvParts.value;
    if (!p.on) return { tone: "quiet" as const, key: "serveOff", dot: false };
    return p.tokenRequired ? { tone: "ok" as const, key: "serveOnToken", dot: true } : { tone: "warn" as const, key: "serveOnOpen", dot: true };
  });

  /** Where other agents connect: each endpoint under this page's own origin. */
  const mcpSrvAddresses = computed(() => mcpSrvParts.value.endpoints.map((endpoint) => suggestServeURL([endpoint])));

  // What keeps the form from being saved is said under its field, once a save
  // was tried (the connection dialog's rule), never while it is being filled in.
  const mcpSrvChecked = ref(false);
  const mcpSrvProblems = computed<ServeRowProblems>(() => serveRowProblems(mcpSrv.value));

  // The serve section's save: check, then PUT both sections — the client map
  // from the current rows, the serve section from the form.
  async function saveMCPServe() {
    mcpSrvChecked.value = true;
    if (Object.keys(mcpSrvProblems.value).length) return;
    const servers: Record<string, MCPServerConfig> = {};
    for (const r of mcpServers.value) servers[r.name] = buildMCPServer(r);
    // The section's fields the form has no control for ride along as saved.
    const saved: unknown = mcpSrvSavedJSON.value ? JSON.parse(mcpSrvSavedJSON.value) : {};
    if (await putMCPConfig({ servers, server: { ...serveRest(saved), ...buildServeConfig(mcpSrv.value) } }, t("settingsDialog.mcpSrvSaved"))) {
      mcpSrvChecked.value = false;
    }
  }

  async function loadMCP() {
    mcpLoading.value = true;
    mcpError.value = "";
    try {
      applyMCPView(await api.getMCP());
      mcpReady.value = true;
    } catch (err) {
      // A failed refresh keeps the cards already on screen — clearing them was
      // a destructive flash of the same family the models module had. The
      // first load starts empty anyway, so nothing is lost by keeping stale.
      mcpError.value = err instanceof Error ? err.message : String(err);
    } finally {
      mcpLoading.value = false;
    }
  }

  // Connects are asynchronous — the pool reconciles in the background, so right
  // after a save or a retry a row reads "connecting" at best. A few cheap
  // status reads catch the outcome; the last allows a command its whole
  // startup time.
  function scheduleMCPStatusPoll() {
    for (const ms of [800, 2000, 5000, 12000]) {
      window.setTimeout(() => {
        api
          .mcpStatus()
          .then((r) => (mcpStatusList.value = r.status ?? []))
          .catch(() => {});
      }, ms);
    }
  }

  // putMCP is every save's shared tail: the whole servers map goes up, the
  // answer (file + live status) comes back into the rows, and the status poll
  // picks up the connections the reconcile just started.
  async function putMCP(rows: MCPRow[], okMsg: string): Promise<boolean> {
    const servers: Record<string, MCPServerConfig> = {};
    for (const r of rows) {
      const name = r.name.trim();
      if (!name) continue;
      servers[name] = buildMCPServer(r);
    }
    return putMCPServers(servers, okMsg);
  }

  // putMCPConfig is every save's shared tail: the PUT is wholesale over both
  // mcp.json sections, the answer (file + live status) comes back into the
  // rows, and the status poll picks up the connections the reconcile just
  // started.
  async function putMCPConfig(body: { servers: Record<string, MCPServerConfig>; server: MCPServeConfig }, okMsg: string): Promise<boolean> {
    mcpSaving.value = true;
    mcpError.value = "";
    try {
      const disabling = Object.entries(body.servers).filter(([name, next]) =>
        next.enabled === false && mcpSavedServers.value[name] && mcpSavedServers.value[name].enabled !== false
      ).map(([name]) => name);
      if (disabling.length) {
        // Check the persisted bindings at the point of saving, including imports.
        const settings = await mcpEvents.settings().catch(() => null);
        const affected = disabling.filter(name => !settings?.source_bindings || settings.source_bindings[name] > 0);
        if (affected.length && !await confirmAction({
          title: t("mcpEvents.disableSource"),
          body: t("mcpEvents.disableImpact", { names: affected.join(", ") }),
          confirm: t("mcpEvents.disableSource"), cancel: t("common.cancel"),
        })) return false;
      }
      applyMCPView(await api.saveMCP({ ...mcpTopRest.value, ...body }));
      mcpConfigRevision.value++;
      if (okMsg) toast(okMsg, { tone: "success" });
      scheduleMCPStatusPoll();
      return true;
    } catch (err) {
      mcpError.value = err instanceof Error ? err.message : String(err);
      toast(t("settingsDialog.saveFailed", { msg: mcpError.value }), { tone: "error" });
      return false;
    } finally {
      mcpSaving.value = false;
    }
  }

  // putMCPServers is the client side's save: the new servers map, with the
  // serve section re-sent at its last *saved* shape — wholesale means every
  // save names both sections, and the half-edited serve form is not this
  // save's business.
  async function putMCPServers(servers: Record<string, MCPServerConfig>, okMsg: string): Promise<boolean> {
    const server = (mcpSrvSavedJSON.value ? JSON.parse(mcpSrvSavedJSON.value) : {}) as MCPServeConfig;
    return putMCPConfig({ servers, server }, okMsg);
  }


  function openMCPAdd(tab: "url" | "command" | "paste" = "url") {
    const row = blankMCPRow();
    row.kind = tab === "command" ? "stdio" : "http";
    mcpEditing.value = row;
    mcpEditingNew.value = true;
    mcpDialogTab.value = tab;
    mcpChecked.value = false;
    mcpError.value = "";
    mcpImportText.value = "";
  }

  function openMCPEdit(row: MCPRow) {
    mcpEditing.value = JSON.parse(JSON.stringify(row)) as MCPRow;
    mcpEditingNew.value = false;
    mcpDialogTab.value = row.kind === "http" ? "url" : "command";
    mcpChecked.value = false;
    mcpError.value = "";
  }

  function closeMCPDialog() {
    mcpEditing.value = null;
    mcpProbe.value = null;
  }

  /**
   * The dialog's save. It connects once with the draft first and saves only
   * what connected; the verdict stays in the dialog either way. A draft that
   * does not connect can still be saved by asking again (`force`): a server
   * that is down today, or whose variable is set tomorrow, may be the right
   * entry all the same. An entry switched off is not dialed at all.
   */
  async function saveMCP(force = false) {
    const draft = mcpEditing.value;
    if (!draft || mcpProbing.value || mcpSaving.value) return;
    mcpChecked.value = true;
    if (Object.keys(mcpProblems.value).length) return;
    if (!force && draft.enabled) {
      mcpProbing.value = true;
      try {
        // An entry that is already saved holds its secrets as stand-ins; its
        // name tells the server which saved values to test with.
        mcpProbe.value = await api.probeMCP(buildMCPServer(draft), mcpEditingNew.value ? "" : draft.name.trim());
      } catch (err) {
        mcpProbe.value = { ok: false, error: err instanceof Error ? err.message : String(err) };
      } finally {
        mcpProbing.value = false;
      }
      if (!mcpProbe.value.ok) return;
    }
    const name = draft.name.trim();
    const row = { ...draft, name };
    const rows = mcpEditingNew.value ? [...mcpServers.value, row] : mcpServers.value.map((r) => (r.name === name ? row : r));
    // The verdict leaves with the dialog, so the toast carries it on.
    const found = mcpProbe.value?.ok ? (mcpProbe.value.tools?.length ?? 0) : undefined;
    if (await putMCP(rows, "")) {
      closeMCPDialog();
      toast(found === undefined ? t("mcpSettings.saved") : t("mcpSettings.savedTools", { n: found }, found), { tone: "success" });
    }
  }

  async function toggleMCPEnabled(row: MCPRow) {
    if (mcpSaving.value) return;
    const updated = mcpServers.value.map(current =>
      current.name === row.name ? { ...current, enabled: !row.enabled } : current
    );
    await putMCP(updated, "");
  }

  /** Asks, then removes one connection. Reports whether it went. */
  async function removeMCPServer(row: MCPRow): Promise<boolean> {
    const sure = await confirmAction({
      title: t("mcpSettings.removeTitle", { name: row.name }),
      body: t("mcpSettings.removeBody"),
      confirm: t("mcpSettings.removeYes"),
      cancel: t("common.cancel"),
      danger: true,
    });
    if (!sure) return false;
    return putMCP(mcpServers.value.filter((r) => r.name !== row.name), "");
  }

  // Redial one connection now instead of at the end of the pool's backoff: the
  // answer is the status list with that server "connecting", and the polls
  // that follow say how it went.
  const mcpRetrying = reactive(new Set<string>());

  async function retryMCP(row: MCPRow) {
    if (mcpRetrying.has(row.name)) return;
    mcpRetrying.add(row.name);
    try {
      mcpStatusList.value = (await api.reconnectMCP(row.name)).status ?? [];
      scheduleMCPStatusPoll();
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err), { tone: "error" });
    } finally {
      mcpRetrying.delete(row.name);
    }
  }

  // The equivalent curl: the connection test's own dance as runnable commands,
  // from the live draft so unsaved edits show. The templates are pure
  // functions in mcpCurl.ts.
  async function copyMCPCurl() {
    if (!mcpEditing.value) return;
    try {
      await navigator.clipboard.writeText(buildCurlPreview(buildMCPServer(mcpEditing.value)));
      toast(t("settingsDialog.mcpCurlCopied"), { tone: "success" });
    } catch {
      toast(t("settingsDialog.copyFailed"), { tone: "error" });
    }
  }

  // ── JSON 导入 / 示例模板 ─────────────────────────────────────────────────────
  // The import dialog: paste or pick a JSON file (pogo's "servers" root or the
  // ecosystem's "mcpServers"), parse it into a preview of per-entry verdicts,
  // then merge the valid ones into the servers map with one PUT. The mapping
  // and the rules live in mcpImport.ts as pure functions; here is only the
  // dialog's state machine.

  const mcpImportText = ref("");
  // Parsed as it is typed or pasted: the verdicts below the box always
  // describe the text in it, so the import never acts on stale text.
  const mcpImportParsed = computed<MCPImportResult | null>(() => (mcpImportText.value.trim() ? parseMCPImport(mcpImportText.value) : null));

  const mcpImportableCount = computed(() => {
    const p = mcpImportParsed.value;
    return p && p.ok ? p.entries.filter((e) => e.config).length : 0;
  });

  const mcpNameSet = computed(() => new Set(mcpServers.value.map((r) => r.name)));

  // The ignored-field footnote, one "name: field, field" segment per entry.
  const mcpImportIgnoredText = computed(() => {
    const p = mcpImportParsed.value;
    if (!p || !p.ok) return "";
    return p.entries
      .filter((e) => e.ignored.length)
      .map((e) => `${e.name}: ${e.ignored.join(", ")}`)
      .join("; ");
  });

  function mcpImportErrText(e: MCPImportEntry): string {
    if (!e.error) return "";
    return t(`settingsDialog.mcpImportErr_${e.error.code}`, e.error.params ?? {});
  }

  // Confirm merges every valid entry over the current map — same name means
  // overwrite, which the preview has already announced.
  async function confirmMCPImport() {
    const p = mcpImportParsed.value;
    if (!p || !p.ok) return;
    const valid = p.entries.filter((e) => e.config);
    if (!valid.length) return;
    const merged: Record<string, MCPServerConfig> = {};
    for (const r of mcpServers.value) merged[r.name] = buildMCPServer(r);
    for (const e of valid) merged[e.name] = e.config!;
    if (await putMCPServers(merged, "")) {
      closeMCPDialog();
      toast(t("settingsDialog.mcpImported", { n: valid.length }), { tone: "success" });
    }
  }

  // The example template, on the ecosystem's mcpServers root so it doubles as
  // documentation for the import door: one http entry against a local
  // pogo/malagent server, one stdio entry parked disabled. Standard JSON — no
  // comments; the explicit timeout values carry the defaults' documentation.
  function downloadMCPSample() {
    const sample = {
      mcpServers: {
        "malagent-local": {
          url: "http://127.0.0.1:7778/mcp",
          bearer_token_env: "MALAGENT_MCP_TOKEN",
          include_tools: ["mal.*", "agent_*"],
          trust: false,
          startup_timeout_ms: 10000,
          tool_timeout_ms: 120000,
        },
        "filesystem-parked": {
          enabled: false,
          command: "npx",
          args: ["-y", "@modelcontextprotocol/server-filesystem", "/path/to/workspace"],
          env: { API_KEY: "$MY_SERVICE_API_KEY" },
        },
      },
    };
    const blob = new Blob([JSON.stringify(sample, null, 2)], { type: "application/json" });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = "mcp-servers-example.json";
    a.click();
    URL.revokeObjectURL(a.href);
  }

  // ── MCP 导出 / MCP export ───────────────────────────────────────────────────
  // Both entries open the same dialog (McpExportDialog.vue) in two modes: the
  // client sheet exports selected saved servers, the serving sheet exports one
  // connection entry for calling this machine. The mapping rules live in
  // mcpExport.ts; here is only which mode is open and what data feeds it.
  const mcpExportVisible = ref(false);
  const mcpExportMode = ref<"client" | "serve">("client");

  const mcpExportList = computed(() => Object.entries(mcpSavedServers.value).map(([name, config]) => ({ name, config })));

  // The saved token_env name seeds the serve export's variable-name field; the
  // token value itself is never read here.
  const mcpSrvSavedTokenEnv = computed(() => {
    if (!mcpSrvSavedJSON.value) return "";
    try {
      return (JSON.parse(mcpSrvSavedJSON.value) as MCPServeConfig).token_env ?? "";
    } catch {
      return "";
    }
  });

  function openMCPExport(mode: "client" | "serve") {
    mcpExportMode.value = mode;
    mcpExportVisible.value = true;
  }

  return {
    mcpConfigRevision, mcpPath, mcpLoadError, mcpError, mcpLoading, mcpReady, mcpSaving, mcpServers, mcpConnection,
    mcpEditing, mcpEditingNew, mcpDialogTab, mcpDialogOpen, mcpProbing, mcpProbe, mcpChecked, mcpProblems,
    loadMCP, openMCPAdd, openMCPEdit, closeMCPDialog, saveMCP, toggleMCPEnabled, removeMCPServer, mcpRetrying, retryMCP, copyMCPCurl,
    mcpSrv, mcpSrvRowSnapshot, mcpSrvState, mcpSrvAdvOpen, mcpSrvCatalog, mcpSrvChecks, mcpSrvPickSects,
    serveGroupDown, serveGroupDownHint, serveGroupOn, serveGroupPart, serveGroupCount, serveGroupLabel, serveToolSub,
    toggleServeTool, toggleServeGroup, mcpSrvDirty, mcpSrvChangeCount, discardMCPServe, mcpSrvParts, mcpSrvEnvTaken,
    mcpSrvStatus, mcpSrvAddresses, mcpSrvChecked, mcpSrvProblems, saveMCPServe,
    mcpImportText, mcpImportParsed, mcpImportableCount, mcpNameSet, mcpImportIgnoredText,
    mcpImportErrText, confirmMCPImport, downloadMCPSample,
    mcpExportVisible, mcpExportMode, mcpExportList, mcpSrvSavedTokenEnv, openMCPExport,
  };
}

export type McpSettingsStore = ReturnType<typeof useMcpSettings>;
