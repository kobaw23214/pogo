<script setup lang="ts">
import { useI18n } from "vue-i18n";
const { t: tr } = useI18n();
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import Logo from "@/components/Logo.vue";
import SignInField from "@/components/SignInField.vue";
import SignInNote from "@/components/SignInNote.vue";
import { PgButton } from "@/components/base";
import { THEMES } from "@/theme";
import StudioLanding from "./StudioLanding.vue";

// Presentation only: StudioShell remains the owner of both authentication paths.
//
// The dialog is the landing page's own design — its paper, its serif title,
// the drawing on the left — and only the form in it is the app's (ui-details
// 43): the field of board 27, one line under it that says where the key comes
// from and, after a refusal, why and what next, and the button.
const props = defineProps<{
  passwordEnabled: boolean;
  busy: boolean;
  /** Why the last attempt was refused, as a sentence. Shown under the field. */
  error: string;
  /** Start on the access key: the page arrived with one, and it was refused. */
  preferKey?: boolean;
}>();
const emit = defineEmits<{
  submit: [payload: { mode: "password" | "token"; username: string; password: string; accessKey: string }];
  "clear-error": [];
}>();
type Field = InstanceType<typeof SignInField>;
const dialog = ref<HTMLDialogElement | null>(null);
const accountField = ref<Field | null>(null);
const passwordField = ref<Field | null>(null);
const keyField = ref<Field | null>(null);
const loginOpen = ref(false);
const authMode = ref<"password" | "token">("password");
const username = ref("");
const password = ref("");
const accessKey = ref("");
const validationError = ref("");
let opener: HTMLElement | null = null;
let disposed = false;

// The landing page is always light, whatever skin the workspace wears, so the
// form's tokens are pinned to Paper for everything inside the dialog.
const paper = THEMES.find((theme) => theme.id === "paper")!.tokens;

const problem = computed(() => props.error || validationError.value);
const noteId = computed(() => (problem.value ? "studio-login-problem" : "studio-login-source"));

function focusEntry() {
  if (authMode.value === "password") accountField.value?.focus();
  else keyField.value?.focus();
}

/** Where a refusal puts the cursor: on what was most likely mistyped. */
function focusRefused() {
  if (authMode.value === "token") keyField.value?.focus();
  else if (!username.value.trim()) accountField.value?.focus();
  else passwordField.value?.focus();
}

async function openLogin(trigger?: HTMLElement) {
  if (trigger) opener = trigger;
  if (disposed) return;
  loginOpen.value = true;
  await nextTick();
  if (disposed || !dialog.value) return;
  if (!dialog.value.open) dialog.value.showModal();
  focusEntry();
}

function requestClose() {
  if (!props.busy) dialog.value?.close();
}

function onCancel(event: Event) {
  if (props.busy) event.preventDefault();
}

function conceal() {
  passwordField.value?.conceal();
  keyField.value?.conceal();
}

function onClose() {
  if (disposed) return;
  loginOpen.value = false;
  conceal();
  password.value = "";
  accessKey.value = "";
  validationError.value = "";
  emit("clear-error");
  if (opener?.isConnected) opener.focus({ preventScroll: true });
}

function onBackdrop(event: MouseEvent) {
  if (event.target !== dialog.value || props.busy) return;
  const rect = dialog.value?.getBoundingClientRect();
  if (rect && (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom)) requestClose();
}

function clearError() {
  if (!validationError.value && !props.error) return;
  validationError.value = "";
  emit("clear-error");
}

function switchMode(mode: "password" | "token") {
  if (props.busy || (mode === "password" && !props.passwordEnabled)) return;
  authMode.value = mode;
  conceal();
  clearError();
  void nextTick(focusEntry);
}

function onSubmit() {
  if (props.busy) return;
  clearError();
  // What is missing is said in the form's own line, in its own words; the
  // browser's bubble would say it in another voice and another language.
  if (authMode.value === "password" && (!username.value.trim() || !password.value)) {
    validationError.value = tr("signIn.accountMissing");
    focusRefused();
    return;
  }
  if (authMode.value === "token" && !accessKey.value.trim()) {
    validationError.value = tr("signIn.keyMissing");
    focusRefused();
    return;
  }
  emit("submit", { mode: authMode.value, username: username.value, password: password.value, accessKey: accessKey.value });
}

watch(() => [props.passwordEnabled, props.preferKey] as const, ([enabled, preferKey]) => {
  authMode.value = enabled && !preferKey ? "password" : "token";
  conceal();
}, { immediate: true });

// A refusal opens the dialog if it is not open — a link's key refused before
// anything was typed — and leaves what was typed where it is, with the cursor
// back in the field. It waits for the check to end: a field that is still off
// cannot take the cursor.
watch(() => [props.error, props.busy] as const, async ([message, busy]) => {
  if (!message || busy) return;
  if (!loginOpen.value) await openLogin();
  await nextTick();
  if (!disposed) focusRefused();
}, { immediate: true });

// Someone who arrives here was given a link to a workspace: they came to sign
// in, not to read about Pogo. The card is open from the start, the
// introduction behind it and in its own left half; closing the card shows the
// page, and "进入工作空间" opens it again.
onMounted(() => {
  if (!loginOpen.value && window.location.hash !== "#overview") void openLogin();
});

