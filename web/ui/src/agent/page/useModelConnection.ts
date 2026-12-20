import { computed } from "vue";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "isStudio" | "studioAgent" | "stream" | "delegatedUi" | "draftModel" | "current" | "pendingWorkspace" |
    "studioCapabilities" | "models"> &
  Pick<RoomApi, "currentRoomBrief">;

// The model a message typed here would go to, and whether nothing is behind
// it (board 65).
//
// An installation that shipped without keys has a stand-in provider marked
// "placeholder" so that pogo starts at all; its model is the default until an
// administrator connects the company's own. A message on it could only wait
// for an address that answers nothing (the server refuses it at once), so the
// box says so above itself and its send button is off — the draft stays.
export function useModelConnection(page: Needs) {
  const { isStudio, studioAgent, stream, delegatedUi, draftModel, current, pendingWorkspace, studioCapabilities, models, currentRoomBrief } = page;

  // An empty draft takes a model too (walkthrough 8): the one chosen on it,
  // sent with its first message, else the Agent's default.
  const drafting = computed(() => !current.value && pendingWorkspace.value !== null);
  const modelInEffect = computed(() => drafting.value
    ? draftModel.value || (isStudio ? studioAgent.value?.model : delegatedUi.value?.models.default)
    : stream.run.value.model || (isStudio ? studioCapabilities.value?.model || studioAgent.value?.model : delegatedUi.value?.models.default));

  // In a group conversation a line can go to the other members, which needs
  // no model; who answers for an Agent there is that Agent's business.
  const modelUnconnected = computed(() => {
    const id = modelInEffect.value;
    if (!id || currentRoomBrief.value) return false;
    const entry = models.value.find((model) => model.id === id || model.aliases?.includes(id));
    return entry?.placeholder === true;
  });

  return { drafting, modelInEffect, modelUnconnected };
}

export type ModelConnectionApi = ReturnType<typeof useModelConnection>;
