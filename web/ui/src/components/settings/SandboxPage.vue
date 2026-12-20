<script setup lang="ts">
import { useI18n } from "vue-i18n";
import PaneHead from "./PaneHead.vue";
import type { SandboxSettingsStore } from "./useSandboxSettings";

// The sandbox page: the runtime switch for OS containment, with the cost
// of an unconfined choice stated before it is saved.
const props = defineProps<{ store: SandboxSettingsStore }>();
const { t } = useI18n();
const { sandbox, sandboxError, sandboxChoice, sandboxChoiceUnconfined, sandboxStatusText, sandboxIsolation } = props.store;
</script>

<template>
  <section class="pane-page">
    <PaneHead :title="t('settingsDialog.sandbox')" :desc="t('settingsDialog.descSandbox')" />
    <div v-if="sandbox" class="sect">
      <div class="sect-head">
        <span>{{ t("settingsDialog.sandboxMode") }}</span>
      </div>
      <div class="prow-line">
        <div class="fld wide pg-form">
          <span>{{ t("settingsDialog.sandboxModeLabel") }}</span>
          <!-- "" follows the environment: a choice, not an empty select. -->
          <el-select v-model="sandboxChoice" :empty-values="[null, undefined]" :aria-label="t('settingsDialog.sandboxModeLabel')">
            <el-option value="" :label="t('settingsDialog.sandboxFollowEnv', { mode: sandbox.env_mode })" />
            <el-option value="enforce" :label="t('settingsDialog.sandboxEnforce')" />
            <el-option value="degrade" :label="t('settingsDialog.sandboxDegrade')" />
            <el-option value="off" :label="t('settingsDialog.sandboxOff')" />
          </el-select>
        </div>
      </div>
      <p class="hint">{{ t("settingsDialog.sandboxModesHint") }}</p>
      <p class="hint">{{ sandboxStatusText }}</p>
      <!-- Whether conversations are kept apart (Linux): said plainly when
           they are not, since on a multi-account host that is the point. -->
      <p v-if="sandboxIsolation" :class="sandboxIsolation.bad ? 'note bad' : 'hint'">{{ sandboxIsolation.text }}</p>
      <!-- The escape hatch is deliberate, so the cost of using it is
           stated before it is saved, not discovered after. -->
      <p v-if="sandboxChoiceUnconfined" class="note bad">{{ t("settingsDialog.sandboxWarnUnconfined") }}</p>
      <p v-if="sandboxError" class="note bad">{{ sandboxError }}</p>
    </div>
    <div v-else-if="sandboxError" class="sect">
      <div class="sect-head">
        <span>{{ t("settingsDialog.sandbox") }}</span>
      </div>
      <p class="note bad">{{ sandboxError }}</p>
    </div>
  </section>
</template>
