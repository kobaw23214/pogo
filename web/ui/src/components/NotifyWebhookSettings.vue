<script setup lang="ts">
import { computed, onMounted, reactive, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, PgSegmented, confirmAction, toast } from "@/components/base";
import { api } from "@/api/client";
import type { NotifyWebhookPreset, NotifyWebhookView } from "@/api/types";
import { WEBHOOK_EXAMPLES, WEBHOOK_PRESETS, webhookInput, webhookRefusal, webhookSigns, webhookStatusLine } from "@/agent/notifyWebhook";
import { formatRelativeTime } from "@/agent/timeText";

/**
 * "页面关着时" in the 通知 group (parity list #2): a group bot — Feishu,
 * DingTalk, WeCom, or for an admin any address in a generic shape — that the
 * server tells "which Agent, which conversation, what happened" while no page
 * of the account's would. The address and the secret are written, never read
 * back: once saved the box says which host and the last four characters.
 * Nothing shows until the server has said whether there is a setting at all,
 * and nothing on a page that cannot have one (a published Agent's page).
 */
const { t, locale } = useI18n();

const view = ref<NotifyWebhookView | null>(null);
const form = reactive({ preset: "feishu" as NotifyWebhookPreset, address: "", secret: "", clearSecret: false, kinds: { waiting: true, finished: true }, withTitle: false });
const error = ref("");
const saving = ref(false);
const testing = ref(false);

function adopt(next: NotifyWebhookView) {
  view.value = next;
  if (next.preset) form.preset = next.preset;
  form.kinds = { ...next.kinds };
  form.withTitle = next.with_title;
  form.address = "";
  form.secret = "";
  form.clearSecret = false;
}

onMounted(async () => {
  try {
    adopt(await api.notifyWebhook());
  } catch {
    view.value = null; // not an account's page, or a server without it
  }
});

const presets = computed(() => WEBHOOK_PRESETS
  .filter((p) => p !== "generic" || view.value?.generic_allowed || view.value?.preset === "generic")
  .map((p) => ({ value: p, label: t(`notify.webhookPreset.${p}`) })));
const samePreset = computed(() => !!view.value?.configured && view.value.preset === form.preset);
const savedNote = computed(() => (samePreset.value && view.value?.host ? t("notify.webhookSaved", { host: view.value.host, tail: view.value.tail ?? "" }) : ""));
const statusLine = computed(() => webhookStatusLine(view.value?.status, t, (ms) => formatRelativeTime(ms)));
const canSave = computed(() => !!form.address.trim() || samePreset.value);

function refusal(err: unknown): string {
  const details = (err as { details?: { error?: unknown } } | null)?.details;
  const code = typeof details?.error === "string" ? details.error : err instanceof Error ? err.message : String(err);
  return webhookRefusal(code, form.preset, t);
}

async function save() {
  if (saving.value || !canSave.value) return;
  saving.value = true;
  error.value = "";
  try {
    adopt(await api.saveNotifyWebhook(webhookInput(form, {
      locale: locale.value,
      origin: location.origin,
      timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone || "",
      offsetMinutes: -new Date().getTimezoneOffset(),
    })));
    toast(t("notify.webhookSavedToast"));
  } catch (err) {
    error.value = refusal(err);
  } finally {
    saving.value = false;
  }
}

async function test() {
  if (testing.value) return;
  testing.value = true;
  error.value = "";
  try {
    const status = await api.testNotifyWebhook();
    if (view.value) view.value = { ...view.value, status };
    toast(status.ok ? t("notify.webhookTestSent") : statusLine.value, status.ok ? undefined : { tone: "error" });
  } catch (err) {
    error.value = refusal(err);
  } finally {
    testing.value = false;
  }
}

async function remove() {
  const sure = await confirmAction({
    title: t("notify.webhookRemoveTitle"),
    body: t("notify.webhookRemoveBody"),
    confirm: t("notify.webhookRemoveConfirm"),
    cancel: t("common.cancel"),
    danger: true,
  });
  if (!sure) return;
  try {
    adopt(await api.deleteNotifyWebhook());
  } catch (err) {
    error.value = refusal(err);
  }
}
</script>

