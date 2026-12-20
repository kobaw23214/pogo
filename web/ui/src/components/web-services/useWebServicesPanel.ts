import { computed, inject, onScopeDispose, ref, shallowRef, watch } from "vue";
import { announce } from "@/agent/announcer";
import { observeActivityNudges } from "@/agent/activityNudges";
import { useWebServices } from "@/agent/useWebServices";
import type { WebServiceRevealHandle } from "@/agent/useWebServiceLinkReveal";
import { api } from "@/api/client";
import { failureCode, failureText, serviceReason } from "@/api/webServiceErrors";
import { pendingWebServiceOpen, validWebServiceGrant, type DeletedWebService, type OpenWebServiceRequest, type WebServiceChange, type WebServiceGrant, type WebServiceRecord } from "@/api/webServices";
import { buildOver, isGrant, unitRecord, webUnitsApi, type BuildChange, type BuildRun, type ImportProblem, type ImportResult, type SharedUnit, type UnitPlatform, type UnitQuota, type WebUnit, type WorkspaceCopy } from "@/api/webUnits";
import { getLocale, gt } from "@/i18n";
import { randomUUID } from "@/utils/uuid";
import { webServicesPanelKey } from "./panelKey";
import { baseStatus, newerBuild, railMark, railMarks, serviceBuilding, serviceStatus, serviceSwapping, sharedUnitItem, siteItem, sortServices, unitItem, type ServiceItem } from "./model";
import { versionName } from "./versionLabel";

/**
 * The page's Web services (ui-details 49 to 53): the standing services of the
 * Agent on show, and the ones that go with the conversation on show. One
 * source for the rail's mark, the panel and whatever in the conversation
 * points at a service; it lives with the page, so the mark is right before the
 * panel was ever opened.
 *
 * The server is asked once when the page opens and told of changes after that:
 * a service's record and its builds come with the conversation's stream, and
 * every page of the account is nudged to look when something else changed. A
 * slow poll stands behind both, a quick one while something is under way.
 */
export interface PanelContext {
  /** The Agent whose page this is; "" where there are no Web services at all (an embedded page). */
  agentId: string;
  sessionId: string | null;
  displaySessionId: string | null;
  switching: boolean;
  connected: boolean;
  change?: WebServiceChange | null;
  buildChange?: BuildChange | null;
  /** The panel is the sheet on show. */
  open: boolean;
  /** A group conversation: its services are the group's, and nobody's to keep. */
  room: boolean;
  /** The account that is signed in, "" where there are no accounts; whether it may change the platform's settings; and what the Agent is called. */
  me: string;
  admin: boolean;
  agentName: string;
}

export interface UnitRef { unitId: string; label: string }
export interface PanelEvents {
  /** Show the panel. */
  show(): void;
  showFiles?(): void;
  openSite(request: OpenWebServiceRequest): void;
  openUnit(request: UnitRef): void;
  siteDeleted(request: DeletedWebService): void;
  unitDeleted(unitId: string): void;
  /** A conversation's service became a standing one: what showed it shows the unit now. */
  kept(request: { sessionId: string; serviceId: string; unitId: string; label: string }): void;
  /** Bring a conversation of the page's Agent up: the one its Agent looks into a service in (ui-details 58). */
  openConversation?(sessionId: string): void;
  /** A working copy's preview, as a tab of the right column (ui-details 57). */
  openPreview?(request: PreviewTabRequest): void;
}

/** What a preview's tab shows: the copy in the workspace of conversation `sid`; what the service and the tab are called. */
export interface PreviewTabRequest { sid: string; serviceId: string; root: string; name: string; label: string }

export type UnitTab = "overview" | "versions" | "files" | "resources" | "config" | "logs";
export type SiteTab = "overview" | "builds" | "config" | "logs";
/** Where in the panel the person is. A version, a build's output or a file stands in place of its tab. */
export type PanelPlace =
  | { kind: "list" }
  | { kind: "unit"; id: string; tab: UnitTab; version?: number; /** The version that one is shown against, where it is not the one it was made from. */ against?: number; file?: string; output?: string }
  | { kind: "site"; id: string; tab: SiteTab; output?: string };