/** "About Pogo" under the card (walkthrough #13): the card closes and the introduction is the page. */
function learnMore() {
  requestClose();
}

onBeforeUnmount(() => {
  disposed = true;
  dialog.value?.close();
});
</script>

<template>
  <div class="studio-login">
    <StudioLanding :login-open="loginOpen" @login="openLogin" />
    <dialog ref="dialog" class="login-dialog" :style="paper" aria-labelledby="studio-login-title" @cancel="onCancel" @close="onClose" @click="onBackdrop">
      <button class="dialog-close" type="button" :aria-label="tr('studioManagement.text479')" :disabled="busy" @click="requestClose">×</button>
      <div class="login-art" aria-hidden="true">
        <div class="login-paper art-shell"></div><div class="login-paper-front art-wave"></div>
        <div class="login-art-title" style="white-space:pre-line">{{ tr('studioLandingLabels.nextPossibility') }}<span>{{ tr('studioManagement.text480') }}</span></div>
        <span class="login-art-meta">POGO / {{ tr('studioLandingLabels.foundation') }}</span>
      </div>
      <form class="login-form" novalidate :aria-busy="busy" @submit.prevent="onSubmit">
        <Logo :size="40" class="login-logo" />
        <p class="eyebrow">{{ tr('studioLandingLabels.welcome') }}</p>
        <h2 id="studio-login-title">{{ tr('studioManagement.text481') }}<br>{{ tr('studioManagement.text482') }}</h2>
        <div v-if="passwordEnabled" class="auth-switch" role="group" :aria-label="tr('signIn.methods')">
          <button type="button" :aria-pressed="authMode === 'password'" :disabled="busy" @click="switchMode('password')">{{ tr('signIn.byAccount') }}</button>
          <button type="button" :aria-pressed="authMode === 'token'" :disabled="busy" @click="switchMode('token')">{{ tr('signIn.byKey') }}</button>
        </div>
        <p v-else class="login-lead">{{ tr('signIn.keyLead') }}</p>
        <div class="login-fields">
          <template v-if="authMode === 'password'">
            <SignInField id="studio-login-username" ref="accountField" v-model="username" kind="account" :invalid="!!problem" :disabled="busy" :describedby="noteId" @update:model-value="clearError" />
            <SignInField id="studio-login-password" ref="passwordField" v-model="password" kind="password" :invalid="!!problem" :disabled="busy" :describedby="noteId" @update:model-value="clearError" />
          </template>
          <SignInField v-else id="studio-login-token" ref="keyField" v-model="accessKey" kind="key" :invalid="!!problem" :disabled="busy" :describedby="noteId" @update:model-value="clearError" />
        </div>
        <SignInNote :kind="authMode === 'token' ? 'key' : 'account'" :problem="problem" source-id="studio-login-source" problem-id="studio-login-problem" />
        <PgButton class="login-submit" variant="solid" type="submit" block :loading="busy">{{ busy ? tr('signIn.entering') : tr('signIn.enter') }}</PgButton>
        <p class="login-footnote">{{ tr('studioManagement.text499') }}</p>
      </form>
      <!-- Under the card, on the dimmed page: the way to the introduction. It
           belongs to the dialog so that it can be reached while the card is
           open, and is fixed to the window so the card itself is untouched. -->
      <button class="login-learn" type="button" :disabled="busy" data-testid="studio-login-learn" @click="learnMore">{{ tr('studioEntry.learn') }}</button>
    </dialog>
  </div>
</template>

<style scoped src="./studioLogin.css"></style>

<!-- The form (ui-details 43). Kept apart from the dialog's own stylesheet
     because it is written against the app's tokens, and the token rules hold
     it; the dialog's paper, type and drawing are in studioLogin.css. -->
<style scoped>
.login-lead {
  margin: 24px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.login-fields {
  display: flex;
  flex-direction: column;
  gap: 14px;
  margin-top: 20px;
}

/* The form's size: the button is as tall as the field it stands under. */
.pg-btn.login-submit {
  height: 36px;
  margin-top: 16px;
}
/* Checking: dimmed, and its label says what is happening. */
.pg-btn.login-submit.is-loading {
  border-color: var(--el-text-color-placeholder);
  background: var(--el-text-color-placeholder);
}

@media (max-width: 600px) {
  .login-fields {
    margin-top: 18px;
  }
  .pg-btn.login-submit {
    height: 46px;
    font-size: var(--pg-font-body);
  }
}

/* "About Pogo" (walkthrough #13): a paper chip under the card, at the foot of
   the window, readable on the dimmed page in every skin. */
.login-learn {
  position: fixed;
  left: 50%;
  bottom: 20px;
  transform: translateX(-50%);
  padding: 6px 14px;
  border: 0;
  border-radius: var(--pg-radius-full);
  background: #f5f5ed;
  color: #172526;
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-decoration: underline;
  text-underline-offset: 3px;
  cursor: pointer;
}
.login-learn:focus-visible { outline: 2px solid #f5f5ed; outline-offset: 3px; }
</style>
