import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { WorkflowSettingsInfo } from "@/api/types";
import { toast } from "@/components/base";

// ── 工作流 / Workflows ───────────────────────────────────────────────────────
// How long one execution of an Agent workflow may run. The field holds
// minutes and starts at the limit in force; a save applies to executions that
// start after it (web/agent_workflow_budget.go), so nothing already executing
// is cut short or stretched by it.
export function useWorkflowSettings() {
  const { t } = useI18n();

  /** What the server last said: the saved override, the default, the limit in force, the bound. */
  const workflow = ref<WorkflowSettingsInfo | null>(null);
  /** The field, in minutes. An emptied number input leaves "" here, which a save refuses. */
  const workflowMinutes = ref<number | string>(0);
  const workflowError = ref("");
  const workflowLoading = ref(false);
  const workflowSaving = ref(false);

  async function loadWorkflow() {
    workflowLoading.value = true;
    workflowError.value = "";
    try {
      const info = await api.getWorkflowSettings();
      workflow.value = info;
      workflowMinutes.value = info.effective_minutes;
    } catch (err) {
      workflowError.value = err instanceof Error ? err.message : String(err);
    } finally {
      workflowLoading.value = false;
    }
  }

  async function saveWorkflow() {
    const info = workflow.value;
    if (!info) return;
    const minutes = workflowMinutes.value;
    if (typeof minutes !== "number" || !Number.isInteger(minutes) || minutes < 1 || minutes > info.max_minutes) {
      toast(t("settingsDialog.workflowTimeLimitBad", { max: info.max_minutes }), { tone: "error" });
      return;
    }
    workflowSaving.value = true;
    workflowError.value = "";
    try {
      // The default itself is saved as "follow the default" (0), so the
      // setting moves with it if a later version changes the default.
      const next = await api.saveWorkflowSettings(minutes === info.default_minutes ? 0 : minutes);
      workflow.value = next;
      workflowMinutes.value = next.effective_minutes;
      toast(t("settingsDialog.workflowSaved"), { tone: "success" });
    } catch (err) {
      // The field keeps what was typed, so the save can be tried again. A 409
      // says the limit applies in this process but prefs.json was not
      // written: say so, and read the limit in force again so "Now" is true.
      const notKept = (err as { status?: number } | null)?.status === 409;
      workflowError.value = notKept ? t("settingsDialog.workflowTimeLimitNotKept") : err instanceof Error ? err.message : String(err);
      try {
        const fresh = await api.getWorkflowSettings();
        if (fresh) workflow.value = fresh;
      } catch {
        // The last snapshot stays; the error line already says what failed.
      }
    } finally {
      workflowSaving.value = false;
    }
  }

  /** The field says something the limit in force does not. */
  const workflowDirty = computed(() => !!workflow.value && workflowMinutes.value !== workflow.value.effective_minutes);
  /** One field, so one change at most. */
  const workflowChangeCount = computed(() => (workflowDirty.value ? 1 : 0));
  /** Back to the limit in force. */
  function discardWorkflow() {
    if (workflow.value) workflowMinutes.value = workflow.value.effective_minutes;
  }

  /** A number of minutes as it is said: whole hours in hours, anything else in minutes. */
  function durationText(minutes: number): string {
    if (minutes > 0 && minutes % 60 === 0) {
      const hours = minutes / 60;
      return t("settingsDialog.workflowHours", { n: hours }, hours);
    }
    return t("settingsDialog.workflowMinutes", { n: minutes }, minutes);
  }

  /** The limit an execution starting now runs under, for the section head. */
  const workflowNowText = computed(() => {
    const info = workflow.value;
    return info ? t("settingsDialog.workflowTimeLimitNow", { time: durationText(info.effective_minutes) }) : "";
  });

  /** The default and the range the field takes. */
  const workflowRangeText = computed(() => {
    const info = workflow.value;
    if (!info) return "";
    return t("settingsDialog.workflowTimeLimitRange", {
      time: durationText(info.default_minutes),
      max: info.max_minutes,
      maxTime: durationText(info.max_minutes),
    });
  });

  return {
    workflow, workflowMinutes, workflowError, workflowLoading, workflowSaving,
    loadWorkflow, saveWorkflow, discardWorkflow, workflowDirty, workflowChangeCount, workflowNowText, workflowRangeText,
  };
}

export type WorkflowSettingsStore = ReturnType<typeof useWorkflowSettings>;
