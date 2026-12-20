import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from "vue";
import { api, computerApi, type AutomaticComputer, type ComputerCommand, type ComputerPresence, type ComputerProgress } from "@/api/client";
import { diveContextText, type DiveGrounding } from "@/api/types";
import { computerControlKey } from "@/agent/computerFailure";
import { visionOptions } from "@/agent/computerVision";
import { validAppScope } from "@/agent/computerApps";
import { isDelegatedEmbed } from "@/api/delegated";
import type { PageStateApi } from "./usePageState";
import type { StudioEntryApi } from "./useStudioEntry";
import type { AssistantModeApi } from "./useAssistantMode";
import type { CommandsApi } from "./useCommands";
import type { HubApi } from "./useHub";
import type { ModelConnectionApi } from "./useModelConnection";

type Needs = Pick<PageStateApi, "isStudio" | "studioAgentId" | "studioAgent" | "sessions" | "current" | "models" | "embedded" |
  "studioCapabilities" | "viewClosed" | "t" | "sending" | "busy" | "studioCapabilitiesError" | "showFlash"> &
  Pick<StudioEntryApi, "entered" | "computerUse"> & Pick<AssistantModeApi, "assistantLayout"> &
  Pick<HubApi, "workflowCanvasActive"> & Pick<CommandsApi, "policy"> & Pick<ModelConnectionApi, "drafting" | "modelInEffect">;

export interface ComputerChoice {
  device: string;
  name: string;
  fingerprint: string;
  control: boolean;
  visual: boolean;
  realtime?: boolean;
  vision_model?: string;
  continuous?: boolean;
  desktop_fusion?: boolean;
  desktop_overview?: boolean;
  full_desktop?: boolean;
  // Present only while the initiating Dive page is attached.
  displayCapable?: boolean;
  playbackCapable?: boolean;
  previewCapable?: boolean;
  displayID?: string;
  apps?: string[];
  model: string;
}

type State = Exclude<ComputerPresence, "stopped"> | "unconfirmed";
// A reference narrows the next selection; it cannot supply an old ticket,
// goal, image, action plan or control handle to the worker.
export type DiveScope = boolean | "single_click" | { referenceRun: string; action: "inspect" | "click" };
type Grant = { sid: string; ticket: string; choice: ComputerChoice; explicit: boolean; snapshotOnly?: boolean; stopping: boolean; confirmedStop?: boolean; pulse?: AbortController; command?: AbortController };

function continuousDesktop(choice: ComputerChoice) {
  return choice.full_desktop && choice.visual && choice.realtime && choice.continuous &&
    choice.desktop_fusion && choice.control && !choice.desktop_overview && !choice.apps;
}

// The context is data for resolving a target, never a source of grant or
// command fields. Do not copy arbitrary properties from the caller.
function groundingFields(context?: DiveGrounding): DiveGrounding {
  return {
    ...(context?.dive_context?.length ? { dive_context: diveContextText(context.dive_context) } : {}),
    ...(context?.dive_focus ? { dive_focus: context.dive_focus } : {}),
  };
}

export const instructionLimit = 512;
export const editLimit = 16;
export function validInstruction(value: string): boolean {
  return !!value.trim() && [...value].length <= instructionLimit && !/[\p{Cc}\p{Zl}\p{Zp}]/u.test(value);
}

