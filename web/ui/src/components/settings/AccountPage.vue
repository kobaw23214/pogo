<script setup lang="ts">
import { ref } from "vue";
import { PgButton } from "@/components/base";
import { useInlineForm } from "@/a11y/inlineForm";
import { useI18n } from "vue-i18n";
import PaneHead from "./PaneHead.vue";
import type { AccountSettingsStore } from "./useAccountSettings";

// The account page. It is mode-aware: with no users.json server-side there
// is no password to change, and the page says so instead of showing a form
// that can only fail.
const props = defineProps<{ store: AccountSettingsStore }>();
const { t } = useI18n();
const {
  authMode, meAdmin, accounts, accountsError, authError, accountsReady, loadAccounts,
  pwTarget, pwdCurrent, pwdNext, pwdConfirm, changingPw, beginPwChange, cancelPwChange, changePw,
  createOpen, newName, newKey, newPassword, creatingAccount, createdAccount,
  beginCreate, cancelCreate, generateNewKey, createAccount, copyAccessKey, accountCreatedLabel,
  deletingAccount, removeAccount,
} = props.store;

// The two forms that open in place: focus goes in, Esc is their Cancel, and
// focus goes back to the button that opened them (a11y/inlineForm.ts).
const pwBox = ref<HTMLElement | null>(null);
const createBox = ref<HTMLElement | null>(null);
useInlineForm(() => !!pwTarget.value, () => pwBox.value, cancelPwChange);
useInlineForm(() => createOpen.value, () => createBox.value, cancelCreate);
</script>

