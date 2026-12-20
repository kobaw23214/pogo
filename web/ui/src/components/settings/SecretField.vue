<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import "./configPanels.scss";
import { IconCheck } from "./icons";
import { SAVED_SECRET, isSavedSecret } from "./savedSecret";

/**
 * The input of a value that may be a saved secret (ui-details 38).
 *
 * A saved secret reaches the browser as a stand-in, never as its value
 * (savedSecret.ts). An input full of asterisks would look editable and is
 * not, so the field then reads "Saved" with a way to replace it:
 *
 *   saved      ✓ Saved                    Replace
 *   replacing  [ the new value          ] Keep it
 *
 * "Replace" empties the field for the new value; "Keep it" puts the stand-in
 * back, so a save keeps what is on the server. A value that was never a saved
 * secret is an ordinary input.
 *
 * The three words are props: the page says them in its own namespace.
 */
const props = defineProps<{
  modelValue: string;
  savedLabel: string;
  replaceLabel: string;
  keepLabel: string;
  /** For the label of a PgField, and what describes the field. */
  id?: string;
  describedby?: string;
  /** Names the field when no visible label points at it (a cell of a row). */
  ariaLabel?: string;
  placeholder?: string;
  disabled?: boolean;
  invalid?: boolean;
  /** Hide what is typed. For a value that is always a secret (a token); off
   *  for one that only sometimes is (the value of a header). */
  concealed?: boolean;
}>();
const emit = defineEmits<{ "update:modelValue": [value: string] }>();

const input = ref<{ focus(): void } | null>(null);
const held = computed(() => isSavedSecret(props.modelValue));
/** The field held a saved value and is being retyped: offer the way back. */
const replacing = ref(false);

async function replace() {
  replacing.value = true;
  emit("update:modelValue", "");
  await nextTick();
  input.value?.focus();
}

function keep() {
  replacing.value = false;
  emit("update:modelValue", SAVED_SECRET);
}

// A reload or a discard hands the stand-in back: nothing is being replaced.
watch(held, (now) => {
  if (now) replacing.value = false;
});
</script>

<template>
  <div v-if="held" class="secret-field is-saved" role="group" :aria-label="ariaLabel" :aria-describedby="describedby">
    <IconCheck class="secret-field__tick" />
    <span class="secret-field__text">{{ savedLabel }}</span>
    <button type="button" class="cfg-link" :disabled="disabled" @click="replace">{{ replaceLabel }}</button>
  </div>
  <div v-else class="secret-field">
    <el-input
      :id="id"
      ref="input"
      :model-value="modelValue"
      class="is-code"
      :class="{ 'is-invalid': invalid }"
      :type="concealed ? 'password' : 'text'"
      :autocomplete="concealed ? 'new-password' : 'off'"
      :aria-label="ariaLabel"
      :aria-describedby="describedby"
      :aria-invalid="invalid || undefined"
      :placeholder="placeholder"
      :disabled="disabled"
      spellcheck="false"
      autocapitalize="off"
      @update:model-value="emit('update:modelValue', $event)"
    />
    <button v-if="replacing" type="button" class="cfg-link" :disabled="disabled" @click="keep">{{ keepLabel }}</button>
  </div>
</template>

<style scoped>
.secret-field {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.secret-field :deep(.el-input) {
  flex: 1 1 0;
  min-width: 0;
}

/* A saved value: a filled, read-only row the height of an input — it holds a
   value, but not one to edit in place. */
.secret-field.is-saved {
  height: 36px;
  padding: 0 6px 0 10px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.secret-field__tick {
  flex: none;
  color: var(--pg-success-text);
}

.secret-field__text {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-regular);
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