/** Changed files, and the version they were changed from. */
export interface UnitDrafts { base: number; files: Record<string, string> }

/** Whether there are Web services here: not known yet, yes, or not set up on this deployment. */
export type PanelSupport = "unknown" | "on" | "off";

export function useWebServicesPanel(context: () => PanelContext, events: PanelEvents) {
  // ── the conversation's own ────────────────────────────────────────────────
  const sites = useWebServices(() => {
    const { agentId, sessionId, displaySessionId, switching, connected, change } = context();
    return { sessionId, enabled: !!agentId && !!sessionId && sessionId === displaySessionId && !switching, connected, change };
  }, (request) => {
    if (place.value.kind === "site" && place.value.id === request.serviceId) place.value = { kind: "list" };
    events.siteDeleted(request);
  });

  // ── the Agent's standing ones ─────────────────────────────────────────────
  const units = shallowRef<WebUnit[]>([]);
  const sharedUnits = shallowRef<SharedUnit[]>([]);
  const workspaceRequest = shallowRef<{ sid: string; copy: WorkspaceCopy } | null>(null);
  /** On no Agent any more. They run on, and can be put on this one. */
  const detachedUnits = shallowRef<WebUnit[]>([]);
  /** Whether a standing service's builds can be looked at: "absent" is a server without those routes. */
  const unitBuilds = ref<"unknown" | "on" | "absent">("unknown");
  const quota = shallowRef<UnitQuota | null>(null), platform = shallowRef<UnitPlatform | null>(null);
  /** What the server says about standing services: "absent" is a server without them. */
  const unitSupport = ref<"unknown" | "on" | "off" | "absent">("unknown");
  const unitsLoaded = ref(false), unitsLoading = ref(false), unitsFailure = shallowRef<unknown>(null);
  const unitBusy = ref<Record<string, string>>({}), unitProblems = ref<Record<string, string>>({});
  const builds = shallowRef<Record<string, BuildRun>>({});
  const place = ref<PanelPlace>({ kind: "list" });
  /** Said at the top of the list once: a link to a service that is not there any more. */
  const notice = ref("");
  /** A link asked for the panel: it stays, whatever it has to say. */
  const linked = ref(false);
  /** Recovery only for drafts created by the previous panel. New edits live in workspace files. */
  const drafts = ref<Record<string, UnitDrafts>>({});
  let disposed = false, epoch = 0, mutations = 0, again = false, askedAt = 0;
  let work: Promise<void> | undefined, controller: AbortController | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined, soon: ReturnType<typeof setTimeout> | undefined;

  const active = () => !disposed && !!context().agentId;
  const hidden = () => typeof document !== "undefined" && document.visibilityState === "hidden";

  function load(): Promise<void> {
    if (!active()) return Promise.resolve();
    if (work) { again = true; return work; }
    const task = loadUnits().finally(() => {
      if (work !== task) return;
      work = undefined;
      if (again) { again = false; void load(); }
    });
    work = task;
    return task;
  }
  async function loadUnits() {
    const mine = epoch, before = mutations, { agentId } = context();
    clearTimeout(timer);
    controller?.abort();
    const abort = new AbortController(); controller = abort;
    const deadline = setTimeout(() => abort.abort(), 20_000);
    unitsLoading.value = true; askedAt = Date.now();
    const current = () => !disposed && mine === epoch && agentId === context().agentId;
    try {
      const result = await webUnitsApi.list(abort.signal);
      if (!current()) return;
      if (!result || !Array.isArray(result.units)) throw new Error(gt("webServices.invalidResponse"));
      // Something was done to a service while this answer was on its way: it may
      // be from before that. Ask once more.
      if (before !== mutations) { again = true; return; }
      install(result.units.filter(unit => unit && typeof unit.id === "string"));
      sharedUnits.value = result.shared_units ?? [];
      quota.value = result.quota ?? null; platform.value = result.platform ?? null;
      unitSupport.value = "on"; unitsLoaded.value = true; unitsFailure.value = null;
    } catch (cause) {
      if (!current()) return;
      const code = failureCode(cause), status = (cause as { status?: number })?.status;
      if (code === "FEATURE_DISABLED") unitSupport.value = "off";
      // A server that has no such route yet answers as for any unknown address.
      else if (status === 404 && !code) unitSupport.value = "absent";
      else { if (unitSupport.value === "unknown" && status !== undefined) unitSupport.value = "on"; unitsFailure.value = cause; }
    } finally {
      clearTimeout(deadline);
      if (current()) { unitsLoading.value = false; schedule(); }
    }
  }
  function schedule() {
    clearTimeout(timer);
    if (!active() || unitSupport.value === "off" || unitSupport.value === "absent") return;
    const moving = [...units.value, ...detachedUnits.value].some(unit => { const item = unitItem(unit, builds.value[unit.service_id]); return serviceBuilding(item) || serviceSwapping(item) || ["starting", "stopping", "deleting"].includes(serviceStatus(item).key); });
    const wait = context().open ? (moving ? 3000 : 15_000) : moving ? 8000 : 60_000;
    timer = setTimeout(() => { if (hidden()) schedule(); else void load(); }, wait);
  }
  /** Several changes in a row are one look. */
  function loadSoon() {
    clearTimeout(soon);
    if (active() && unitSupport.value !== "off" && unitSupport.value !== "absent") soon = setTimeout(() => void load(), 250);
  }
  /** A unit of another Agent has no place here, unless that Agent is gone: then it is on none. */
  const mine = (unit: WebUnit) => unit.agent === context().agentId;
  function install(all: WebUnit[]) {
    const before = [...units.value, ...detachedUnits.value], was = units.value;
    units.value = all.filter(mine);
    detachedUnits.value = all.filter(unit => !mine(unit) && unit.detached === true);
    const here = [...units.value, ...detachedUnits.value];
    for (const unit of before) if (!here.some(other => other.id === unit.id)) goneUnit(unit.id);
    tell(was, units.value);
  }
  function accept(unit: WebUnit) {
    if (!unit || typeof unit.id !== "string") return;
    const before = units.value, put = (list: WebUnit[]) => list.some(other => other.id === unit.id) ? list.map(other => other.id === unit.id ? unit : other) : [...list, unit], drop = (list: WebUnit[]) => list.filter(other => other.id !== unit.id);
    units.value = mine(unit) ? put(before) : drop(before);
    detachedUnits.value = !mine(unit) && unit.detached === true ? put(detachedUnits.value) : drop(detachedUnits.value);
    tell(before, units.value);
  }
  function goneUnit(id: string) {
    delete unitProblems.value[id];
    delete drafts.value[id];
    if (place.value.kind === "unit" && place.value.id === id) place.value = { kind: "list" };
    events.unitDeleted(id);
  }

  // What changed is said once, politely, and only to someone who is looking at
  // the panel (ui-details 46, 50).
  function tell(before: WebUnit[], after: WebUnit[]) {
    if (!context().open || !unitsLoaded.value) return;
    for (const unit of after) {
      const old = before.find(other => other.id === unit.id);
      if (!old) continue;
      const was = baseStatus(unitItem(old)).key, now = baseStatus(unitItem(unit)).key, name = unit.name;
      if (old.activation && !unit.activation && unit.current_version === old.activation.version && old.current_version !== unit.current_version && now === "running") announce(gt("webServicePanel.said.swapped", { name, n: versionName(unit.current_version_label, unit.current_version) }));
      else if (old.activation && !unit.activation && unit.current_version !== old.activation.version && old.activation.version !== old.current_version) announce(gt("webServicePanel.said.notSwapped", { name, n: versionName(old.activation.version_label, old.activation.version) }));
      else if (was !== now && now === "running" && was !== "unresponsive") announce(gt("webServicePanel.said.running", { name }));
      else if (was !== now && now === "stopped") announce(gt("webServicePanel.said.stopped", { name }));
      else if (was !== now && now === "failed") announce(gt("webServicePanel.said.failed", { name, reason: serviceReason(unit.last_error) }));
    }
  }

  // ── pushed ────────────────────────────────────────────────────────────────
  function acceptRecord(record: WebServiceRecord) {
    if (!record.unit) return;
    const unit = [...units.value, ...detachedUnits.value].find(other => other.id === record.unit);
    if (unit && record.phase !== "deleted" && record.generation >= unit.generation) {
      // What the record says is shown at once; the rest of it (the version it
      // runs, what is being put into use) is asked for.
      accept({ ...unit, state: unit.state === "deleting" ? unit.state : record.state, phase: record.phase, generation: record.generation, running: !["stopped", "expired", "failed", "interrupted"].includes(record.state), last_error: record.last_error ?? undefined, last_health_check: record.last_health_check ?? unit.last_health_check, storage_warning: record.storage_warning });
    }
    loadSoon();
  }
  function acceptBuild(serviceId: string, run: BuildRun) {
    const known = builds.value[serviceId];
    const next = newerBuild(known, run);
    if (next === known) return;
    builds.value = { ...builds.value, [serviceId]: next! };
  }
  watch(() => context().change, change => { if (change && active()) acceptRecord(change.record); }, { flush: "sync" });
  watch(() => context().buildChange, change => {
    if (!change || !active()) return;
    acceptBuild(change.serviceId, change.build);
    if (buildOver(change.build) && [...units.value, ...detachedUnits.value].some(unit => unit.service_id === change.serviceId)) loadSoon();
  }, { flush: "sync" });
  watch(() => context().connected, connected => {
    if (!connected) return;
    // The end of a build may have been told meanwhile: what is still under way is heard of again.
    builds.value = Object.fromEntries(Object.entries(builds.value).filter(([, run]) => buildOver(run)));
    if (unitsLoaded.value) loadSoon();
  });
  watch(() => context().open, open => {
    if (!open) return;
    if (Date.now() - askedAt > 2000) void load();
    void sites.refresh();
  });
  watch(() => context().agentId, () => {
    epoch++; clearTimeout(timer); clearTimeout(soon); controller?.abort(); work = undefined; again = false;
    sharedUnits.value = []; workspaceRequest.value = null;
    units.value = []; detachedUnits.value = []; unitBuilds.value = "unknown"; quota.value = null; platform.value = null; unitSupport.value = "unknown"; unitsLoaded.value = false; unitsLoading.value = false; unitsFailure.value = null;
    unitBusy.value = {}; unitProblems.value = {}; builds.value = {}; drafts.value = {}; place.value = { kind: "list" }; notice.value = "";
    void load();
  }, { immediate: true });
  watch(() => context().sessionId, () => { workspaceRequest.value = null; if (place.value.kind === "site") place.value = { kind: "list" }; notice.value = ""; linked.value = false; });
  const stopNudges = observeActivityNudges(nudge => { if (nudge.kind === "web_unit") loadSoon(); });
  const onVisible = () => { if (!hidden() && Date.now() - askedAt > 5000) loadSoon(); };
  if (typeof document !== "undefined" && typeof document.addEventListener === "function") document.addEventListener("visibilitychange", onVisible);
  onScopeDispose(() => {
    disposed = true; epoch++; clearTimeout(timer); clearTimeout(soon); controller?.abort(); stopNudges();
    if (typeof document !== "undefined" && typeof document.removeEventListener === "function") document.removeEventListener("visibilitychange", onVisible);
  });

  // ── what the panel lists ──────────────────────────────────────────────────
  const unitItems = computed(() => sortServices(units.value.map(unit => unitItem(unit, builds.value[unit.service_id])), getLocale()));
  const siteItems = computed(() => {
    const kept = new Set([...units.value, ...detachedUnits.value].map(unit => unit.service_id).filter(Boolean));
    return sortServices(sites.records.value.filter(record => !kept.has(record.service_id)).map(record => {
      const asked = sites.operations.value[record.service_id];
      return siteItem(record, builds.value[record.service_id], asked && !asked.uncertain ? asked.action : undefined);
    }), getLocale());
  });
  /** The services whose Agent is gone (ui-details 50): nobody's, so nothing of them is counted or marked. A group's Agent takes none in. */
  const detachedItems = computed(() => context().room ? [] : sortServices(detachedUnits.value.map(unit => unitItem(unit, builds.value[unit.service_id])), getLocale()));
  const items = computed(() => [...unitItems.value, ...siteItems.value]);
  const sharedItems = computed(() => context().room ? [] : sharedUnits.value.map(sharedUnitItem));
  const itemOf = (key: string): ServiceItem | undefined => items.value.find(item => item.key === key) ?? detachedItems.value.find(item => item.key === key) ?? sharedItems.value.find(item => item.key === key);
  const marks = computed(() => railMarks(items.value));
  const mark = computed(() => railMark(marks.value));
  const support = computed<PanelSupport>(() => {
    if (!context().agentId) return "off";
    if (unitSupport.value === "on" || sites.listed.value) return "on";
    const sitesOff = sites.unavailable.value || !context().sessionId;
    if ((unitSupport.value === "off" || unitSupport.value === "absent") && sitesOff) return "off";
    return "unknown";
  });
  /** New services can be made, imported and kept here. */
  const canCreate = computed(() => unitSupport.value === "on" && platform.value?.ready === true);
  /** Why they cannot, when that is worth saying: an older platform. */
  const olderPlatform = computed(() => unitSupport.value === "on" && platform.value !== null && !platform.value.ready);
  const quotaFull = computed(() => !!quota.value && quota.value.limit > 0 && quota.value.current >= quota.value.limit);
  const canKeep = computed(() => canCreate.value && !context().room);
  const unitOfService = (serviceId: string) => [...units.value, ...detachedUnits.value].find(unit => unit.service_id === serviceId);

  // ── doing things ──────────────────────────────────────────────────────────
  async function unitAction(id: string, what: string, call: () => Promise<WebUnit>): Promise<boolean> {
    if (unitBusy.value[id]) return false;
    unitBusy.value = { ...unitBusy.value, [id]: what };
    delete unitProblems.value[id];
    const mine = epoch;
    try {
      const unit = await call();
      if (mine !== epoch) return true;
      mutations++; accept(unit);
      return true;
    } catch (cause) {
      if (mine !== epoch) return false;
      mutations++; unitProblems.value[id] = failureText(cause);
      if (failureCode(cause) === "NOT_FOUND") loadSoon();
      return false;
    } finally {
      if (mine === epoch) { const { [id]: _done, ...rest } = unitBusy.value; unitBusy.value = rest; void load(); }
    }
  }
  const start = (id: string) => unitAction(id, "start", () => webUnitsApi.action(id, "start"));
  const stop = (id: string) => unitAction(id, "stop", () => webUnitsApi.action(id, "stop"));
  const restart = (id: string) => unitAction(id, "restart", () => webUnitsApi.action(id, "restart"));
  const activate = (id: string, number: number) => unitAction(id, "activate", () => webUnitsApi.activate(id, number));
  /** Puts a version an Agent proposed into use, or lets it be. */
  const decide = (id: string, request: string, accept: boolean) => unitAction(id, accept ? "accept" : "decline", () => webUnitsApi.decide(id, request, accept));
  /** Puts a service on this page's Agent. */
  const moveHere = (id: string) => unitAction(id, "move", () => webUnitsApi.move(id, context().agentId));
  async function removeUnit(id: string): Promise<boolean> {
    if (unitBusy.value[id]) return false;
    unitBusy.value = { ...unitBusy.value, [id]: "remove" };
    delete unitProblems.value[id];
    try {
      const pending = await webUnitsApi.remove(id);
      mutations++;
      if (pending) { const unit = [...units.value, ...detachedUnits.value].find(other => other.id === id); if (unit) accept({ ...unit, state: "deleting", running: false }); if (place.value.kind === "unit" && place.value.id === id) place.value = { kind: "list" }; }
      else { units.value = units.value.filter(unit => unit.id !== id); detachedUnits.value = detachedUnits.value.filter(unit => unit.id !== id); goneUnit(id); }
      return true;
    } catch (cause) {
      mutations++; unitProblems.value[id] = failureText(cause);
      return false;
    } finally { const { [id]: _done, ...rest } = unitBusy.value; unitBusy.value = rest; void load(); }
  }
  /** Takes in a unit some dialog made or changed. */
  function adopt(unit: WebUnit) { mutations++; accept(unit); void load(); }
  function imported(result: ImportResult) { adopt(result); }

  const keeping = ref("");
  async function keep(record: WebServiceRecord): Promise<{ unit: WebUnit; warnings: ImportProblem[] }> {
    const { sessionId } = context();
    if (!sessionId || keeping.value) throw new Error(gt("webServicePanel.reason.unknown"));
    keeping.value = record.service_id;
    // Its page may be gone by the time of the answer: what is pushed is here first.
    const here = () => place.value.kind === "site" && place.value.id === record.service_id, from = here();
    try {
      const kept = await webUnitsApi.keep(sessionId, record.service_id);
      mutations++;
      if (context().sessionId === sessionId) sites.adopted(record.service_id);
      accept(kept);
      events.kept({ sessionId, serviceId: record.service_id, unitId: kept.id, label: kept.name });
      if (here() || from && place.value.kind === "list") go({ kind: "unit", id: kept.id, tab: "overview" });
      void load();
      return { unit: kept, warnings: Array.isArray(kept.warnings) ? kept.warnings : [] };
    } finally { keeping.value = ""; }
  }

  function open(item: ServiceItem) {
    if (item.kind === "unit") events.openUnit({ unitId: item.id, label: item.name });
    else { const { sessionId } = context(); if (sessionId) events.openSite({ sessionId, serviceId: item.id, label: item.name, open: true }); }
  }

  // ── addresses ─────────────────────────────────────────────────────────────
  const grants = shallowRef<Record<string, { grant: WebServiceGrant; lease: string }>>({});
  /** A standing service has the one address; a conversation's own has one for as long as it is kept. */
  const leaseOf = (item: ServiceItem) => item.site?.lease_id ?? "";
  /** A service's address as it can be passed on, from the last time it was asked for. */
  const addressOf = (item: ServiceItem): string => {
    const found = grants.value[item.key];
    return found && found.lease === leaseOf(item) ? found.grant.preview_url : "";
  };
  /** It was asked for since the service was last started. */
  const addressFresh = (item: ServiceItem) => !!addressOf(item) && grants.value[item.key].grant.generation === item.generation;
  /** Asks for a service's address. Throws when there is none now. */
  async function address(item: ServiceItem, signal?: AbortSignal): Promise<string> {
    const grant = await grantOf(item, signal);
    grants.value = { ...grants.value, [item.key]: { grant, lease: leaseOf(item) } };
    return grant.preview_url;
  }
  async function grantOf(item: ServiceItem, signal?: AbortSignal): Promise<WebServiceGrant> {
    const record = item.site ?? (item.unit ? unitRecord(item.unit) : null);
    const { sessionId } = context();
    if (!record || item.kind === "site" && !sessionId) throw Object.assign(new Error(""), { code: "SERVICE_NOT_READY" });
    // The server writes down an operation for each address it gives. Asking again
    // under the same name is the same operation, so a page that asks often adds
    // one a day (the server does the same for a unit).
    let operation = item.site?.lease_id ? `open-${item.site.lease_id}-${item.generation}-${new Date().toISOString().slice(0, 10).replace(/-/g, "")}` : randomUUID();
    if (!/^[A-Za-z0-9_.:-]{1,128}$/.test(operation)) operation = randomUUID();
    for (let attempt = 0; ; attempt++) {
      try {
        const answer = item.kind === "unit" ? await webUnitsApi.open(item.id, signal) : await api.openWebService(sessionId!, item.id, operation);
        if (isGrant(answer)) {
          const expected = { ...record, generation: answer.generation };
          if (!validWebServiceGrant(answer, expected)) throw new Error(gt("webServices.invalidResponse"));
          return answer;
        }
        if (attempt >= 5 || item.kind === "site" && !pendingWebServiceOpen(answer, record, operation)) throw Object.assign(new Error(""), { code: "SERVICE_NOT_READY" });
        await new Promise(resolve => setTimeout(resolve, 800));
      } catch (cause) {
        const code = failureCode(cause);
        if (attempt < 2 && item.kind === "site" && (code === "GRANT_EXPIRED" || code === "OPERATION_RESULT_EXPIRED" || code === "IDEMPOTENCY_CONFLICT")) { operation = randomUUID(); continue; }
        throw cause;
      }
    }
  }

  // ── places ────────────────────────────────────────────────────────────────
  const canOpenWorkspace = computed(() => {
    const { sessionId, displaySessionId, switching, room } = context();
    return !!sessionId && sessionId === displaySessionId && !switching && !room;
  });
  async function openWorkspace(id: string, operationId: string, folder?: string) {
    const sid = context().sessionId, original = place.value, agent = context().agentId;
    if (!sid || !canOpenWorkspace.value) return;
    const copy = await webUnitsApi.workspaceOpen(id, sid, operationId, folder);
    if (disposed || !context().open || !canOpenWorkspace.value || context().sessionId !== sid || context().agentId !== agent || original !== place.value) return;
    workspaceRequest.value = { sid, copy };
    events.showFiles?.();
  }
  function go(next: PanelPlace) { notice.value = ""; place.value = next; }
  /** Opens the panel at a place, for something in the conversation that points at a service of this page. false where it is not one of them. */
  /**
   * Shows the panel at a place: a service, a version of it, a build's output,
   * as the conversation names them (ui-details 54). A service the panel does
   * not have (another account's, in a group) leads to the list. Answers
   * whether it went where it was asked.
   */
  function reveal(next: PanelPlace): boolean {
    const known = next.kind === "list" || !!itemOf(`${next.kind}:${next.id}`);
    events.show(); go(known ? next : { kind: "list" });
    return known;
  }
  /** Brings up the conversation the Agent on a service looks into it in. */
  function openConversation(sessionId: string) { if (sessionId) events.openConversation?.(sessionId); }
  function openItem(item: ServiceItem, tab?: UnitTab & SiteTab) {
    go(item.kind === "unit" ? { kind: "unit", id: item.id, tab: tab ?? "overview" } : { kind: "site", id: item.id, tab: tab ?? "overview" });
  }
  /** The service a link names (`?web_service=`): its page, wherever it is now. */
  const handle: WebServiceRevealHandle = {
    readyFor: sites.readyFor,
    async reveal(serviceId, sessionId) {
      linked.value = true;
      events.show();
      const record = await sites.find(serviceId, sessionId);
      if (disposed) return null;
      if (record) { go({ kind: "site", id: record.service_id, tab: "overview" }); return record; }
      if (!unitsLoaded.value) await load();
      const unit = unitOfService(serviceId);
      if (unit) { go({ kind: "unit", id: unit.id, tab: "overview" }); return unitRecord(unit); }
      go({ kind: "list" });
      if (support.value !== "off") notice.value = sites.error.value || gt("webServicePanel.linkGone");
      return null;
    },
  };

  watch(() => marks.value.confirm, (now, before) => {
    if (now > before) announce([gt("webServicePanel.title"), gt("webServicePanel.rail.confirm", { n: now })].join(" · "), { now: true });
  });

  return {
    sites, units, quota, platform, unitSupport, unitsLoaded, unitsLoading, unitsFailure, unitBusy, unitProblems, builds,
    items, unitItems, siteItems, detachedItems, unitBuilds, itemOf, marks, mark, support, canCreate, olderPlatform, quotaFull, canKeep, keeping,
    sharedUnits, workspaceRequest, canOpenWorkspace, openWorkspace,
    /** Shows a working copy's preview in its tab; false where this page has no tab for it. */
    openPreview: (request: PreviewTabRequest) => { if (!events.openPreview) return false; events.openPreview(request); return true; },
    place, notice, linked, drafts, go, reveal, openItem, openConversation, open, load, loadSoon, acceptBuild, adopt, imported,
    start, stop, restart, activate, decide, moveHere, removeUnit, keep, address, addressOf, addressFresh, unitOfService, handle,
    sessionId: computed(() => context().sessionId), agentId: computed(() => context().agentId), room: computed(() => context().room), shown: computed(() => context().open),
    me: computed(() => context().me), admin: computed(() => context().admin), agentName: computed(() => context().agentName),
  };
}

export type WebServicesPanel = ReturnType<typeof useWebServicesPanel>;
export function useWebServicesPanelState(): WebServicesPanel {
  const panel = inject(webServicesPanelKey, null);
  if (!panel) throw new Error("The Web services panel has no state on this page");
  return panel;
}
