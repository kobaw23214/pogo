<script setup lang="ts">
import { computed, useId } from "vue";
import { Check } from "@/components/icons/lineIcons";

/**
 * One row of a form (ui-details 27): the label, what it is for written
 * directly under it, the control, and — when there is something to say about
 * the value — one line below.
 *
 *   <PgField label="接口地址" hint="通常以 /v1 结尾" :error="problem">
 *     <template #default="{ id, describedby, invalid }">
 *       <el-input :id="id" v-model="url" :aria-describedby="describedby" :aria-invalid="invalid" />
 *     </template>
 *   </PgField>
 *
 * The hint is under the label, not behind a question mark: a form is read
 * once, top to bottom, and what a field is for belongs on that path.
 *
 * The slot hands the control its id, so the label is a real <label for>, and
 * the ids of the hint and the message for aria-describedby. `group` is for a
 * control that is several elements (a list of rows, a read-only value with a
 * button): the label then names the group instead of pointing at one input.
 *
 * `error` turns the row red and is announced; `ok` is the quiet confirmation
 * that what was typed parses. Never both: an error wins.
 */
const props = defineProps<{
  label: string;
  hint?: string;
  error?: string;
  ok?: string;
  group?: boolean;
}>();

const uid = useId();
const id = `${uid}-control`;
const labelId = `${uid}-label`;
const hintId = `${uid}-hint`;
const messageId = `${uid}-message`;

const describedby = computed(() => {
  const ids = [props.hint ? hintId : "", props.error ? messageId : ""].filter(Boolean);
  return ids.length ? ids.join(" ") : undefined;
});
</script>

<template>
  <div
    class="pg-field"
    :class="{ 'is-invalid': !!error }"
    :role="group ? 'group' : undefined"
    :aria-labelledby="group ? labelId : undefined"
    :aria-describedby="group ? describedby : undefined"
  >
    <span v-if="group" :id="labelId" class="pg-field__label">{{ label }}</span>
    <label v-else class="pg-field__label" :for="id">{{ label }}</label>
    <span v-if="hint" :id="hintId" class="pg-field__hint">{{ hint }}</span>
    <div class="pg-field__control"><slot :id="id" :describedby="describedby" :invalid="!!error" /></div>
    <span v-if="error" :id="messageId" class="pg-field__message is-error" role="alert">{{ error }}</span>
    <span v-else-if="ok" class="pg-field__message is-ok">
      <Check width="14" height="14" />{{ ok }}
    </span>
  </div>
</template>

<style scoped>
.pg-field {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.pg-field__label {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 500;
  line-height: var(--pg-line-aux);
}

.pg-field__hint {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.pg-field__control {
  display: flex;
  flex-direction: column;
  min-width: 0;
  margin-top: 6px;
}

.pg-field__message {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 4px;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.pg-field__message.is-error {
  color: var(--pg-danger-text);
}

.pg-field__message.is-ok {
  color: var(--pg-success-text);
}
</style>
