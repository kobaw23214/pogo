import { provide, watch } from "vue";
import { isDelegatedEmbed } from "@/api/delegated";
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import { useWebServicesPanel } from "@/components/web-services/useWebServicesPanel";
import { agentDisplayName } from "@/agent/superAssistantName";
import { nameServices } from "@/agent/webServiceSteps";
import { openConversation } from "@/agent/notifications";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { StudioEntryApi } from "./useStudioEntry";
import type { DockApi } from "./useDock";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi, "studioAgentId" | "studioAgent" | "stream" | "current" | "t"> &
  Pick<RoomApi, "roomMe" | "currentRoomBrief"> &
  Pick<StudioEntryApi, "managedWebsites" | "isAdmin" | "entered"> &
  Pick<DockApi, "activeSheet" | "selectActiveSheet" | "openManagedWebsite" | "deletedManagedWebsite" | "openWebUnit" | "deletedWebUnit" | "keptManagedWebsite" | "openWorkspacePreview">;

// The Web services of the page's Agent (ui-details 49 to 53): what the rail's button, its panel and
// the cards in the conversation all read. Only an Agent's conversations have them.
export function useWebPanel(page: Needs) {
  const {
    studioAgentId, studioAgent, stream, current, isAdmin, entered, t, roomMe, currentRoomBrief, managedWebsites,
    activeSheet, selectActiveSheet, openManagedWebsite, deletedManagedWebsite, openWebUnit, deletedWebUnit, keptManagedWebsite, openWorkspacePreview,
  } = page;

  const webPanel = useWebServicesPanel(() => ({
    // Not from a page standing at its gate: it would only be refused.
    agentId: isDelegatedEmbed || !entered.value ? "" : studioAgentId ?? "",
    sessionId: current.value, displaySessionId: stream.displaySessionId.value, switching: stream.switching.value, connected: stream.connected.value,
    change: stream.webServiceChanged.value, buildChange: stream.webServiceBuildChanged.value,
    open: activeSheet.value === "web-services", room: !!currentRoomBrief.value,
    me: roomMe.value, admin: isAdmin.value, agentName: agentDisplayName(studioAgent.value, t) || "",
  }), {
    show: () => selectActiveSheet("web-services"),
    showFiles: () => selectActiveSheet("files"),
    openSite: openManagedWebsite, openUnit: openWebUnit, siteDeleted: deletedManagedWebsite, unitDeleted: deletedWebUnit, kept: keptManagedWebsite,
    // The page's own way of bringing a conversation up, which its notifications use too.
    openConversation: sid => openConversation(sid),
    openPreview: openWorkspacePreview,
  });
  provide(webServicesPanelKey, webPanel);
  // What the conversation says of a service leads to its place in the panel: webPanel.reveal (ui-details 54).
  // A step may name its service by the unit alone: what the panel calls it is what the conversation calls it.
  watch(() => [...webPanel.unitItems.value, ...webPanel.detachedItems.value], items => nameServices(items), { immediate: true });
  managedWebsites.value = webPanel.handle;

  // Open when the page was left, on a deployment that has no Web services (any more): a panel nobody
  // asked for, with no button of its own to close it.
  watch(webPanel.support, support => {
    if (support === "off" && activeSheet.value === "web-services" && !webPanel.linked.value) activeSheet.value = null;
  });

  return { webPanel };
}

export type WebPanelApi = ReturnType<typeof useWebPanel>;
