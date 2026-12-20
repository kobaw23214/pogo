import { ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import { generateAccessKey, validAccessKey } from "@/agent/accessKey";
import { toast } from "@/components/base";
import { confirmAction } from "@/components/base/confirm";

/** The state of the account page: who the viewer is, the accounts table an
 *  operator sees, and the three small forms under it (change a password,
 *  create an account, the key of the account just created). */
export function useAccountSettings() {
  const { t } = useI18n();

  // ── 账户 / Account ───────────────────────────────────────────────────────────
  // The pane is mode-aware: with no users.json server-side there is no password
  // to change, and the pane says so instead of showing a form that can only 404.
  const authMode = ref<"token" | "password">("token");
  // The account whose password the inline form is editing (null = form closed).
  // Changing an admin-row account asks for that account's current credential
  // (old password or the deployment token); ordinary rows need nothing else —
  // the viewer is already the operator.
  const pwTarget = ref<{ username: string; admin: boolean } | null>(null);
  const pwdCurrent = ref("");
  const pwdNext = ref("");
  const pwdConfirm = ref("");
  const changingPw = ref(false);

  function beginPwChange(a: { username: string; admin?: boolean }) {
    cancelCreate();
    pwTarget.value = { username: a.username, admin: !!a.admin };
    pwdCurrent.value = "";
    pwdNext.value = "";
    pwdConfirm.value = "";
  }

  function cancelPwChange() {
    pwTarget.value = null;
    pwdCurrent.value = pwdNext.value = pwdConfirm.value = "";
  }
  // The viewer's operator bit and, when they hold it, the accounts table:
  // names, roles, token presence — the values themselves stay server-side.
  const meAdmin = ref(false);
  const accounts = ref<{ username: string; created?: string; admin?: boolean; has_token: boolean }[]>([]);
  const accountsError = ref("");
  const authReady = ref(false);
  const authLoading = ref(false);
  const authError = ref("");
  const accountsReady = ref(false);
  const accountsLoading = ref(false);
  let authRequest = 0;
  let accountsRequest = 0;

  async function loadAuthMode(includeAccounts = true) {
    const request = ++authRequest;
    authLoading.value = true;
    authError.value = "";
    try {
      const st = await api.authStatus();
      if (request !== authRequest) return;
      // A pending permission check must not present the non-admin empty state.
      if (st.mode === "token" || st.mode === "password") authMode.value = st.mode;
      meAdmin.value = st.admin;
      authReady.value = true;
      if (st.admin && includeAccounts) await loadAccounts();
    } catch (err) {
      if (request === authRequest) authError.value = err instanceof Error ? err.message : String(err);
    } finally {
      if (request === authRequest) authLoading.value = false;
    }
  }

  async function loadAccounts() {
    const request = ++accountsRequest;
    accountsLoading.value = true;
    accountsError.value = "";
    try {
      const result = await api.accounts();
      if (request !== accountsRequest) return;
      accounts.value = result.accounts;
      accountsReady.value = true;
    } catch (err) {
      if (request === accountsRequest) accountsError.value = err instanceof Error ? err.message : String(err);
    } finally {
      if (request === accountsRequest) accountsLoading.value = false;
    }
  }

  async function changePw() {
    if (!pwTarget.value) return;
    if (pwTarget.value.admin && !pwdCurrent.value) {
      toast(t("settingsDialog.pwdNeedCurrent"), { tone: "error" });
      return;
    }
    if (pwdNext.value !== pwdConfirm.value) {
      toast(t("settingsDialog.pwdMismatch"), { tone: "error" });
      return;
    }
    if ([...pwdNext.value].length < 8) {
      toast(t("settingsDialog.pwdTooShort"), { tone: "error" });
      return;
    }
    changingPw.value = true;
    try {
      await api.changePassword({
        username: pwTarget.value.username,
        current: pwdCurrent.value,
        next: pwdNext.value,
      });
      toast(t("settingsDialog.pwdChanged"), { tone: "success" });
      cancelPwChange();
    } catch (err) {
      const status = (err as { status?: number }).status;
      if (status === 401) toast(t("settingsDialog.pwdWrongCurrent"), { tone: "error" });
      else if (status === 403) toast(t("settingsDialog.pwdNoGrant"), { tone: "error" });
      else if (status === 429) toast(t("settingsDialog.pwdLocked"), { tone: "error" });
      else toast(err instanceof Error ? err.message : String(err), { tone: "error" });
    } finally {
      changingPw.value = false;
    }
  }

  // The panel's "new account" form: an ordinary user with its own access key,
  // the key that person types into the sign-in page's access-key tab, and an
  // optional password. After creating, the key stays on screen once (with a
  // copy button) so it can be handed over; the list only ever shows that a key
  // is set, and the server never returns it.
  const createOpen = ref(false);
  const newName = ref("");
  const newKey = ref("");
  const newPassword = ref("");
  const creatingAccount = ref(false);
  const createdAccount = ref<{ username: string; key: string } | null>(null);

  function beginCreate() {
    cancelPwChange();
    createdAccount.value = null;
    newName.value = newKey.value = newPassword.value = "";
    createOpen.value = true;
  }

  function cancelCreate() {
    createOpen.value = false;
    newName.value = newKey.value = newPassword.value = "";
  }

  function generateNewKey() {
    newKey.value = generateAccessKey();
  }

  async function createAccount() {
    const username = newName.value.trim();
    const key = newKey.value.trim();
    if (!username) {
      toast(t("settingsDialog.acctNeedName"), { tone: "error" });
      return;
    }
    if (!validAccessKey(key)) {
      toast(t("settingsDialog.acctBadKey"), { tone: "error" });
      return;
    }
    const length = [...newPassword.value].length;
    if (newPassword.value && (length < 8 || length > 128)) {
      toast(t("settingsDialog.acctBadPassword"), { tone: "error" });
      return;
    }
    creatingAccount.value = true;
    try {
      await api.createAccount({ username, access_key: key, ...(newPassword.value ? { password: newPassword.value } : {}) });
      cancelCreate();
      createdAccount.value = { username, key };
      toast(t("settingsDialog.acctCreateDone", { name: username }), { tone: "success" });
      await loadAccounts();
    } catch (err) {
      const known: Record<string, string> = {
        username_taken: "settingsDialog.acctNameTaken",
        access_key_taken: "settingsDialog.acctKeyTaken",
        invalid_username: "settingsDialog.acctBadName",
        invalid_access_key: "settingsDialog.acctBadKey",
        invalid_password: "settingsDialog.acctBadPassword",
      };
      const code = (err as { code?: string }).code;
      toast(code && known[code] ? t(known[code]) : err instanceof Error ? err.message : String(err), { tone: "error" });
    } finally {
      creatingAccount.value = false;
    }
  }

  // The Clipboard API first; pages served over plain http on a LAN address do
  // not get it, so a selected hidden textarea and the copy command cover them.
  async function writeClipboard(text: string): Promise<boolean> {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      const area = document.createElement("textarea");
      area.value = text;
      area.setAttribute("readonly", "");
      area.style.position = "fixed";
      area.style.opacity = "0";
      document.body.appendChild(area);
      area.select();
      try {
        return document.execCommand("copy");
      } catch {
        return false;
      } finally {
        area.remove();
      }
    }
  }

  async function copyAccessKey(key: string) {
    if (await writeClipboard(key)) toast(t("settingsDialog.acctKeyCopied"), { tone: "success" });
    else toast(t("settingsDialog.acctKeyCopyFailed"), { tone: "error" });
  }

  // users.json keeps an RFC 3339 instant for rows made here (and a bare date
  // for hand-written ones): show the instant in local time, a date as written.
  function accountCreatedLabel(value?: string): string {
    if (!value) return "—";
    if (/^\d{4}-\d{2}-\d{2}$/.test(value)) return value;
    const when = new Date(value);
    if (Number.isNaN(when.getTime())) return value;
    const pad = (n: number) => String(n).padStart(2, "0");
    return `${when.getFullYear()}-${pad(when.getMonth() + 1)}-${pad(when.getDate())} ${pad(when.getHours())}:${pad(when.getMinutes())}`;
  }

  // The handed-over key stays while the account sheet is open; leaving the
  // sheet closes it and any half-filled form, as the hint promises.
  function leaveSheet() {
    createdAccount.value = null;
    cancelCreate();
  }

  // The account row's delete action: confirm, then the admin-only endpoint
  // removes the users.json row. Admin rows never offer the button, and the
  // server refuses them again — the check here is UX, not the boundary.
  const deletingAccount = ref("");

  async function removeAccount(a: { username: string; admin?: boolean }) {
    if (a.admin || deletingAccount.value) return;
    const sure = await confirmAction({
      title: t("settingsDialog.acctDeleteTitle", { name: a.username }),
      body: t("settingsDialog.acctDeleteBody"),
      confirm: t("common.delete"),
      cancel: t("common.cancel"),
      danger: true,
    });
    if (!sure) return;
    deletingAccount.value = a.username;
    try {
      await api.deleteAccount(a.username);
      if (pwTarget.value?.username === a.username) cancelPwChange();
      if (createdAccount.value?.username === a.username) createdAccount.value = null;
      toast(t("settingsDialog.acctDeleted"), { tone: "success" });
      await loadAccounts();
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err), { tone: "error" });
    } finally {
      deletingAccount.value = "";
    }
  }

  return {
    authMode, meAdmin, accounts, accountsError, authReady, authLoading, authError, accountsReady, accountsLoading,
    loadAuthMode, loadAccounts,
    pwTarget, pwdCurrent, pwdNext, pwdConfirm, changingPw, beginPwChange, cancelPwChange, changePw,
    createOpen, newName, newKey, newPassword, creatingAccount, createdAccount,
    beginCreate, cancelCreate, generateNewKey, createAccount, copyAccessKey, accountCreatedLabel,
    deletingAccount, removeAccount, leaveSheet,
  };
}

export type AccountSettingsStore = ReturnType<typeof useAccountSettings>;
