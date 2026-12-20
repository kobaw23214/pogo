<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import SignInField from "./SignInField.vue";
import SignInNote from "./SignInNote.vue";
import { PgButton, PgSegmented } from "@/components/base";
import { api, setToken, token, tokenFromLink, wasSignedIn } from "@/api/client";
import { cleanKey, refusedKeyProblem, signInProblem, type SignInProblem } from "@/agent/signIn";

// The door of the workbench (ui-details 43), sibling of the cannot-connect
// screen (Unreachable.vue): the page stays mounted behind it.
//
// It has two looks, for two moments.
//
//   Arriving — no key, or one the server refused before anything was shown.
//   A card that asks for one thing, says where it comes from, and after a
//   refusal says why and what next.
//
//   Halfway through — the page was working and the server stopped taking its
//   sign-in. A dialog over the page, in place: the new key brings the same
//   page back, and what had not been sent is still in the composer (it keeps
//   its own drafts across the reload this ends in).
//
// Two keys fit the lock. The access key always does — a deployment has one at
// the least, and an account's own key enters that account. Where accounts
// exist, the account and its password are one switch away; that sign-in is a
// cookie the server sets.
const props = defineProps<{
  /** The server refused what the page presented. */
  rejected?: boolean;
  /** Accounts exist: the password form is offered beside the key. */
  password?: boolean;
  /** A published Agent's page: a visitor signs in to talk to it. */
  published?: boolean;
}>();
const { t } = useI18n();
const say = (problem: SignInProblem) => t(problem.key, problem.params ?? {});

// Fixed for the life of this gate: it is mounted for one refusal.
const again = !!props.rejected && wasSignedIn();
const mode = ref<"token" | "password">(again && !token && props.password ? "password" : "token");
const modes = computed(() => [
  { value: "token" as const, label: t("signIn.byKey") },
  { value: "password" as const, label: t("signIn.byAccount") },
]);

const key = ref("");
const username = ref("");
const passphrase = ref("");
const busy = ref(false);
// A key the page arrived with and the server would not take: the card opens
// on which key that was. Halfway through, the dialog's own text says it.
const problem = ref(props.rejected && token && !again ? say(refusedKeyProblem(tokenFromLink)) : "");

type Field = InstanceType<typeof SignInField>;
const dialog = ref<HTMLDialogElement | null>(null);
const keyField = ref<Field | null>(null);
const accountField = ref<Field | null>(null);
const passwordField = ref<Field | null>(null);

const title = computed(() => {
  if (again) return t(mode.value === "token" ? "signIn.againTitle" : "signIn.againAccountTitle");
  return t(props.published ? "settingsCoverage.publishedTitle" : "signIn.title");
});
const lead = computed(() => {
  if (again) return t(mode.value === "token" ? "signIn.againBody" : "signIn.againAccountBody");
  if (props.published) return t("settingsCoverage.publishedSubtitle");
  return t(mode.value === "token" ? "signIn.keyLead" : "signIn.accountLead");
});
const noteId = computed(() => (problem.value ? "token-gate-problem" : again ? undefined : "token-gate-source"));

function focusEntry() {
  if (mode.value === "token") keyField.value?.focus();
  else if (!username.value.trim()) accountField.value?.focus();
  else passwordField.value?.focus();
}

function clearProblem() {
  problem.value = "";
}

function onMode() {
  clearProblem();
  void nextTick(focusEntry);
}

async function refuse(reason: string) {
  problem.value = reason;
  busy.value = false;
  // What was typed stays; the cursor goes back to it.
  await nextTick();
  focusEntry();
}

async function submit() {
  if (busy.value) return;
  if (mode.value === "token") {
    const typed = cleanKey(key.value);
    if (!typed) return refuse(t("signIn.keyMissing"));
    busy.value = true;
    problem.value = "";
    try {
      // Checked before it is stored: a wrong key saved blind reloads into
      // this same gate with nothing said.
      await api.verifyAccessKey(typed);
    } catch (error) {
      return refuse(say(signInProblem(error, "token")));
    }
    setToken(typed);
    window.location.reload();
    return;
  }
  if (!username.value.trim() || !passphrase.value) return refuse(t("signIn.accountMissing"));
  busy.value = true;
  problem.value = "";
  try {
    await api.login(username.value.trim(), passphrase.value);
  } catch (error) {
    return refuse(say(signInProblem(error, "password")));
  }
  window.location.reload();
}

/** Leave instead of signing in again: the gate a stranger would meet. */
async function signOut() {
  if (busy.value) return;
  busy.value = true;
  try {
    await api.logout();
  } catch {
    // The cookie is best-effort; the stored key goes either way.
  }
  setToken("");
  window.location.reload();
}

// A modal dialog: the page behind cannot be tabbed into or clicked, and there
// is no way past the gate but through it — Esc does not close it.
onMounted(() => {
  if (dialog.value && !dialog.value.open) dialog.value.showModal();
  void nextTick(focusEntry);
});
onBeforeUnmount(() => {
  dialog.value?.close();
});
</script>

