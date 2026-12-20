<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { notifyPermission, notifyPrefs, setNotifications, setNotifyKind, syncNotifyPermission, type NotifyKind } from "@/agent/notifications";
import { addToHomeByHand, appInstalled, canInstall, installApp } from "@/agent/appInstall";
import NotifyWebhookSettings from "./NotifyWebhookSettings.vue";

/**
 * The 通知 group of the preferences (ui-details 42): one switch for system
 * notifications, then which things they are for. The assistant mode and an
 * ordinary conversation share it.
 *
 * Turning the switch on asks the browser for permission then and there — the
 * one moment the user is asking for it. When the browser has said no, the
 * switch is off and greyed, and the group says where to change that, with a
 * retry for when they have.
 */
const { t } = useI18n();
/** Inside something that already frames and names it (a dialog): no card, no title of its own. */
defineProps<{ bare?: boolean }>();
/** The page can hold this twice (the settings page and the account menu's dialog). */
const uid = useId();

/** What a notification can be for, in the board's order. The last is off until it is ticked. */
const KINDS: { kind: NotifyKind; label: string; hint?: string }[] = [
  { kind: "waiting", label: "notify.kindWaiting" },
  { kind: "finished", label: "notify.kindFinished", hint: "notify.kindFinishedHint" },
  { kind: "mention", label: "notify.kindMention" },
  { kind: "task", label: "notify.kindTask" },
];

const denied = computed(() => notifyPermission.value === "denied");
const unsupported = computed(() => notifyPermission.value === "unsupported");
const on = computed(() => notifyPrefs.value.on && notifyPermission.value === "granted");

function toggle(next: string | number | boolean) { void setNotifications(next === true); }

/**
 * "装到主屏幕" (parity list #2): where the browser hands its install offer to
 * the page, a button; on iPhone and iPad Safari, which has none, where the
 * share sheet's way is — there a page gets system notifications only once it
 * is opened from the home screen. Nothing when it is installed already, or
 * when the browser offers no way in.
 */
const byHand = ref(false);
const installShown = computed(() => !appInstalled.value && (canInstall.value || byHand.value));
// The browser's setting can change while this page is open.
const resync = () => syncNotifyPermission();
onMounted(() => { resync(); byHand.value = addToHomeByHand(); window.addEventListener("focus", resync); });
onBeforeUnmount(() => window.removeEventListener("focus", resync));
</script>

<template>
  <section class="notify" :class="{ 'is-bare': bare }" :aria-label="t('notify.settingsTitle')" data-testid="notification-settings">
    <h2 v-if="!bare">{{ t("notify.settingsTitle") }}</h2>
    <div class="master">
      <div class="master-text">
        <span class="label" aria-hidden="true">{{ t("notify.system") }}</span>
        <span v-if="denied" class="sub is-warning">{{ t("notify.denied") }}</span>
        <span v-else-if="unsupported" class="sub">{{ t("notify.unsupported") }}</span>
        <span v-else class="sub">{{ t("notify.systemHint") }}</span>
      </div>
      <!-- The name goes on the switch's own input (ariaLabel); an aria-labelledby would land on its wrapper. -->
      <el-switch :model-value="on" :disabled="denied || unsupported" :aria-label="t('notify.system')" data-testid="notify-master" @change="toggle" />
    </div>
    <div v-if="denied" class="denied" role="note">
      <p>{{ t("notify.deniedHow") }}</p>
      <PgButton size="sm" class="denied-retry" @click="resync">{{ t("notify.retry") }}</PgButton>
    </div>
    <hr class="rule" />
    <fieldset class="kinds" :disabled="!on">
      <legend class="sr-only">{{ t("notify.kindsLabel") }}</legend>
      <div v-for="item in KINDS" :key="item.kind" class="kind">
        <el-checkbox :model-value="notifyPrefs.kinds[item.kind]" :disabled="!on" :data-testid="`notify-kind-${item.kind}`" @change="(value: string | number | boolean) => setNotifyKind(item.kind, value === true)">{{ t(item.label) }}</el-checkbox>
        <span v-if="item.hint" class="hint">{{ t(item.hint) }}</span>
      </div>
    </fieldset>
    <!-- While no page would say it: the account's group bot (parity list #2). -->
    <NotifyWebhookSettings />
    <template v-if="installShown">
      <hr class="rule" />
      <div class="master install" data-testid="notify-install">
        <div class="master-text">
          <span :id="`${uid}-install-title`" class="label">{{ t("notify.installTitle") }}</span>
          <span :id="`${uid}-install-hint`" class="sub">{{ canInstall ? t("notify.installHint") : t("notify.installByHand") }}</span>
        </div>
        <!-- "安装" alone does not say what: the row's name and sentence go with it. -->
        <PgButton v-if="canInstall" size="sm" :aria-describedby="`${uid}-install-title ${uid}-install-hint`" data-testid="notify-install-button" @click="installApp">{{ t("notify.install") }}</PgButton>
      </div>
    </template>
  </section>
</template>

<style scoped>
/* Board 42: a card of its own, the title, the one switch with what it does
   under its name, a hairline, then what the notifications are for. */
.notify {
  display: flex;
  flex-direction: column;
  max-width: 560px;
  padding: 20px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}
.notify.is-bare {
  max-width: none;
  padding: 0;
  border: 0;
  border-radius: 0;
}
.notify.is-bare .master { margin-top: 0; }
h2 {
  margin: 0;
  font-size: var(--pg-font-body);
  font-weight: 600;
  line-height: 1.5rem;
}
.master {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 44px;
  margin-top: 12px;
}
.master-text {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.label { font-weight: 500; }
/* The way onto the home screen: the switch's row, with a button in the switch's place. */
.install { margin-top: 8px; }
.install :deep(.pg-btn) { flex: none; }
.sub {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.sub.is-warning { color: var(--pg-warning-text); }
/* The browser has said no: where to change that, and a way to look again. */
.denied {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  margin-top: 8px;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.denied p { margin: 0; }
.denied-retry {
  border-color: var(--el-color-warning-light-5);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
}
.rule {
  height: 1px;
  margin: 8px 0 0;
  border: 0;
  background: var(--el-border-color-extra-light);
}
.kinds {
  display: flex;
  flex-direction: column;
  margin: 8px 0 0;
  padding: 0;
  border: 0;
}
.kinds:disabled { opacity: 0.6; }
.kind {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
}
/* The box, eight, the words — the board's row; the checkbox's own margin is not part of it. */
.kind :deep(.el-checkbox) { height: 32px; margin-right: 0; }
/* A phone: each row is a thumb's height to tick. */
@media (max-width: 600px) {
  .kind { min-height: 44px; }
  .kind :deep(.el-checkbox) { height: 44px; }
}
.hint {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}
</style>
