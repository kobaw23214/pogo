import { serviceStatus, type ServiceItem } from "./model";
import type { PanelPlace } from "./useWebServicesPanel";

/**
 * What the Web services want the person for (ui-details 66): a version that
 * waits for them to say whether to put it into use, or a service that failed.
 * Only then does a phone's top bar have a button for them, and the menu write
 * it beside Web 服务. The same two the rail's button counts (railMarks).
 */
export function wanting(items: readonly ServiceItem[]): ServiceItem[] {
  return items.filter(item => item.awaiting || ["failed", "notBuilt"].includes(serviceStatus(item).key));
}

/** Where that button leads: straight to the one service it is about, or to the list when there are more. */
export function wantedPlace(items: readonly ServiceItem[]): PanelPlace {
  const only = items.length === 1 ? items[0] : undefined;
  if (!only) return { kind: "list" };
  return only.kind === "unit" ? { kind: "unit", id: only.id, tab: "overview" } : { kind: "site", id: only.id, tab: "overview" };
}
