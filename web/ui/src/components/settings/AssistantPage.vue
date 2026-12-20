<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import PaneHead from "./PaneHead.vue";
import type { AssistantSettingsStore } from "./useAssistantSettings";

const props = defineProps<{ store: AssistantSettingsStore; meAdmin: boolean }>();
const { t } = useI18n();
const { assistant, maxRunning, assistantError, assistantLoading, assistantSaving, invalid, rangeText } = props.store;
</script>

<template>
  <section class="pane-page">
    <PaneHead :title="t('assistantMode.modeAssistant')" :desc="t('assistantSettings.desc')" />
    <div v-if="assistant" class="sect">
      <div class="sect-head">
        <span>{{ t("assistantSettings.limit") }}</span>
        <PgButton
          v-if="meAdmin"
          size="sm"
          :disabled="assistantLoading || assistantSaving || maxRunning === assistant.default_max_running"
          @click="maxRunning = assistant.default_max_running"
        >
          {{ t("assistantSettings.reset") }}
        </PgButton>
      </div>
      <label class="fld num">
        <span>{{ t("assistantSettings.field") }}</span>
        <input
          v-model.number="maxRunning"
          type="number"
          min="1"
          :max="assistant.max_allowed"
          step="1"
          :disabled="!meAdmin || assistantLoading || assistantSaving"
          :aria-invalid="invalid"
          :aria-label="t('assistantSettings.field')"
          data-testid="assistant-max-running"
        />
      </label>
      <p :class="invalid ? 'note bad' : 'hint'">{{ rangeText }}</p>
      <p v-if="assistantError" class="note bad" role="alert">{{ assistantError }}</p>
      <p class="hint">{{ t("assistantSettings.agent") }}</p>
      <p class="hint">{{ t("assistantSettings.account") }}</p>
      <p class="hint">{{ t(meAdmin ? "assistantSettings.applies" : "assistantSettings.adminOnly") }}</p>
    </div>
  </section>
</template>
