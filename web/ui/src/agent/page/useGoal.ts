import { computed, ref, watch } from "vue";
import { api, type GoalBudget } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import { confirmAction } from "@/components/base/confirm";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { SessionsApi } from "./useSessions";
import type { ComposerReferencesApi } from "./useComposerReferences";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "current" | "stream" | "t" | "showFlash" | "input" | "busy" | "canUse"> &
  Pick<RoomApi,
    "currentRoomBrief" | "roomViewer"> &
  Pick<SessionsApi,
    "createSessionForFirstMessage"> &
  Pick<ComposerReferencesApi,
    "focusComposer">;

// Goal mode (parity 8; core-finish 05167be8, web/goal.go): a goal — when the
// work is done, and a budget — set from the plus menu or the command palette,
// changed and paused from the bar above the message box. Only by hand, per
// conversation; never in a group or on an embedded page, where the server
// refuses it too.
export function useGoal(page: Needs) {
  const { current, stream, t, showFlash, input, busy, canUse, currentRoomBrief, roomViewer, createSessionForFirstMessage, focusComposer } = page;

  const goal = computed(() => stream.goal.value);
  const goalAvailable = computed(() => !isDelegatedEmbed && canUse("conversation") && !currentRoomBrief.value && !roomViewer.value);
  const goalDialogOpen = ref(false);
  /** What the dialog opens with: the goal being changed, or what is in the message box. */
  const goalDraft = ref("");
  const goalBusy = ref(false);

  function openGoalDialog(): boolean {
    if (!goalAvailable.value) return false;
    goalDraft.value = goal.value ? goal.value.condition : input.value.trim();
    goalDialogOpen.value = true;
    return true;
  }
  watch(current, () => { goalDialogOpen.value = false; });
  watch(goalDialogOpen, (open, was) => { if (was && !open) focusComposer(); });

  function failure(err: unknown): string {
    const status = (err as { status?: number } | null)?.status;
    return status === 409 ? t("goal.busy") : t("goal.failed", { msg: err instanceof Error ? err.message : String(err) });
  }

  /** Sets the goal, or changes the one there is. Answers what went wrong, "" when it went. */
  async function submitGoal(condition: string, budget: GoalBudget): Promise<string> {
    if (goalBusy.value) return "";
    goalBusy.value = true;
    try {
      if (goal.value && current.value) {
        await api.goalEdit(current.value, condition, budget);
      } else {
        // A new conversation's first message is the goal: it is made first.
        const sid = current.value ?? await createSessionForFirstMessage();
        if (!sid) return t("goal.failed", { msg: "" });
        await api.goalSet(sid, condition, budget);
        // The box's words went as the goal.
        if (input.value.trim() && input.value.trim() === condition.trim()) input.value = "";
      }
      goalDialogOpen.value = false;
      return "";
    } catch (err) {
      return failure(err);
    } finally {
      goalBusy.value = false;
    }
  }

  async function goalAct(kind: "pause" | "resume" | "clear"): Promise<void> {
    const sid = current.value;
    if (!sid || !goal.value || goalBusy.value) return;
    if (kind === "clear" && goal.value.state !== "met") {
      const sure = await confirmAction({
        title: t("goal.clearTitle"), body: t("goal.clearBody"),
        confirm: t("goal.clearConfirm"), cancel: t("common.cancel"), danger: true,
      });
      if (!sure) return;
    }
    goalBusy.value = true;
    try {
      if (kind === "pause") await api.goalPause(sid);
      else if (kind === "resume") await api.goalResume(sid);
      else await api.goalClear(sid);
    } catch (err) {
      showFlash(failure(err), "error");
    } finally {
      goalBusy.value = false;
    }
  }

  /** Setting a goal waits for the round that is going; changing one does not. */
  const goalMenuDisabled = computed(() => !goal.value && busy.value);

  return { goal, goalAvailable, goalDialogOpen, goalDraft, goalBusy, goalMenuDisabled, openGoalDialog, submitGoal, goalAct };
}

export type GoalApi = ReturnType<typeof useGoal>;