<template>
  <dialog ref="dialog" class="gate" :class="{ 'is-again': again }" aria-labelledby="token-gate-title" :aria-describedby="again ? 'token-gate-lead' : undefined" @cancel.prevent>
    <form class="card" novalidate :aria-busy="busy" @submit.prevent="submit">
      <h1 id="token-gate-title">{{ title }}</h1>
      <p id="token-gate-lead" class="lead">{{ lead }}</p>

      <PgSegmented v-if="password" v-model="mode" class="modes" :options="modes" :label="t('signIn.methods')" @update:model-value="onMode" />

      <div class="fields">
        <SignInField
          v-if="mode === 'token'"
          id="token-gate-key"
          ref="keyField"
          v-model="key"
          kind="key"
          :bare="again"
          :invalid="!!problem"
          :disabled="busy"
          :describedby="noteId"
          @update:model-value="clearProblem"
        />
        <template v-else>
          <SignInField id="token-gate-account" ref="accountField" v-model="username" kind="account" :invalid="!!problem" :disabled="busy" :describedby="noteId" @update:model-value="clearProblem" />
          <SignInField id="token-gate-password" ref="passwordField" v-model="passphrase" kind="password" :invalid="!!problem" :disabled="busy" :describedby="noteId" @update:model-value="clearProblem" />
        </template>
      </div>

      <!-- Arriving: where the key comes from, or why it was refused. Halfway
           through, the dialog's text has already said where things stand, so
           only a refusal is written here. -->
      <SignInNote :kind="mode === 'token' ? 'key' : 'account'" :problem="problem" source-id="token-gate-source" problem-id="token-gate-problem" :quiet="again" />

      <div v-if="again" class="actions">
        <PgButton class="act" :disabled="busy" @click="signOut">{{ t("signIn.signOut") }}</PgButton>
        <PgButton class="act" variant="solid" type="submit" :loading="busy">{{ busy ? t("signIn.checking") : t("signIn.continue") }}</PgButton>
      </div>
      <PgButton v-else class="enter" variant="solid" type="submit" block :loading="busy">{{ busy ? t("signIn.entering") : t("signIn.enter") }}</PgButton>
    </form>
  </dialog>
</template>

<style scoped lang="scss">
/* The dialog is the veil; the card sits in it. The veil is not ::backdrop,
   which older browsers do not hand the skin's variables to. */
.gate {
  position: fixed;
  inset: 0;
  width: 100vw;
  max-width: none;
  height: 100dvh;
  max-height: none;
  margin: 0;
  padding: 16px;
  border: 0;
  overflow: auto;
  background: color-mix(in srgb, var(--el-bg-color-page) 92%, transparent);
  backdrop-filter: blur(8px);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);

  &[open] {
    display: grid;
    place-items: center;
    animation: gate-veil var(--pg-dur-mid) var(--pg-ease);
  }

  &::backdrop {
    background: transparent;
  }

  /* Over a page that was working: the page stays readable behind the mask. */
  &.is-again {
    background: var(--el-mask-color);
    backdrop-filter: none;
  }
}

.card {
  display: flex;
  flex-direction: column;
  width: min(360px, 100%);
  padding: 24px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color);
  box-shadow: var(--el-box-shadow-light);
  animation: gate-card var(--pg-dur-mid) var(--pg-ease);
}

.is-again .card {
  width: min(420px, 100%);
  padding: 20px;
  box-shadow: var(--el-box-shadow-dark);
}

@keyframes gate-veil {
  from {
    opacity: 0;
  }
}

@keyframes gate-card {
  from {
    opacity: 0;
    transform: translateY(8px) scale(0.98);
  }
}

h1 {
  margin: 0;
  font-size: var(--pg-font-title);
  font-weight: 600;
  line-height: var(--pg-line-title);
}

.lead {
  margin: 4px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.is-again h1 {
  font-size: var(--pg-font-body);
  line-height: 1.5rem;
}

.is-again .lead {
  margin-top: 8px;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

.modes {
  align-self: flex-start;
  margin-top: 16px;
}

.fields {
  display: flex;
  flex-direction: column;
  gap: 14px;
  margin-top: 20px;
}

.is-again .fields {
  margin-top: 16px;
}

/* The form's size: the button is as tall as the field it stands under. */
.pg-btn.enter {
  height: 36px;
  margin-top: 16px;
}

/* Checking: dimmed, and its label says what is happening. */
.pg-btn.enter.is-loading {
  border-color: var(--el-text-color-placeholder);
  background: var(--el-text-color-placeholder);
}

.actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 14px;
}

/* A phone: targets are 44 high, and two buttons that would crowd one row
   stack, the one that goes on at the top. */
@media (max-width: 600px) {
  .card,
  .is-again .card {
    padding: 20px;
  }

  .pg-btn.enter {
    height: 46px;
    font-size: var(--pg-font-body);
  }

  .actions {
    flex-direction: column-reverse;

    .pg-btn.act {
      width: 100%;
      height: 44px;
    }
  }
}
</style>
