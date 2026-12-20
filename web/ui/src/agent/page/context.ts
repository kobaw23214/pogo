import { inject, provide, type InjectionKey } from "vue";
import type { AgentPage } from "./useAgentPage";

// The conversation page's state, for the parts of the page in src/views/agent/: AgentView provides
// what useAgentPage returned, and each part takes the names its own template reads.
const agentPageKey: InjectionKey<AgentPage> = Symbol("agent-page");

export function provideAgentPage(page: AgentPage) {
  provide(agentPageKey, page);
}

export function useAgentPageContext(): AgentPage {
  const page = inject(agentPageKey);
  if (!page) throw new Error("useAgentPageContext() is for the parts of AgentView");
  return page;
}
