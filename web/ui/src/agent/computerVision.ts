import { computed, ref, shallowRef, watch, type Ref } from "vue";
import { computerApi, type ComputerModel, type ComputerModels } from "@/api/client";
import type { ModelInfo } from "@/api/types";
import { computerModelIssueKey } from "./computerFailure";

type Models = ComputerModels["models"];

// The session endpoint reports previous attempts. Opening or changing the
// picker never probes a model and never changes the recipient on its own.
export function compatibilityHint(model?: ComputerModel) {
  switch (model?.compatibility) {
    case "adapted": return { label: "computer.adapted", hint: "computer.adaptedHint", warning: false };
    case "unsupported": return { label: "computer.unsupported", hint: "runNotice.reason." + computerModelIssueKey(model.reason), warning: true };
  }
}

// A model ID is only a valid recipient in the session which supplied it.
// Ambiguous IDs cannot be represented unambiguously in a selection.
export function visionOptions(snapshot: ComputerModels, current: string): Models | undefined {
  if (!current || current !== snapshot?.current || !Array.isArray(snapshot.models)) return;
  const seen = new Set<string>();
  for (const model of snapshot.models) {
    if (typeof model?.id !== "string" || !model.id.trim() || model.id !== model.id.trim() || seen.has(model.id)
      || typeof model.provider !== "string" || !model.provider.trim()) return;
    seen.add(model.id);
  }
  return snapshot.models;
}

// For a draft, pickerModels already intersects the Agent policy and catalog.
// The server's actual session policy is checked again on Send.
export function draftVisionOptions(models: ModelInfo[]): Models {
  return models.filter(model => model.sees_images && model.configured && !model.placeholder)
    .map(({ id, provider }) => ({ id, provider }));
}

export function useComputerVision(
  enabled: Ref<boolean>, sid: Ref<string | null>, primary: Ref<string | undefined>, pickerModels: Ref<ModelInfo[]>,
) {
  const refreshKey = ref(0);
  const pending = ref(false);
  const policy = shallowRef<ComputerModels>();
  const options = computed(() => {
    if (!enabled.value || !primary.value) return;
    if (!sid.value) return draftVisionOptions(pickerModels.value);
    if (policy.value) return visionOptions(policy.value, primary.value);
  });
  const failed = computed(() => enabled.value && !pending.value && !options.value);
  watch([enabled, sid, primary, refreshKey], async ([active, id, current], _, onCleanup) => {
    policy.value = undefined;
    pending.value = false;
    if (!active || !id || !current) return;
    const request = new AbortController();
    onCleanup(() => request.abort());
    pending.value = true;
    try {
      const response = await computerApi.models(id, request.signal);
      if (!request.signal.aborted) policy.value = response;
    } catch {
      // Do not fall back to the main model for an explicit recipient.
    } finally {
      if (!request.signal.aborted) pending.value = false;
    }
  }, { immediate: true, flush: "sync" });
  return { options, failed, pending, refresh: () => { refreshKey.value++; } };
}
