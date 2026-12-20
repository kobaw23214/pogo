<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";

/**
 * One field of a sign-in form (ui-details 43, drawn as the form field of 27):
 * a label, a box 36 high with the input in it, and — for a secret — "显示" at
 * the box's right edge, so what was pasted can be checked before it is sent.
 *
 * Focus is the box's border and the 3px glow, on any focus: the field is
 * where typing goes. A refusal turns the border red; the reason is the line
 * the form writes under its last field, which `describedby` points at. While
 * the form is checking, the field is off and the reveal is gone.
 *
 * Both gates use it: the Studio's login dialog, which pins the Paper palette
 * around it, and the workbench's gate, which takes the skin.
 */
const props = withDefaults(
  defineProps<{
    modelValue: string;
    id: string;
    /** What is typed here; decides the label, the names and the autofill hint. */
    kind: "key" | "password" | "account";
    invalid?: boolean;
    disabled?: boolean;
    /** The id of the line under the form that explains the value. */
    describedby?: string;
    /** No label above the box: the name is on the input and in its placeholder. */
    bare?: boolean;
  }>(),
  { invalid: false, disabled: false, bare: false },
);
const emit = defineEmits<{ "update:modelValue": [string] }>();
const { t } = useI18n();

const input = ref<HTMLInputElement | null>(null);
const focused = ref(false);
const revealed = ref(false);
const secret = computed(() => props.kind !== "account");
const label = computed(() => t(props.kind === "key" ? "signIn.keyLabel" : props.kind === "password" ? "signIn.passwordLabel" : "signIn.accountLabel"));
const revealName = computed(() =>
  props.kind === "key" ? t(revealed.value ? "signIn.hideKey" : "signIn.showKey") : t(revealed.value ? "signIn.hidePassword" : "signIn.showPassword"),
);
const autocomplete = computed(() => (props.kind === "account" ? "username" : props.kind === "password" ? "current-password" : "off"));

// A value shown in the clear is hidden again once the form takes it away to check.
watch(() => props.disabled, (off) => { if (off) revealed.value = false; });

defineExpose({
  focus: () => input.value?.focus(),
  /** Back to dots: for a form that is closed or switches what it asks for. */
  conceal: () => { revealed.value = false; },
});
</script>

<template>
  <div class="si-field" :class="{ 'is-invalid': invalid, 'is-disabled': disabled, 'is-focus': focused }">
    <label v-if="!bare" class="si-label" :for="id">{{ label }}</label>
    <div class="si-box">
      <input
        :id="id"
        ref="input"
        class="si-input"
        :class="{ 'is-code': kind === 'key' && revealed }"
        :type="secret && !revealed ? 'password' : 'text'"
        :value="modelValue"
        :aria-label="bare ? label : undefined"
        :placeholder="bare ? label : undefined"
        :aria-invalid="invalid ? 'true' : undefined"
        :aria-describedby="describedby"
        :autocomplete="autocomplete"
        autocapitalize="off"
        :spellcheck="false"
        :disabled="disabled"
        @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
        @focus="focused = true"
        @blur="focused = false"
      />
      <button
        v-if="secret && !disabled"
        type="button"
        class="si-reveal"
        :aria-label="revealName"
        :aria-pressed="revealed"
        @click="revealed = !revealed"
      >{{ t(revealed ? "signIn.hide" : "signIn.show") }}</button>
    </div>
  </div>
</template>

<style scoped>
.si-field {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.si-label {
  align-self: flex-start;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 500;
  line-height: var(--pg-line-aux);
}

.si-box {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 36px;
  margin-top: 6px;
  padding: 0 4px 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  transition:
    border-color var(--pg-dur-fast) var(--pg-ease),
    box-shadow var(--pg-dur-fast) var(--pg-ease),
    background-color var(--pg-dur-fast) var(--pg-ease);
}
/* Without a label the box is the whole field. */
.si-box:first-child {
  margin-top: 0;
}

.si-field.is-focus .si-box {
  border-color: var(--el-border-color-hover);
  box-shadow: var(--pg-ring);
}
/* A value that was refused: the border says so, and keeps saying so while
   the field is being corrected. */
.si-field.is-invalid .si-box {
  border-color: var(--el-color-danger);
}

.si-input {
  flex: 1 1 auto;
  min-width: 0;
  height: 100%;
  padding: 0;
  border: 0;
  /* The box draws the focus; the caret says where it is. */
  outline: none;
  background: none;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}
.si-input::placeholder {
  color: var(--el-text-color-placeholder);
  opacity: 1;
}
/* A key in the clear is read character by character. */
.si-input.is-code {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
}
/* A saved value keeps the field's own surface instead of the browser's wash. */
.si-input:-webkit-autofill {
  -webkit-text-fill-color: var(--el-text-color-primary);
  box-shadow: 0 0 0 100px var(--el-bg-color) inset;
}

.si-reveal {
  flex: none;
  height: 28px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: none;
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  cursor: pointer;
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
.si-reveal:hover {
  background: var(--el-fill-color-light);
  transition-duration: 0s;
}

.si-field.is-disabled .si-label {
  color: var(--el-text-color-secondary);
}
.si-field.is-disabled .si-box {
  border-color: var(--el-border-color-lighter);
  background: var(--el-fill-color-light);
}
.si-field.is-disabled .si-input {
  color: var(--el-text-color-secondary);
  -webkit-text-fill-color: var(--el-text-color-secondary);
  cursor: default;
}
.si-field.is-disabled .si-input:-webkit-autofill {
  box-shadow: 0 0 0 100px var(--el-fill-color-light) inset;
}

/* A phone: what can be tapped is 44 by 44 inside the box's border, and the
   text is at the size below which the browser zooms the page on focus. */
@media (max-width: 600px) {
  .si-box {
    height: 46px;
    padding-right: 0;
  }
  .si-input {
    font-size: var(--pg-font-body);
  }
  .si-reveal {
    align-self: stretch;
    min-width: 44px;
    height: auto;
    padding: 0 10px;
  }
}
</style>