<template>
  <section class="pane-page">
    <PaneHead :title="t('settingsDialog.accountSecurity')" :desc="meAdmin ? t('settingsDialog.descAccount') : t('settingsDialog.acctUserDesc')" />
    <p v-if="authError" class="note bad" role="alert">{{ authError }}</p>
    <div v-if="meAdmin" class="sect">
      <div class="sect-title-row">
        <h3>{{ t("settingsDialog.accountsTitle") }}</h3>
        <div class="hint-actions">
          <PgButton size="sm"
            v-if="authMode === 'password'"
            data-testid="account-create"
            :disabled="createOpen"
            @click="beginCreate()"
          >
            {{ t("settingsDialog.acctCreateBtn") }}
          </PgButton>
          <PgButton size="sm" @click="loadAccounts">{{ t("settingsDialog.accountsRefresh") }}</PgButton>
        </div>
      </div>
      <p v-if="accountsError" class="hint rejected">{{ accountsError }}</p>
      <table v-if="accountsReady" class="acct-table">
        <thead>
          <tr>
            <th>{{ t("settingsDialog.acctUser") }}</th>
            <th>{{ t("settingsDialog.acctRole") }}</th>
            <th>{{ t("settingsDialog.acctToken") }}</th>
            <th>{{ t("settingsDialog.acctCreated") }}</th>
            <th>{{ t("settingsDialog.acctActions") }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="a in accounts" :key="a.username">
            <td>{{ a.username }}</td>
            <td>{{ a.admin ? t("settingsDialog.roleAdmin") : t("settingsDialog.roleUser") }}</td>
            <td :data-label="t('settingsDialog.acctToken')">{{ a.has_token ? t("settingsDialog.tokenYes") : t("settingsDialog.tokenNo") }}</td>
            <td :data-label="t('settingsDialog.acctCreated')">{{ accountCreatedLabel(a.created) }}</td>
            <td>
              <PgButton size="sm" @click="beginPwChange(a)">{{ t("settingsDialog.pwdChangeBtn") }}</PgButton>
              <PgButton size="sm" danger
                v-if="!a.admin"
                :disabled="deletingAccount === a.username"
                @click="removeAccount(a)"
              >
                {{ deletingAccount === a.username ? t("settingsDialog.acctDeleting") : t("common.delete") }}
              </PgButton>
            </td>
          </tr>
          <tr v-if="accounts.length === 0">
            <td colspan="5" class="acct-empty">{{ t("settingsDialog.accountsEmpty") }}</td>
          </tr>
        </tbody>
      </table>
      <p class="hint">{{ t("settingsDialog.accountsHint") }}</p>

      <!-- 新建账号：普通用户，带它自己的访问密钥（对方在登录页"访问密钥"一栏输入的就是它），密码可选。 -->
      <div v-if="createOpen" ref="createBox" class="pw-box acct-form" data-testid="account-create-form">
        <div class="sect-title-row">
          <h3>{{ t("settingsDialog.acctCreateBtn") }}</h3>
        </div>
        <div class="prow-line">
          <label class="fld grow">
            <span>{{ t("settingsDialog.acctNewName") }}</span>
            <input
              v-model="newName"
              data-testid="account-create-name"
              autocomplete="off"
              maxlength="64"
              :placeholder="t('settingsDialog.acctNewNameHint')"
            />
          </label>
        </div>
        <div class="prow-line">
          <label class="fld grow">
            <span>{{ t("settingsDialog.acctNewKey") }}</span>
            <input
              v-model="newKey"
              class="acct-key-input"
              data-testid="account-create-key"
              autocomplete="off"
              autocapitalize="off"
              :spellcheck="false"
              maxlength="128"
              :placeholder="t('settingsDialog.acctNewKeyHint')"
            />
          </label>
          <PgButton size="sm" data-testid="account-create-generate" @click="generateNewKey">
            {{ t("settingsDialog.acctKeyGenerate") }}
          </PgButton>
          <PgButton size="sm" :disabled="!newKey" @click="copyAccessKey(newKey)">
            {{ t("settingsDialog.acctKeyCopy") }}
          </PgButton>
        </div>
        <div class="prow-line">
          <label class="fld grow">
            <span>{{ t("settingsDialog.acctNewPassword") }}</span>
            <input
              v-model="newPassword"
              type="password"
              autocomplete="new-password"
              :placeholder="t('settingsDialog.acctNewPasswordHint')"
              @keyup.enter="createAccount"
            />
          </label>
        </div>
        <div class="hint-row">
          <p class="hint">{{ t("settingsDialog.acctCreateHint") }}</p>
          <div class="hint-actions">
            <PgButton size="sm" variant="solid"
              data-testid="account-create-submit"
              :disabled="creatingAccount || !newName.trim() || !newKey.trim()"
              @click="createAccount"
            >
              {{ creatingAccount ? t("settingsDialog.acctCreating") : t("settingsDialog.acctCreateSubmit") }}
            </PgButton>
            <PgButton size="sm" :disabled="creatingAccount" @click="cancelCreate">
              {{ t("settingsDialog.pwdCancel") }}
            </PgButton>
          </div>
        </div>
      </div>

      <!-- 刚建好的账号：访问密钥在这里留一次，好交给对方；清单里只显示"已配置"。 -->
      <div v-if="createdAccount" class="pw-box acct-form" data-testid="account-created">
        <div class="sect-title-row">
          <h3>{{ t("settingsDialog.acctCreatedTitle", { name: createdAccount.username }) }}</h3>
        </div>
        <div class="prow-line">
          <code class="acct-key">{{ createdAccount.key }}</code>
          <PgButton size="sm" @click="copyAccessKey(createdAccount.key)">
            {{ t("settingsDialog.acctKeyCopy") }}
          </PgButton>
        </div>
        <div class="hint-row">
          <p class="hint">{{ t("settingsDialog.acctCreatedHint") }}</p>
          <div class="hint-actions">
            <PgButton size="sm" @click="createdAccount = null">
              {{ t("settingsDialog.acctCreatedDismiss") }}
            </PgButton>
          </div>
        </div>
      </div>

      <!-- 行内改密表单：点哪行的按钮，改哪个账号。 -->
      <div v-if="pwTarget" ref="pwBox" class="pw-box">
        <div class="sect-title-row">
          <h3>{{ t("settingsDialog.pwdChangeFor", { name: pwTarget.username }) }}</h3>
        </div>
        <div v-if="pwTarget.admin" class="prow-line">
          <label class="fld grow">
            <span>{{ t("settingsDialog.pwdCurrent") }}</span>
            <input
              v-model="pwdCurrent"
              type="password"
              autocomplete="current-password"
              :placeholder="t('settingsDialog.pwdCurrentHint')"
            />
          </label>
        </div>
        <div class="prow-line">
          <label class="fld grow">
            <span>{{ t("settingsDialog.pwdNew") }}</span>
            <input
              v-model="pwdNext"
              type="password"
              autocomplete="new-password"
              :placeholder="t('settingsDialog.pwdNewHint')"
            />
          </label>
          <label class="fld grow">
            <span>{{ t("settingsDialog.pwdConfirm") }}</span>
            <input
              v-model="pwdConfirm"
              type="password"
              autocomplete="new-password"
              @keyup.enter="changePw"
            />
          </label>
        </div>
        <div class="hint-row">
          <div class="hint-actions">
            <PgButton size="sm"
              :disabled="changingPw || !pwdNext || !pwdConfirm || pwdNext !== pwdConfirm"
              @click="changePw"
            >
              {{ changingPw ? t("settingsDialog.pwdChanging") : t("settingsDialog.pwdChangeBtn") }}
            </PgButton>
            <PgButton size="sm" :disabled="changingPw" @click="cancelPwChange">
              {{ t("settingsDialog.pwdCancel") }}
            </PgButton>
          </div>
        </div>
        <p class="hint">{{ pwTarget.admin ? t("settingsDialog.pwdAdminHint") : t("settingsDialog.pwdHint") }}</p>
      </div>
    </div>
    <!-- An ordinary account (one an admin created here, say) has nothing
         to manage on this page; with password login off there is no
         account at all, only the token. -->
    <div v-else class="sect">
      <p class="hint">{{ authMode === "password" ? t("settingsDialog.acctUserHint") : t("settingsDialog.pwdModeOff") }}</p>
    </div>
  </section>
</template>

<style lang="scss">
/* The accounts table: monospaced names, quiet borders — a roster, not a grid
   of editable fields (management is editing users.json, by design). */
.sect-title-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;

  h3 {
    margin: 0;
    font-size: 0.8125rem;
    font-weight: 600;
    color: var(--el-text-color-primary);
  }
}

