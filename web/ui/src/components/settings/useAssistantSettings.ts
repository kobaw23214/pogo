import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { AssistantSettingsInfo } from "@/api/types";
import { toast } from "@/components/base";

export function useAssistantSettings() {
  const { t } = useI18n();
  const assistant = ref<AssistantSettingsInfo | null>(null);
  const maxRunning = ref<number | string>("");
  const assistantError = ref("");
  const assistantLoading = ref(false);
  const assistantSaving = ref(false);
  const assistantDirty = computed(() => !!assistant.value && maxRunning.value !== assistant.value.max_running);
  const invalid = computed(() => {
    const n = maxRunning.value;
    return !!assistant.value && (typeof n !== "number" || !Number.isInteger(n) || n < 1 || n > assistant.value.max_allowed);
  });
  const rangeText = computed(() => assistant.value ? t("assistantSettings.range", {
    max: assistant.value.max_allowed, default: assistant.value.default_max_running,
  }) : "");

  function discardAssistant() {
    if (assistant.value) maxRunning.value = assistant.value.max_running;
    assistantError.value = "";
  }

  async function loadAssistant() {
    assistantLoading.value = true;
    assistantError.value = "";
    try {
      assistant.value = await api.getAssistantSettings();
      discardAssistant();
    } catch (err) {
      assistantError.value = err instanceof Error ? err.message : String(err);
    } finally {
      assistantLoading.value = false;
    }
  }

  async function saveAssistant() {
    if (!assistantDirty.value || assistantSaving.value || assistantLoading.value) return;
    if (invalid.value) {
      toast(rangeText.value, { tone: "error" });
      return;
    }
    assistantSaving.value = true;
    assistantError.value = "";
    try {
      assistant.value = await api.saveAssistantSettings(Number(maxRunning.value));
      maxRunning.value = assistant.value.max_running;
      toast(t("assistantSettings.saved"), { tone: "success" });
    } catch (err) {
      assistantError.value = err instanceof Error ? err.message : String(err);
    } finally {
      assistantSaving.value = false;
    }
  }

  return {
    assistant, maxRunning, assistantError, assistantLoading, assistantSaving, assistantDirty, invalid, rangeText,
    loadAssistant, saveAssistant, discardAssistant,
  };
}

export type AssistantSettingsStore = ReturnType<typeof useAssistantSettings>;
