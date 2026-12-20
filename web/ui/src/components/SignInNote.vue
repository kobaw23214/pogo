<script setup lang="ts">
import { useI18n } from "vue-i18n";

/**
 * The one line under a sign-in form (ui-details 43).
 *
 * Arriving, it is always there and two lines tall: where the key (or the
 * account) comes from, and — after a refusal — why, and what to do next. The
 * two swap in place, so no outcome of a click changes the form's height.
 *
 * `quiet` is for a form whose own text has already said where things stand
 * (the "enter your key again" dialog): nothing is written until a refusal.
 *
 * The refusal is a live region that stays mounted; filling it is what a
 * screen reader hears. The field points at whichever line is showing through
 * `sourceId` / `problemId`.
 */
defineProps<{
  kind: "key" | "account";
  /** Why the last attempt was refused, as a sentence; empty when it was not. */
  problem: string;
  sourceId: string;
  problemId: string;
  quiet?: boolean;
}>();
const { t } = useI18n();
</script>

<template>
  <div class="si-note" :class="{ 'is-held': !quiet }">
    <template v-if="!quiet">
      <!-- The literal file name is set as code and never broken across lines. -->
      <i18n-t v-if="kind === 'key'" v-show="!problem" :id="sourceId" keypath="signIn.keySource" tag="p" scope="global">
        <template #mark><code>init/admin-credentials.txt</code></template>
      </i18n-t>
      <p v-else v-show="!problem" :id="sourceId">{{ t("signIn.accountSource") }}</p>
    </template>
    <p v-show="!!problem" :id="problemId" class="is-problem" role="alert">{{ problem }}</p>
  </div>
</template>

<style scoped>
.si-note {
  margin-top: 6px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}
.si-note.is-held {
  min-height: 36px;
}
.si-note p {
  margin: 0;
}
.si-note .is-problem {
  color: var(--pg-danger-text);
}
.si-note code {
  padding: 0 4px;
  border-radius: 4px;
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-family: var(--pg-mono);
  font-size: inherit;
  white-space: nowrap;
}
</style>
