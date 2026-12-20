import { computed, onScopeDispose, ref, watch } from "vue";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import type { ConversationPolicyMode, ModelInfo, PolicyState, Snapshot } from "@/api/types";
import { gt } from "@/i18n";
import { studioSessionModels, type StudioSessionCapabilities } from "./studioSessionCapabilities";

interface PeekSettingsScope {
  agentId: string;
  sessionId: string;
  allowChanges: boolean;
}

interface PeekSettingsView {
  verifiedSession?: string | null;
  canDecide?: boolean;
  snapshot?: Snapshot | null;
}

/** The right pane reads and changes only the session its transcript verified. */
export function usePeekComposerSettings(scope: () => PeekSettingsScope, view: () => PeekSettingsView | null) {
  const catalog = ref<ModelInfo[]>([]);
  const capabilities = ref<StudioSessionCapabilities | null>(null);
  const streamModel = ref<string>();
  const policy = ref<PolicyState>();
  const modelLoading = ref(false);
  const savingModel = ref(false);
  const savingPolicy = ref(false);
  const settingsError = ref("");
  const generation = ref(0);
  let modelRequest = 0;

  const target = computed(() => {
    const selected = view();
    return selected?.verifiedSession === scope().sessionId ? selected : null;
  });
  const snapshot = computed(() => target.value?.snapshot);
  const canConfigure = computed(() => !isDelegatedEmbed && scope().allowChanges && !!target.value?.canDecide && !!snapshot.value);
  const models = computed(() => studioSessionModels(catalog.value, capabilities.value));
  const model = computed(() => streamModel.value || capabilities.value?.model);
  const modelLocked = computed(() => !canConfigure.value || modelLoading.value || savingModel.value || models.value.length < 2
    || !!snapshot.value?.run.active || !!snapshot.value?.compacting || !!snapshot.value?.run.model_config_pending);
  const policyLocked = computed(() => !canConfigure.value || savingPolicy.value);

  watch(() => [scope().agentId, scope().sessionId], () => {
    ++generation.value;
    capabilities.value = null;
    streamModel.value = undefined;
    policy.value = undefined;
    modelLoading.value = savingModel.value = savingPolicy.value = false;
    settingsError.value = "";
  }, { flush: "sync" });
  onScopeDispose(() => { ++generation.value; });

  watch([generation, () => snapshot.value?.run.model], ([, value]) => { if (value) streamModel.value = value; }, { immediate: true });
  watch([generation, () => snapshot.value?.policy], ([, value]) => { if (value) policy.value = value; }, { immediate: true });

  function reportFailure(error: unknown, modelChange = false) {
    settingsError.value = modelChange && (error as { status?: number } | undefined)?.status === 409
      ? gt("agentView.flash.modelBusy")
      : gt("agentView.flash.switchFailed", { msg: error instanceof Error ? error.message : String(error) });
  }

  async function loadModels() {
    if (!canConfigure.value) return;
    const { agentId, sessionId } = scope();
    const origin = generation.value;
    const request = ++modelRequest;
    const current = () => origin === generation.value && request === modelRequest;
    modelLoading.value = true;
    try {
      const [available, allowed] = await Promise.all([api.models(), api.studioSessionCapabilities(agentId, sessionId)]);
      if (!current()) return;
      catalog.value = available.models;
      capabilities.value = allowed;
    } catch (error) {
      if (current()) reportFailure(error);
    } finally {
      if (current()) modelLoading.value = false;
    }
  }

  watch([generation, canConfigure, () => !!snapshot.value?.run.model_config_pending], ([, allowed, pending], previous) => {
    if (allowed && (!capabilities.value || (previous?.[2] && !pending))) void loadModels();
  }, { immediate: true });

  async function switchModel(id: string) {
    if (modelLocked.value || id === model.value || !models.value.some(item => item.id === id && item.configured)) return;
    const { sessionId } = scope();
    const origin = generation.value, before = snapshot.value?.run.model;
    savingModel.value = true;
    settingsError.value = "";
    try {
      const receipt = await api.setModel(sessionId, id);
      if (origin !== generation.value) return;
      if (snapshot.value?.run.model === before) streamModel.value = receipt.model;
      void loadModels();
    } catch (error) {
      if (origin === generation.value) reportFailure(error, true);
    } finally {
      if (origin === generation.value) savingModel.value = false;
    }
  }

  async function pickPolicy(mode: ConversationPolicyMode) {
    if (policyLocked.value || !policy.value || mode === policy.value.mode) return;
    const { sessionId } = scope();
    const origin = generation.value, before = snapshot.value?.policy;
    savingPolicy.value = true;
    settingsError.value = "";
    try {
      const receipt = await api.setPolicy(sessionId, mode);
      if (origin === generation.value && snapshot.value?.policy === before) policy.value = receipt;
    } catch (error) {
      if (origin === generation.value) reportFailure(error);
    } finally {
      if (origin === generation.value) savingPolicy.value = false;
    }
  }

  return { models, model, modelLocked, modelLoading, policy, policyLocked, settingsError, switchModel, pickPolicy };
}
