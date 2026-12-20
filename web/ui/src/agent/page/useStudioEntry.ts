import { computed, onBeforeUnmount, ref } from "vue";
import { webServiceLink } from "@/agent/webServiceLinks";
import type { WebServiceRevealHandle } from "@/agent/useWebServiceLinkReveal";
import { forgetSignedIn, token } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import { navigateStudio, platformApi } from "@/api/platform";
import { createStudioEntryState } from "@/agent/studioEntry";
import { signedIn } from "@/agent/signIn";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "isStudio" | "current" | "stream" | "studioAgent" | "delegatedUiError" | "studioAgentId" |
    "viewClosed" | "studioError" | "t" | "managedChat"> &
  Pick<RoomApi,
    "currentRoomBrief">;

// Entering from Agent Studio: the Studio Agent, sign-in state, and the way back.
export function useStudioEntry(page: Needs) {
  const {
    isStudio, current, stream, studioAgent, delegatedUiError, studioAgentId, viewClosed, studioError, t,
    managedChat, currentRoomBrief
  } = page;

  const studioEntryResolving = ref(isStudio || isDelegatedEmbed);
  const studioEntry = createStudioEntryState({
    enabled: isStudio || isDelegatedEmbed,
    selected: current,
    displayed: stream.displaySessionId,
    resolving: studioEntryResolving,
    switching: stream.switching,
  });
  const studioEntryLoading = studioEntry.loading;
  // A member's own Agent shares the account assistant's identity in rooms.
  // Use the room brief as soon as a session is selected, before its room loads.
  const personalAssistant = computed(() => studioAgent.value?.super === true
    && studioAgent.value.super_mine === true && !currentRoomBrief.value
    && (!!current.value || !studioEntryLoading.value));
  const initialWebsiteLink = webServiceLink(location.search);
  const managedWebsites = ref<WebServiceRevealHandle | null>(null);

  // The gate: without credentials every API call is a 401 by design, so boot
  // stops at a gate page instead of flashing errors out of each loader. Which
  // gate depends on the deployment (fetched from the public /api/auth/status):
  // "token" is the classic token page; "password" is the login form, and in
  // that mode a token-less browser is NOT gated — the session cookie rides
  // along on every fetch, and a 401 later (session expired) re-opens the form.
  // null while the mode is loading: no gate flashes in the meantime.
  const tokenRejected = ref(false);
  // Any call that finds the sign-in gone says so for the whole app, once a
  // second request has confirmed it (api/client.ts, ui-details 43). Studio's
  // shell leaves a chat route to gate itself, so the page answers here with
  // the same gate as its own refusals.
  const onSignInLapsed = () => { tokenRejected.value = true; };
  window.addEventListener("pogo:auth-expired", onSignInLapsed);
  onBeforeUnmount(() => window.removeEventListener("pogo:auth-expired", onSignInLapsed));
  const authMode = ref<"token" | "password" | "delegated" | null>(null);
  // Whether the deployment also offers username/password on the gate (a
  // users.json exists server-side); the gate renders its second form from this.
  const authPassword = ref(false);
  // The admin grant decides whether an Agent's own starter cards are editable
  // in place: the PATCH behind it is operator-gated, so anyone else keeps the
  // read-only grid.
  const isAdmin = ref(false);
  const computerUse = ref(false);
  // Starter cards edit in place for whoever may change them: a Studio Agent's
  // owner (they live in its definition; GET /api/apps/{id} says can_edit), the
  // operator for a plain conversation's workspace-wide set.
  const canEditStarters = computed(() => isStudio ? !!studioAgent.value?.can_edit : isAdmin.value);
  const gated = computed(() => {
    if (authMode.value === null) return false;
    if (authMode.value === "delegated") return tokenRejected.value || delegatedUiError.value !== null;
    if (authMode.value === "password") return tokenRejected.value;
    return !token || tokenRejected.value;
  });

  // Past the gate: the server has said who is signed in, and the page was let
  // in. Until then — and again while a lapsed sign-in is being asked for —
  // the page asks the server for nothing on its own: no timer, no refresh
  // when the window comes back into view. Each would be one more refusal.
  const entered = computed(() => authMode.value !== null && !gated.value);

  /**
   * The server's answer to "who is signed in" (GET /api/auth/status, which
   * anyone may ask): the page asks it before anything else. Its mode picks the
   * gate. And when nobody is signed in the gate closes here — whatever the
   * page would ask for next is behind it and would only be refused, one line
   * in the console per request. A key the page holds was not taken, then: the
   * gate says which one. The tab stops vouching for itself as well, so the
   * app's root stops asking on its own (api/client.ts).
   */
  function adoptAuthStatus(status: { mode: "token" | "password" | "delegated"; password: boolean; user?: string | null; admin?: boolean | null; computer_use?: boolean }) {
    authMode.value = status.mode;
    authPassword.value = status.password;
    isAdmin.value = !!status.admin;
    computerUse.value = status.computer_use === true && status.mode !== "delegated";
    if (signedIn(status)) return;
    tokenRejected.value = true;
    forgetSignedIn();
  }

  // Studio boot: the bound Agent's definition is the page's identity — name,
  // welcome, default model. A 401 rides the ordinary token gate; anything else
  // (missing, draft, forbidden) becomes a page-level error with a way back to
  // Agent Studio, never a silent fallback to the generic agent.
  async function loadStudioAgent(): Promise<boolean> {
    try {
      const agent = await platformApi.agent(studioAgentId);
      if (viewClosed.value) return false;
      if (agent.status !== "ready") {
        studioError.value =
          t(managedChat ? "uiCoverage.app.draftAgent" : "uiCoverage.app.unpublishedAgent", { name: agent.name });
        return false;
      }
      studioAgent.value = agent;
      return true;
    } catch (err) {
      const e = err as Error & { status?: number };
      if (e.status === 401) {
        tokenRejected.value = true;
        return false;
      }
      studioError.value =
        e.message || t("uiCoverage.app.cannotOpenAgent");
      return false;
    }
  }

  function backToStudio() {
    // A group conversation is reached from the group chat module: back there.
    navigateStudio(currentRoomBrief.value ? "/manage/rooms" : "/manage");
  }

  return {
    studioEntryResolving, studioEntry, studioEntryLoading, personalAssistant, initialWebsiteLink, managedWebsites, tokenRejected,
    authMode, authPassword, isAdmin, computerUse, canEditStarters, gated, entered, adoptAuthStatus, loadStudioAgent, backToStudio,
  };
}

export type StudioEntryApi = ReturnType<typeof useStudioEntry>;
