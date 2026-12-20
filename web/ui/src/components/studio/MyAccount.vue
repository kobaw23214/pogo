<script setup lang="ts">
// "My account" (walkthrough #5): what an ordinary account can change about
// itself — its password, with the current one; its picture; the interface's
// language and skin. An administrator does these in "Account and security"
// and "Settings", which stay as they are.
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton, toast } from "@/components/base";
import MemberAvatar from "@/components/MemberAvatar.vue";
import AvatarDialog from "@/components/AvatarDialog.vue";
import StudioPreferences from "@/components/studio/StudioPreferences.vue";
import { api } from "@/api/client";

const props = defineProps<{ accountName: string }>();
const { t } = useI18n();

const avatarOpen = ref(false);
const current = ref("");
const next = ref("");
const confirm = ref("");
const saving = ref(false);
const ready = computed(() => !!current.value && !!next.value && !!confirm.value && !saving.value);

async function changePassword() {
  if (!ready.value) return;
  if (next.value !== confirm.value) { toast(t("settingsDialog.pwdMismatch"), { tone: "error" }); return; }
  if ([...next.value].length < 8) { toast(t("settingsDialog.pwdTooShort"), { tone: "error" }); return; }
  saving.value = true;
  try {
    // One's own account: the server takes the session's user when no name is given.
    await api.changePassword({ current: current.value, next: next.value });
    current.value = next.value = confirm.value = "";
    toast(t("myAccount.changed"), { tone: "success" });
  } catch (err) {
    const status = (err as { status?: number }).status;
    if (status === 401) toast(t("myAccount.wrongCurrent"), { tone: "error" });
    else if (status === 429) toast(t("settingsDialog.pwdLocked"), { tone: "error" });
    else toast(err instanceof Error ? err.message : String(err), { tone: "error" });
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <div class="me">
    <section class="me-band" :aria-label="t('myAccount.avatar')">
      <h2 class="me-title">{{ t("myAccount.avatar") }}</h2>
      <div class="me-avatar">
        <span class="me-face" aria-hidden="true"><MemberAvatar :name="props.accountName" /></span>
        <span class="me-name">{{ props.accountName }}</span>
        <PgButton @click="avatarOpen = true">{{ t("myAccount.avatarChange") }}</PgButton>
      </div>
    </section>

    <form class="me-band" :aria-label="t('myAccount.password')" @submit.prevent="changePassword">
      <h2 class="me-title">{{ t("myAccount.password") }}</h2>
      <!-- A hidden name field lets a password manager know whose password this is. -->
      <input class="me-hidden" type="text" autocomplete="username" :value="props.accountName" readonly tabindex="-1" aria-hidden="true" />
      <label class="me-field">
        <span class="me-label">{{ t("myAccount.current") }}</span>
        <input v-model="current" class="me-input" type="password" autocomplete="current-password" data-testid="me-current-password" />
      </label>
      <label class="me-field">
        <span class="me-label">{{ t("settingsDialog.pwdNew") }}</span>
        <input v-model="next" class="me-input" type="password" autocomplete="new-password" data-testid="me-new-password" />
        <span class="me-hint">{{ t("settingsDialog.pwdNewHint") }}</span>
      </label>
      <label class="me-field">
        <span class="me-label">{{ t("settingsDialog.pwdConfirm") }}</span>
        <input v-model="confirm" class="me-input" type="password" autocomplete="new-password" data-testid="me-confirm-password" />
      </label>
      <div class="me-actions">
        <PgButton variant="solid" type="submit" :loading="saving" :disabled="!ready" data-testid="me-change-password">
          {{ saving ? t("settingsDialog.pwdChanging") : t("settingsDialog.pwdChangeBtn") }}
        </PgButton>
      </div>
    </form>

    <!-- The settings page's own block: skin, language and notifications, unchanged. -->
    <StudioPreferences />

    <AvatarDialog v-model="avatarOpen" :name="props.accountName" />
  </div>
</template>

<style scoped>
/* The settings page's layout (StudioPreferences): full-width bands, 22/24 inside, a hairline under each. */
.me { display: flex; flex-direction: column; }
.me-band { padding: 22px 24px; border-bottom: 1px solid var(--el-border-color-lighter); background: var(--el-bg-color); }
.me-title { margin: 0 0 12px; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.me-avatar { display: flex; align-items: center; gap: 12px; max-width: 480px; }
.me-face {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 40px;
  height: 40px;
  overflow: hidden;
  border-radius: var(--pg-radius-full);
  background: var(--pg-chrome-active);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-ui);
  font-weight: 600;
}
.me-name { flex: 1; min-width: 0; overflow: hidden; font-weight: 500; text-overflow: ellipsis; white-space: nowrap; }
.me-field { display: flex; flex-direction: column; gap: 6px; max-width: 360px; margin-bottom: 14px; }
.me-label { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 500; }
.me-hint { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.me-input {
  height: 36px;
  padding: 0 12px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.me-input:hover { border-color: var(--el-text-color-secondary); }
.me-input:focus { border-color: var(--el-text-color-primary); outline: 0; }
.me-hidden { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); border: 0; padding: 0; }
.me-actions { display: flex; justify-content: flex-start; }
@media (max-width: 720px) {
  .me-band { padding: 18px 14px; }
}
</style>