.acct-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--pg-font-aux);

  th,
  td {
    padding: 7px 10px;
    border-bottom: 1px solid var(--el-border-color-lighter);
    text-align: left;
    color: var(--el-text-color-regular);
  }

  th {
    color: var(--el-text-color-secondary);
    font-weight: 500;
  }

  td:first-child {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  }

  /* The actions cell holds change-password and delete side by side. */
  td:last-child .pg-btn + .pg-btn {
    margin-left: 6px;
  }

  .acct-empty {
    text-align: center;
    color: var(--el-text-color-placeholder);
  }
}

/* A phone (ui-details 13): five columns do not fit in 340px — every cell
   wrapped to two lines. Each account is a block instead: the name, then its
   role, key and date on one line (the last two say what they are, since the
   header row is gone), then its two actions. */
@media (max-width: 600px) {
  .acct-table,
  .acct-table tbody {
    display: block;
  }

  .acct-table thead {
    display: none;
  }

  .acct-table tr {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 2px 12px;
    padding: 10px 0;
    border-bottom: 1px solid var(--el-border-color-lighter);
  }

  .acct-table td {
    padding: 0;
    border-bottom: 0;
  }

  .acct-table td:first-child {
    flex: 1 0 100%;
    color: var(--el-text-color-primary);
    font-size: var(--pg-font-ui);
    font-weight: 600;
  }

  .acct-table td[data-label]::before {
    content: attr(data-label) " ";
    color: var(--el-text-color-secondary);
  }

  .acct-table td:last-child {
    flex: 1 0 100%;
    margin-top: 8px;
  }

  .acct-table .acct-empty {
    flex: 1 0 100%;
    font-weight: 400;
  }
}

.hint.rejected {
  color: var(--pg-danger-text);
}

/* The per-account change form: a quiet inset so it reads as attached to the
   row that opened it, not a second section. */
.pw-box {
  margin-top: 14px;
  padding: 14px 16px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-lighter);
}

/* The new-account form and the key it hands over: rows with air between
   them, the key in monospace so 1/l and 0/O never blur. */
.acct-form {
  display: flex;
  flex-direction: column;
  gap: 10px;

  .sect-title-row {
    margin-bottom: 0;
  }

}

.acct-key-input,
.acct-key {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
}

.acct-key {
  flex: 1 1 auto;
  min-width: 0;
  padding: 5px 8px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-blank);
  color: var(--el-text-color-primary);
  font-size: 0.75rem;
  overflow-wrap: anywhere;
  user-select: all;
}
</style>