<template>
  <section v-if="view" class="webhook" data-testid="notify-webhook" aria-labelledby="notify-webhook-title">
    <div class="webhook-head">
      <span id="notify-webhook-title" class="label">{{ t("notify.webhookTitle") }}</span>
      <span class="sub">{{ view.available ? t("notify.webhookHint") : t("notify.webhookOff") }}</span>
    </div>
    <form v-if="view.available" class="webhook-form" novalidate @submit.prevent="save">
      <PgSegmented v-model="form.preset" size="sm" :options="presets" :label="t('notify.webhookPresetLabel')" data-testid="notify-webhook-preset" />
      <label class="field">
        <span class="field-label">{{ t("notify.webhookAddress") }}</span>
        <el-input v-model="form.address" :placeholder="WEBHOOK_EXAMPLES[form.preset]" autocomplete="off" spellcheck="false" data-testid="notify-webhook-address" />
        <span v-if="savedNote" class="sub">{{ savedNote }}</span>
      </label>
      <label v-if="webhookSigns(form.preset)" class="field">
        <span class="field-label">{{ t("notify.webhookSecret") }}</span>
        <el-input v-model="form.secret" type="password" autocomplete="off" :placeholder="samePreset && view.has_secret ? t('notify.webhookSecretSaved') : ''" data-testid="notify-webhook-secret" />
        <span class="sub">{{ t("notify.webhookSecretHint") }}</span>
      </label>
      <fieldset class="webhook-kinds">
        <legend class="field-label">{{ t("notify.webhookWhen") }}</legend>
        <el-checkbox v-model="form.kinds.waiting" data-testid="notify-webhook-waiting">{{ t("notify.kindWaiting") }}</el-checkbox>
        <el-checkbox v-model="form.kinds.finished" data-testid="notify-webhook-finished">{{ t("notify.kindFinished") }}</el-checkbox>
      </fieldset>
      <div class="field">
        <el-checkbox v-model="form.withTitle" data-testid="notify-webhook-title">{{ t("notify.webhookWithTitle") }}</el-checkbox>
        <span class="sub">{{ t("notify.webhookWithTitleHint") }}</span>
      </div>
      <p v-if="error" class="webhook-error" role="alert">{{ error }}</p>
      <p v-else-if="statusLine" class="sub webhook-status" role="status" :class="{ 'is-warning': view.status.disabled || (view.status.at && !view.status.ok) }">{{ statusLine }}</p>
      <div class="webhook-actions">
        <PgButton v-if="view.configured" size="sm" variant="text" danger data-testid="notify-webhook-remove" @click="remove">{{ t("notify.webhookRemove") }}</PgButton>
        <PgButton v-if="view.configured" size="sm" :loading="testing" data-testid="notify-webhook-test" @click="test">{{ t("notify.webhookTest") }}</PgButton>
        <PgButton size="sm" type="submit" :loading="saving" :disabled="!canSave" data-testid="notify-webhook-save">{{ t("notify.webhookSave") }}</PgButton>
      </div>
    </form>
  </section>
</template>

<style scoped>
/* Below the system notifications, after a hairline like the group's own. */
.webhook {
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin-top: 8px;
  padding-top: 12px;
  border-top: 1px solid var(--el-border-color-extra-light);
}
.webhook-head {
  display: flex;
  flex-direction: column;
}
.label { font-weight: 500; }
.sub {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.sub.is-warning { color: var(--pg-warning-text); }
.webhook-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.field {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.field-label {
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.webhook-kinds {
  display: flex;
  flex-direction: column;
  margin: 0;
  padding: 0;
  border: 0;
}
.webhook-kinds legend { padding: 0; }
.webhook-kinds :deep(.el-checkbox),
.field :deep(.el-checkbox) { height: 32px; margin-right: 0; }
@media (max-width: 600px) {
  .webhook-kinds :deep(.el-checkbox),
  .field :deep(.el-checkbox) { height: 44px; }
}
.webhook-error {
  margin: 0;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.webhook-status { margin: 0; }
.webhook-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
}
</style>
