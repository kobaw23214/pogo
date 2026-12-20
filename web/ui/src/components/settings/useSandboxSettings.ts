import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { SandboxInfo } from "@/api/types";
import { toast } from "@/components/base";

// ── 沙箱 / Sandbox ───────────────────────────────────────────────────────────
// The runtime switch for OS containment, delivered the way the operator asked
// for it: visible and changeable from the dialog. It is a deliberate escape
// hatch, and the section is built to keep the choice an informed one — the
// current state is shown next to it, and choosing a mode that means
// unconfined execution shows the cost in red before it is saved.
export function useSandboxSettings() {
  const { t } = useI18n();

  const sandbox = ref<SandboxInfo | null>(null);
  const sandboxError = ref("");
  const sandboxLoading = ref(false);
  const sandboxSaving = ref(false);
  const sandboxChoice = ref<"" | "enforce" | "degrade" | "off">("");

  async function loadSandbox() {
    sandboxLoading.value = true;
    sandboxError.value = "";
    try {
      const info = await api.getSandbox();
      sandbox.value = info;
      sandboxChoice.value = info.override;
    } catch (err) {
      sandboxError.value = err instanceof Error ? err.message : String(err);
    } finally {
      sandboxLoading.value = false;
    }
  }

  async function saveSandbox() {
    sandboxSaving.value = true;
    sandboxError.value = "";
    try {
      const info = await api.saveSandbox(sandboxChoice.value);
      sandbox.value = info;
      sandboxChoice.value = info.override;
      toast(t("settingsDialog.sandboxSaved"), { tone: "success" });
    } catch (err) {
      sandboxError.value = err instanceof Error ? err.message : String(err);
    } finally {
      sandboxSaving.value = false;
    }
  }

  // What the current choice would mean once saved: "follow env" resolves
  // against the deployment's baseline. Unconfined execution is the outcome the
  // warning exists for — off always, degrade only when the sandbox is actually
  // unavailable here.
  const sandboxChoiceUnconfined = computed(() => {
    const s = sandbox.value;
    if (!s) return false;
    const mode = sandboxChoice.value === "" ? s.env_mode : sandboxChoice.value;
    if (mode === "off") return true;
    if (mode === "degrade" && !!s.unavailable) return true;
    return false;
  });

  // The sandbox's dirty bit: the picker says something the saved override does
  // not. "" means "follow env", which is the absence of an override.
  const sandboxDirty = computed(
    () => !!sandbox.value && sandboxChoice.value !== (sandbox.value.override ?? ""),
  );
  /** Back to the saved override. */
  function discardSandbox() {
    if (sandbox.value) sandboxChoice.value = sandbox.value.override ?? "";
  }

  const sandboxStatusText = computed(() => {
    const s = sandbox.value;
    if (!s) return "";
    if (s.active) {
      return t("settingsDialog.sandboxStatusOn", {
        effective: s.effective,
        proc: s.proc ? t("settingsDialog.sandboxProcPrivate") : t("settingsDialog.sandboxProcShared"),
        net: s.net ? t("settingsDialog.sandboxNetAllowed") : t("settingsDialog.sandboxNetDenied"),
      });
    }
    if (s.unavailable) {
      const key = s.effective === "enforce" ? "settingsDialog.sandboxStatusRefused" : "settingsDialog.sandboxStatusDegraded";
      return t(key, { why: s.unavailable });
    }
    return t("settingsDialog.sandboxStatusOff");
  });

  // Whether conversations' commands are kept apart from each other, which is
  // what matters on a multi-account host; empty off Linux.
  const sandboxIsolation = computed<{ text: string; bad: boolean } | null>(() => {
    const s = sandbox.value;
    switch (s?.isolation) {
      case "session": return { text: t("settingsDialog.sandboxIsolationSession"), bad: false };
      case "shared": return { text: t("settingsDialog.sandboxIsolationShared"), bad: true };
      case "none": return { text: t("settingsDialog.sandboxIsolationNone", { why: s.isolation_reason ?? "" }), bad: true };
      case "no_commands": return { text: t("settingsDialog.sandboxIsolationNoCommands", { why: s.isolation_reason ?? "" }), bad: true };
    }
    return null;
  });

  return {
    sandbox, sandboxError, sandboxLoading, sandboxSaving, sandboxChoice,
    loadSandbox, saveSandbox, discardSandbox, sandboxChoiceUnconfined, sandboxDirty, sandboxStatusText, sandboxIsolation,
  };
}

export type SandboxSettingsStore = ReturnType<typeof useSandboxSettings>;