// Per page instance. Do not put the selection or its ticket into the editor,
// local storage, the inbox, history, or the session event stream.
export function useComputer(page: Needs) {
  const { current, studioAgent, modelInEffect, studioCapabilities, sending, t } = page;
  const choice = shallowRef<ComputerChoice | null>(null);
  const state = ref<State | null>(null);
  const progress = shallowRef<ComputerProgress>();
  const awaiting = ref<ComputerCommand["action"] | null>(null);
  const canPause = computed(() => !!progress.value?.revision && !awaiting.value &&
    (state.value === "active" || state.value === "connecting"));
  const paused = computed(() => !!progress.value?.revision && !awaiting.value && state.value === "paused");
  const canEdit = computed(() => (canPause.value || paused.value) && !grant?.snapshotOnly && (progress.value?.edits ?? 0) < editLimit);
  const privateChat = computed(() => {
    const agent = studioAgent.value;
    if (!page.computerUse.value || !page.entered.value || page.viewClosed.value || !page.isStudio ||
        page.embedded || isDelegatedEmbed || page.workflowCanvasActive.value || page.assistantLayout.value || page.policy.value.mode === "plan" ||
        !agent?.can_edit || agent.super || agent.status !== "ready") return false;
    if (!current.value) return page.drafting.value;
    const row = page.sessions.value.find(s => s.id === current.value);
    return !!row && !row.room && !row.assistant && !row.delegated_by;
  });
  const enabled = computed(() => privateChat.value && (current.value
    ? !page.studioCapabilitiesError.value && studioCapabilities.value?.tools?.includes("computer") === true
    : studioAgent.value?.tools?.includes("computer") === true));
  const visualModel = computed(() => {
    const id = modelInEffect.value;
    return !!id && page.models.value.some(m => (m.id === id || m.aliases?.includes(id)) && m.sees_images === true);
  });

  let grant: Grant | null = null;
  const inspecting = (selected: ComputerChoice) => grant?.choice === selected && !!grant.snapshotOnly;
  let timer: ReturnType<typeof setInterval> | undefined;
  let stopCheck: ReturnType<typeof setTimeout> | undefined;

  function reset() {
    grant?.pulse?.abort();
    grant?.command?.abort();
    awaiting.value = null;
    progress.value = undefined;
    clearTimeout(stopCheck);
    clearInterval(timer);
    grant = null;
    choice.value = null;
    state.value = null;
  }

  // On navigation the old request may still return a ticket. The identity
  // check after select retires it without touching the next conversation.
  function leave() {
    const old = grant;
    reset();
    if (old?.ticket) void computerApi.stop(old.sid, old.ticket).catch(() => {});
  }

  async function stop() {
    const active = grant;
    if (!active?.ticket) { leave(); return; }
    if (state.value === "stopping") return;
    active.stopping = true;
    active.pulse?.abort();
    active.command?.abort();
    awaiting.value = null;
    clearInterval(timer);
    state.value = "stopping";
    await confirmStop(active, 0);
  }

  // Only the stop response for this exact paused grant proves release.
  // A reset caused by leaving the page, or a missing ticket, cannot do so.
  function stopPaused(selected: ComputerChoice) {
    const active = grant;
    if (!active?.explicit || !active.ticket || active.stopping || active.command ||
        !enabled.value || !paused.value || active.sid !== current.value ||
        active.choice !== selected || choice.value !== selected ||
        ["unknown", "dispatched"].includes(progress.value?.last_action ?? "")) return;
    void stop();
    return () => active.confirmedStop === true;
  }

  async function confirmStop(active: Grant, attempt: number) {
    if (active !== grant) return;
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 4000);
    try {
      const result = await computerApi.stop(active.sid, active.ticket, controller.signal);
      if (grant !== active) return;
      if (result.state === "stopped") {
        active.confirmedStop = true;
        reset();
      }
      else if (attempt < 6) {
        // Recheck the idempotent stop endpoint without extending the lease.
        stopCheck = setTimeout(() => { void confirmStop(active, attempt + 1); }, 2000);
      } else state.value = "unconfirmed";
    } catch {
      if (grant === active) state.value = "unconfirmed";
    } finally {
      clearTimeout(timeout);
    }
  }

  function receive(active: Grant, result: ComputerProgress) {
    if (active !== grant || active.stopping) return false;
    if (result.reason === "CONTROL_UNCONFIRMED") page.showFlash(t("computer.controlFailed"), "error");
    if (result.device !== active.choice.device || result.state === "stopping") {
      void stop();
      return false;
    }
    if (result.state === "stopped") {
      // The terminal pulse can contain the only receipt for the last
      // input. Let the synchronous Dive observer copy just that enum
      // before wiping all control state and dropping this exact grant.
      if (result.last_action) progress.value = result;
      reset();
      if (result.last_action === "unknown" || result.last_action === "dispatched") page.showFlash(t("computer.unverifiedStop"), "info");
      else if (result.reason === "USER_TAKEOVER") page.showFlash(t("computer.takenOver"), "info");
      else if (result.reason === "APPROVAL_TIMEOUT") page.showFlash(t("computer.timeout"), "error");
      else if (result.reason && result.reason !== "USER_STOP") {
        const key = computerControlKey(result.reason);
        if (key) page.showFlash(t("runNotice.reason." + key), "error");
      }
      return false;
    }
    // An older server can still stop, but cannot safely accept an edit.
    if (progress.value?.revision && result.revision && result.revision < progress.value.revision) return false;
    progress.value = result;
    state.value = result.state;
    return true;
  }

  async function pulse(active: Grant) {
    if (active !== grant || active.stopping || active.command || active.pulse || !active.ticket) return;
    const controller = active.pulse = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 4000);
    try {
      const result = await computerApi.presence(active.sid, active.ticket, controller.signal);
      if (active.pulse === controller) receive(active, result);
    } catch {
      // Never display an active grant after losing the server. Stop renewing
      // and seek positive confirmation instead of retrying the action.
      if (grant === active && active.pulse === controller && !active.stopping) void stop();
    } finally {
      if (active.pulse === controller) active.pulse = undefined;
      clearTimeout(timeout);
    }
  }

  // The ticket stays in the initiating page's closure. Supersede any outstanding
  // presence response and serialize controls, except stop which always wins.
  async function command(request: ComputerCommand): Promise<boolean> {
    const active = grant;
    const revision = progress.value?.revision;
    if (!active?.ticket || !revision || active.stopping || active.command || !enabled.value ||
        (request.action === "pause" ? !canPause.value : !paused.value) ||
        (request.action === "steer" && (!canEdit.value || !validInstruction(request.text)))) return false;
    active.pulse?.abort();
    active.pulse = undefined;
    const controller = active.command = new AbortController();
    awaiting.value = request.action;
    const timeout = setTimeout(() => controller.abort(), 4000);
    try {
      const reply = await computerApi.control(active.sid, active.ticket, revision, request, controller.signal);
      return receive(active, reply);
    } catch (err) {
      if (active !== grant || active.stopping) return false;
      // An explicit conflict is safe to refresh. Never retry a command,
      // including one whose receipt may have been lost in transit.
      if ((err as { status?: number })?.status === 409) {
        page.showFlash(t("computer.conflict"), "error");
      } else {
        page.showFlash(t("computer.controlFailed"), "error");
        void stop();
      }
      return false;
    } finally {
      clearTimeout(timeout);
      active.command = undefined;
      if (grant === active && !active.stopping) {
        awaiting.value = null;
        void pulse(active);
      }
    }
  }

  async function steer(text: string, amendment?: "append" | "replace", grounding?: DiveGrounding) {
    if (grant?.snapshotOnly) return false;
    if (amendment === undefined && !grounding) return command({ action: "steer", text });
    if (!grant?.explicit || !continuousDesktop(grant.choice) ||
        grant.choice !== choice.value || grant.sid !== current.value ||
        (amendment !== undefined && amendment !== "append" && amendment !== "replace")) return false;
    return command({ action: "steer", text, ...(amendment ? { amendment } : {}), ...groundingFields(grounding) });
  }

  async function submit(sid: string, selected: ComputerChoice, send: (ticket: string) => Promise<unknown>, scope: DiveScope = false, grounding?: DiveGrounding) {
    const reference = typeof scope === "object" ? scope : undefined;
    const snapshotOnly = scope === true || reference?.action === "inspect";
    const singleClick = scope === "single_click";
    if ((singleClick || reference || grounding) && (!continuousDesktop(selected) ||
        (reference && (!reference.referenceRun || !selected.displayID ||
          (reference.action !== "inspect" && reference.action !== "click"))))) throw new Error(t("computer.unavailable"));
    // Only a fresh personal session can redeem this page's explicit choice.
    const valid = () => privateChat.value && current.value === sid && choice.value === selected && !page.busy.value;
    if (!valid() || grant || (snapshotOnly && (!selected.full_desktop || !selected.visual))) {
      throw new Error(t("computer.unavailable"));
    }
    const active: Grant = { sid, choice: selected, explicit: true, snapshotOnly, ticket: "", stopping: false };
    grant = active;
    state.value = "pending";
    try {
      // A draft has no session policy. Resolve the actual model and grants
      // after creating its sid, including a non-default model picked on it.
      const policy = studioCapabilities.value ?? await api.studioSessionCapabilities(page.studioAgentId, sid);
      const { device, control, visual, model, realtime, apps, vision_model, continuous, desktop_fusion, desktop_overview, full_desktop } = selected;
      if ((full_desktop !== undefined && typeof full_desktop !== "boolean") ||
          (full_desktop && (!desktop_fusion || !continuous || desktop_overview || apps)) ||
          (desktop_fusion !== undefined && typeof desktop_fusion !== "boolean") ||
          (desktop_fusion && (visual !== true || realtime !== true)) ||
          (desktop_overview !== undefined && typeof desktop_overview !== "boolean") ||
          (desktop_overview && desktop_fusion !== true) ||
          (realtime && !visual) || (!realtime && (continuous || vision_model !== undefined)) || (apps && (!control || !realtime || !validAppScope(apps))) ||
          !valid() || grant !== active || !policy.tools?.includes("computer") ||
          page.studioCapabilitiesError.value || (policy.model && policy.model !== model) ||
          (visual && vision_model === undefined && !page.models.value.some(m => (m.id === model || m.aliases?.includes(model)) && m.sees_images))) {
        throw new Error(t("computer.unavailable"));
      }
      // A draft only has the Agent's requested model list. Revalidate the
      // actual session and receiver before requesting a single-use ticket.
      if (vision_model !== undefined) {
        const options = await computerApi.models(sid);
        if (!valid() || grant !== active || !visionOptions(options, model)?.some(m => m.id === vision_model)) {
          throw new Error(t("computer.unavailable"));
        }
      }
      const result = await computerApi.select(sid, {
        ...groundingFields(grounding),
        device, control: snapshotOnly ? false : control, visual, ...(snapshotOnly ? { snapshot_only: true } : {}),
        ...(singleClick ? { single_click: true } : {}),
        ...(reference ? { reference_run: reference.referenceRun } : {}),
        ...(reference?.action === "click" ? { clarified_click: true } : {}),
        ...(realtime ? { realtime: true } : {}), ...(apps ? { apps } : {}),
        ...(vision_model ? { vision_model } : {}), ...(continuous ? { continuous: true } : {}),
        ...(desktop_fusion ? { desktop_fusion: true } : {}),
        ...(desktop_overview ? { desktop_overview: true } : {}),
        ...(full_desktop !== undefined ? { full_desktop } : {}),
        ...(full_desktop && selected.displayID ? { display_id: selected.displayID } : {}),
      });
      if (!result.ticket || grant !== active || !valid()) {
        if (result.ticket) void computerApi.stop(sid, result.ticket).catch(() => {});
        throw new Error(t("computer.unavailable"));
      }
      active.ticket = result.ticket;
      // Short action sequences can move from verified to final reply
      // within a second. Only explicit live control needs a faster pulse.
      // pulse() still allows one in-flight request, preemptible by Stop.
      const interval = realtime && control ? 250 : 1000;
      timer = setInterval(() => { void pulse(active); }, interval);
      await send(active.ticket);
      void pulse(active);
    } catch (error) {
      if (active === grant) {
        if (active.ticket) void stop();
        else reset();
      }
      throw error;
    }
  }

  // Only the page which sent this message receives the automatic grant.
  // Never persist it, attach it to a later message, or keep it alive after navigation.
  function adopt(sid: string, target: AutomaticComputer) {
    if (!target.ticket) return;
    if (current.value !== sid || !privateChat.value || grant || !target.device || page.viewClosed.value) {
      void computerApi.stop(sid, target.ticket).catch(() => {});
      return;
    }
    const { device, name, fingerprint, control, visual, ticket } = target;
    const selected: ComputerChoice = { device, name, fingerprint, control, visual, model: modelInEffect.value ?? "",
      ...(target.full_desktop ? { full_desktop: true, desktop_fusion: true, realtime: true, continuous: true, vision_model: target.vision_model } : {}) };
    const active: Grant = { sid, ticket, choice: selected, explicit: false, stopping: false };
    grant = active;
    choice.value = selected;
    state.value = "connecting";
    timer = setInterval(() => { void pulse(active); }, target.full_desktop ? 250 : 1000);
    void pulse(active);
  }

  // Bind to the exact grant at question time. Even reselecting the same
  // computer in this session must not transfer a pending question to it.
  function bindDesktopView(selected: ComputerChoice) {
    const active = grant;
    return (sid: string) => {
      if (!active?.explicit || grant !== active || active.sid !== sid || current.value !== sid ||
          !enabled.value || active.stopping || active.command || state.value !== "active" ||
          active.choice !== selected || choice.value !== selected || modelInEffect.value !== selected.model ||
          !selected.control || !selected.visual || !selected.realtime || !selected.continuous ||
          !selected.full_desktop || !selected.desktop_fusion) return;
      return active.ticket;
    };
  }

  watch(current, (sid, before) => {
    if (sid && !before && sending.value && !grant) return; // new-session draft
    leave();
  }, { flush: "sync" });
  watch(privateChat, allowed => { if (!allowed) leave(); });
  watch([modelInEffect, enabled], ([model, allowed]) => {
    if (!choice.value || (!grant && sending.value)) return;
    if ((model && model !== choice.value.model && (!current.value || studioCapabilities.value)) || (!allowed && !!studioCapabilities.value)) leave();
  });
  onMounted(() => {
    window.addEventListener("pagehide", leave);
    window.addEventListener("pogo:auth-changed", leave);
  });
  onBeforeUnmount(() => {
    window.removeEventListener("pagehide", leave);
    window.removeEventListener("pogo:auth-changed", leave);
    leave();
  });
  return { choice, state, enabled, visualModel, stop, stopPaused, submit, adopt, bindDesktopView, inspecting, progress, awaiting, canPause, canEdit, paused,
    pause: () => command({ action: "pause" }),
    resume: () => command({ action: "resume" }),
    steer,
    dismissUnconfirmed() {
      if (state.value === "unconfirmed") leave();
    },
  };
}

export type ComputerControls = ReturnType<typeof useComputer>;
