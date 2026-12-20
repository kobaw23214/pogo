import type { InjectionKey } from "vue";
import type { WebServicesPanel } from "./useWebServicesPanel";

/** The page's Web services (useWebServicesPanel): the rail's button, the panel and what else shows a service read them here. */
export const webServicesPanelKey: InjectionKey<WebServicesPanel> = Symbol("webServicesPanel");

/**
 * Puts what the person is to ask the Agent into the input box of the
 * conversation beside the panel, after what is there, without sending it
 * (WebServicesSheet, AgentView). Not there where the panel has no input box.
 */
export const askAgentKey: InjectionKey<(text: string) => void> = Symbol("webServicesAskAgent");
