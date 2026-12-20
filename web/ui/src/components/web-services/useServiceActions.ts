import { inject, provide, type InjectionKey } from "vue";
import { copyPlainText } from "@/agent/copyText";
import { failureText, warningText } from "@/api/webServiceErrors";
import { webServiceRecoveryIssue, type WebServiceRecord } from "@/api/webServices";
import type { UnitVersion, WebUnit } from "@/api/webUnits";
import { toast, type PgMenuEntry } from "@/components/base";
import { ArrowUpRight, Clock, Delete, Document, Download, Edit, Folder, Import, Link, OpenExternal, Pin, Play, Refresh, Stop } from "@/components/icons/lineIcons";
import { baseStatus, serviceEnded, serviceOpens, serviceRuns, serviceSwapping, type ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { openInWorkspace } from "./workspaceOpening";

/** The panel's dialogs, opened from a row, a page or the list's bar alike. */
export interface ServiceDialogs {
  create(): void;
  importPackage(file?: File, unit?: WebUnit): void;
  exportUnit(unit: WebUnit, version?: number): void;
  rename(item: ServiceItem): void;
  moreTime(record: WebServiceRecord): void;
  remove(item: ServiceItem): void;
  kept(unit: WebUnit, warnings: { text: string; about: string }[]): void;
  /** Asks what an earlier version stored again as the newest one is called, and stores it (useVersionActions). */
  copyVersion(item: ServiceItem, version: UnitVersion): void;
}
export const serviceDialogsKey: InjectionKey<ServiceDialogs> = Symbol("serviceDialogs");
export const provideServiceDialogs = (dialogs: ServiceDialogs) => provide(serviceDialogsKey, dialogs);
export function useServiceDialogs(): ServiceDialogs {
  const dialogs = inject(serviceDialogsKey, null);
  if (!dialogs) throw new Error("No dialogs for the Web services panel");
  return dialogs;
}

/** What can be done with a service, where it can be now, and doing it. */
export function useServiceActions() {
  const panel = useWebServicesPanelState(), dialogs = useServiceDialogs(), { say } = useServiceWords();
  const now = () => panel.sites.now.value;

  const deleting = (item: ServiceItem) => item.state === "deleting" || item.phase === "deleting" || item.kind === "site" && !!panel.sites.deleting.value[item.id];
  const busy = (item: ServiceItem) => item.kind === "unit" ? !!panel.unitBusy.value[item.id] : !!panel.sites.busy.value[item.id];
  const canOpen = (item: ServiceItem) => serviceOpens(item, now()) && !deleting(item) && !(item.kind === "site" && panel.sites.stale.value);
  const over = (item: ServiceItem) => !!item.expiresAt && Date.parse(item.expiresAt) <= now();
  // While another version is put in its place, the one that runs is left as it is (ui-details 58).
  const canStop = (item: ServiceItem) => serviceRuns(item) && item.state !== "stopping" && !busy(item) && !deleting(item) && !serviceSwapping(item);
  /** Starting something at rest. A conversation's service whose time is over starts afresh, with what it was started with. */
  const canStart = (item: ServiceItem) => {
    if (busy(item) || deleting(item) || !serviceEnded(item.state)) return false;
    if (item.kind === "unit") return item.latest > 0;
    return over(item) ? !panel.sites.stale.value && !webServiceRecoveryIssue(item.site!) : true;
  };
  const canRestart = (item: ServiceItem) => !busy(item) && !deleting(item) && !serviceEnded(item.state) && !["preparing", "starting", "stopping", "reconciling"].includes(item.state) && !serviceSwapping(item);

  /** What went wrong with the last thing asked of it. */
  const problem = (item: ServiceItem) => item.kind === "unit" ? panel.unitProblems.value[item.id] ?? "" : panel.sites.deleteErrors.value[item.id] || panel.sites.actionErrors.value[item.id] || "";
  /** Asked for, and nothing has come of it yet that can be seen. */
  const pending = (item: ServiceItem) => {
    const asked = item.kind === "site" && !panel.sites.actionErrors.value[item.id] ? panel.sites.operations.value[item.id] : undefined;
    return !!asked && (asked.action === "stop" || asked.action === "restart") && asked.generation === item.generation && ["running", "unresponsive"].includes(baseStatus(item).key);
  };

  async function start(item: ServiceItem) {
    if (!canStart(item)) return;
    if (item.kind === "unit") await said(item, panel.start(item.id));
    else { await panel.sites.action(item.site!, over(item) ? "start" : "restart"); told(item); }
  }
  async function restart(item: ServiceItem) {
    if (!canRestart(item)) return;
    if (item.kind === "unit") await said(item, panel.restart(item.id));
    else { await panel.sites.action(item.site!, "restart"); told(item); }
  }
  async function stop(item: ServiceItem) {
    if (!canStop(item)) return;
    if (item.kind === "unit") await said(item, panel.stop(item.id));
    else { await panel.sites.action(item.site!, "stop"); told(item); }
  }
  async function said(item: ServiceItem, done: Promise<boolean>) {
    if (!await done && problem(item)) toast(`${item.name}${say("colon")}${problem(item)}`, { tone: "error" });
  }
  function told(item: ServiceItem) { if (panel.sites.actionErrors.value[item.id]) toast(`${item.name}${say("colon")}${panel.sites.actionErrors.value[item.id]}`, { tone: "error" }); }

  async function copyAddress(item: ServiceItem) {
    try {
      const address = await panel.address(item);
      if (await copyPlainText(address)) toast(say("action.addressCopied"));
      else toast(say("action.copyFailed"), { tone: "error" });
    } catch (cause) { toast(failureText(cause), { tone: "error" }); }
  }
  async function keep(item: ServiceItem) {
    if (!item.site || panel.keeping.value) return;
    try {
      const { unit, warnings } = await panel.keep(item.site);
      if (warnings.length) dialogs.kept(unit, warnings.map(warningText));
      else toast(say("keep.done", { name: unit.name }));
    } catch (cause) { toast(failureText(cause), { tone: "error" }); }
  }
  async function moveHere(item: ServiceItem) {
    if (!item.detached || busy(item)) return;
    if (await panel.moveHere(item.id)) toast(say("action.moved", { name: item.name }));
    else if (problem(item)) toast(`${item.name}${say("colon")}${problem(item)}`, { tone: "error" });
  }
  function open(item: ServiceItem) { if (canOpen(item)) panel.open(item); }

  /** The menu of a row, and of a page, which shows some of it as buttons already. */
  function menu(item: ServiceItem, on: "row" | "page" = "row"): PgMenuEntry[] {
    if (deleting(item)) return item.kind === "site" ? [{ key: "remove", label: say("action.remove"), icon: Delete, danger: true }] : [];
    const openable = canOpen(item), ended = serviceEnded(item.state);
    const groups: PgMenuEntry[][] = [];
    const first: PgMenuEntry[] = [];
    if (on === "row") first.push({ key: "open", label: say("action.open"), icon: OpenExternal, disabled: !openable });
    first.push({ key: "copy", label: say("action.copyAddress"), icon: Link, disabled: !openable });
    groups.push(first);
    const run: PgMenuEntry[] = [];
    if (item.kind === "unit") {
      if (ended) run.push({ key: "start", label: say("action.start"), icon: Play, disabled: !canStart(item) });
      else run.push({ key: "restart", label: say("action.restart"), icon: Refresh, disabled: !canRestart(item) });
    } else {
      const issue = ended && over(item) ? webServiceRecoveryIssue(item.site!) : "";
      run.push({
        key: ended ? "start" : "restart", label: say("action.restartSite"), icon: Refresh, disabled: ended ? !canStart(item) : !canRestart(item),
        description: say(issue ? `site.${issue === "webServices.waitForStop" ? "waitForStop" : "missingSpec"}` : "site.restartHint"),
      });
    }
    if (!ended) run.push({ key: "stop", label: say("action.stop"), icon: Stop, disabled: !canStop(item) });
    if (item.kind === "site") run.push({ key: "logs", label: say("action.logs"), icon: Document });
    groups.push(run);
    if (item.detached) groups.push([{ key: "moveHere", label: say("action.moveHere"), icon: ArrowUpRight, disabled: busy(item) }]);
    if (item.kind === "unit") {
      groups.push([
        // Changing its code is done in the conversation's workspace (ui-details 50, 57).
        ...(item.latest > 0 && !item.detached ? [{ key: "workspace", label: say("workspace.open"), icon: Folder, disabled: !panel.canOpenWorkspace.value }] : []),
        ...(panel.canCreate.value ? [{ key: "import", label: say("action.importInto"), icon: Import }] : []),
        ...(item.latest > 0 ? [{ key: "export", label: say("action.export"), icon: Download }] : []),
        { key: "rename", label: say("action.rename"), icon: Edit, disabled: busy(item) },
      ]);
    } else {
      groups.push([
        ...(panel.canKeep.value ? [{ key: "keep", label: say("action.keep"), icon: Pin, description: say("site.keepHint"), disabled: busy(item) || !!panel.keeping.value }] : []),
        { key: "moreTime", label: say("action.moreTime"), icon: Clock, disabled: busy(item) || !serviceRuns(item) || over(item) || ["stopping", "reconciling"].includes(item.state) },
        { key: "rename", label: say("action.rename"), icon: Edit, disabled: busy(item) },
      ]);
    }
    groups.push([{ key: "remove", label: say("action.remove"), icon: Delete, danger: true, disabled: busy(item) }]);
    return groups.flatMap((group, index) => index ? [{ separator: true as const }, ...group] : group);
  }
  function choose(item: ServiceItem, key: string) {
    switch (key) {
      case "open": return open(item);
      case "copy": return void copyAddress(item);
      case "start": return void start(item);
      case "restart": return void restart(item);
      case "stop": return void stop(item);
      case "logs": return panel.openItem(item, "logs");
      case "keep": return void keep(item);
      case "moveHere": return void moveHere(item);
      case "moreTime": return item.site && dialogs.moreTime(item.site);
      case "rename": return dialogs.rename(item);
      case "import": return item.unit && dialogs.importPackage(undefined, item.unit);
      case "export": return item.unit && dialogs.exportUnit(item.unit);
      case "remove": return dialogs.remove(item);
      case "workspace": return void openWorkspace(item);
    }
  }
  /**
   * Opens its working copy in the files panel, the way the "文件" page's button does (ui-details 66);
   * where there is more to choose, that page says what and offers the folders.
   */
  async function openWorkspace(item: ServiceItem) {
    const opened = await openInWorkspace({ sessionId: () => panel.sessionId.value, can: () => panel.canOpenWorkspace.value, open: panel.openWorkspace, say }, item.id);
    if (!opened) panel.go({ kind: "unit", id: item.id, tab: "files" });
  }

  return { panel, dialogs, now, deleting, busy, canOpen, canStop, canStart, canRestart, problem, pending, start, restart, stop, open, keep, moveHere, copyAddress, menu, choose };
}
