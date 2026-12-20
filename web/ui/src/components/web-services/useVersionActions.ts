import { failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitVersion } from "@/api/webUnits";
import { confirmAction, toast, type PgMenuEntry } from "@/components/base";
import { Copy, Document, Download, Play, Refresh, View } from "@/components/icons/lineIcons";
import { keepsFiles, serviceEnded, versionAction, type ServiceItem } from "./model";
import { versionName } from "./versionLabel";
import { useServiceDialogs } from "./useServiceActions";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/** Putting a version into use, going back to one, and what else can be done with one. */
export function useVersionActions(item: () => ServiceItem) {
  const panel = useWebServicesPanelState(), dialogs = useServiceDialogs(), { say } = useServiceWords();
  const action = (version: UnitVersion) => item().shared ? "" : versionAction(version, item().version);
  /** Nothing else is under way. */
  const free = () => !item().shared && !panel.unitBusy.value[item().id] && !item().activation && item().state !== "deleting";
  const label = (version: UnitVersion) => say(action(version) === "back" ? "swap.back" : "swap.activate");
  const named = (version: UnitVersion) => say(action(version) === "back" ? "swap.backN" : "swap.activateN", { n: versionName(version.label, version.number) });

  /** What will happen, in the words that are true of this version now (ui-details 52). */
  function consequence(version: UnitVersion): string {
    // Versions by what they are called (versionLabel.ts).
    const back = action(version) === "back", { version: running, versionLabel: current, state } = item(), n = versionName(version.label, version.number);
    const how = serviceEnded(state) || !running
      ? say(version.builds && !version.result ? "swap.startBuilt" : "swap.start", { n })
      : !version.builds ? say(back ? "swap.plainBack" : "swap.plain", { n, current })
        : version.result ? say("swap.result", { n, current })
          : say("swap.build", { n, current });
    return say("swap.body", { how, data: say(back ? "swap.dataStays" : "swap.dataKept") });
  }
  async function activate(version: UnitVersion): Promise<boolean> {
    if (!action(version) || !free()) return false;
    const { id, name } = item(), words = named(version);
    if (!await confirmAction({ title: say("swap.question", { what: words }), body: consequence(version), confirm: words, cancel: say("cancel"), sheet: true })) return false;
    const done = await panel.activate(id, version.number);
    if (!done && panel.unitProblems.value[id]) toast(`${name}${say("colon")}${panel.unitProblems.value[id]}`, { tone: "error" });
    return done;
  }
  /**
   * What it holds, stored again as the newest version to go on from (the unit
   * line's 10.1): asked first what the new version is called (CopyVersionDialog).
   * Nothing is put into use: the new version is shown, with "换上这一版" at hand.
   * The newest one has nothing to store again, and neither has one the list
   * has not heard of yet: the copy just made.
   */
  const copyable = (version: UnitVersion) => !item().shared && keepsFiles(version) && version.number < item().latest && item().state !== "deleting" && item().phase !== "deleting";
  let copying = 0;
  function copy(version: UnitVersion): boolean {
    if (copying || !copyable(version)) return false;
    dialogs.copyVersion(item(), version);
    return true;
  }
  /**
   * Stores it again, called `label` (versionLabel.ts; "" for the next one of the day). Done: true. Not:
   * what went wrong where the dialog is to say it — the label would not do — else "" (a toast said it).
   */
  async function copyAs(version: UnitVersion, label = ""): Promise<true | string> {
    if (copying || !copyable(version)) return "";
    const { id, latest } = item(), n = versionName(version.label, version.number);
    copying = version.number;
    try {
      const made = await webUnitsApi.copy(id, version.number, latest, say("versions.copyNote", { n }), label);
      toast(say("versions.copied", { n: versionName(made.label, made.number) }));
      panel.loadSoon();
      panel.go({ kind: "unit", id, tab: "versions", version: made.number });
      return true;
    } catch (cause) {
      const { code = "", status = 0 } = cause as { code?: string; status?: number };
      if (code.startsWith("VERSION_LABEL_")) return failureText(cause);
      // A server from before this was there answers that it has no such route.
      toast(code === "NO_CHANGES" ? say("versions.copySame", { n }) : !code && (status === 404 || status === 405) ? say("versions.copyUnsupported") : failureText(cause), { tone: "error" });
      if (code === "VERSION_STALE") panel.loadSoon();
      return "";
    } finally { copying = 0; }
  }
  /** What a version offers beyond what its own page shows. */
  const more = (version: UnitVersion): PgMenuEntry[] => copyable(version) ? [{ key: "copy", label: say("versions.copy"), icon: Copy }] : [];
  function menu(version: UnitVersion): PgMenuEntry[] {
    // Only its record: there is nothing to do with it but look at that.
    if (!keepsFiles(version)) return [{ key: "view", label: say("versions.view"), icon: View }];
    const what = action(version);
    return [
      { key: "view", label: say("versions.view"), icon: View },
      { key: "files", label: say("versions.seeFiles"), icon: Document },
      ...(what ? [{ key: "activate", label: label(version), icon: what === "back" ? Refresh : Play, disabled: !free() }] : []),
      ...(!item().shared ? [{ separator: true as const }, ...more(version),
        { key: "export", label: say("versions.export"), icon: Download }] : []),
    ];
  }
  function choose(version: UnitVersion, key: string) {
    const { id, unit } = item();
    if (key === "view") panel.go({ kind: "unit", id, tab: "versions", version: version.number });
    else if (key === "files") panel.go({ kind: "unit", id, tab: "files", version: version.number });
    else if (key === "activate") void activate(version);
    else if (key === "export" && unit) dialogs.exportUnit(unit, version.number);
    else if (key === "copy") void copy(version);
  }
  return { action, free, label, named, consequence, activate, copyable, copy, copyAs, more, menu, choose };
}
