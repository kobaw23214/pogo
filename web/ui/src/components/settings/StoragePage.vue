<script setup lang="ts">
import { PgButton } from "@/components/base";
import { useId } from "vue";
import { useI18n } from "vue-i18n";
import { vTip } from "@/components/base/tip";
import PaneHead from "./PaneHead.vue";
import type { StorageSettingsStore } from "./useStorageSettings";

// The storage page: how much of a run is shown, how long large outputs are
// kept on disk, and the cap on turns.
const props = defineProps<{ store: StorageSettingsStore; meAdmin: boolean }>();
const { t } = useI18n();
const turnsLabel = useId();
const {
  executionDetail, storage, storageError, pruning, pruneSpillNow, spillBrowserVisible,
  formatMB, lastSweepText, turnsEffectiveText,
} = props.store;
</script>

<template>
  <section class="pane-page">
    <PaneHead :title="t('settingsDialog.storage')" :desc="t('settingsDialog.descStorage')" />
    <div class="sect">
      <div class="prow-line">
        <div class="fld wide pg-form">
          <span>{{ t("activityRun.setting") }}</span>
          <el-select v-model="executionDetail" :aria-label="t('activityRun.setting')" data-testid="execution-detail-mode">
            <el-option value="summary" :label="t('activityRun.summaryMode')" />
            <el-option value="full" :label="t('activityRun.fullMode')" />
          </el-select>
        </div>
      </div>
      <p class="hint">{{ t("activityRun.settingHint") }}</p>
    </div>
    <div v-if="storage" class="sect">
      <div class="sect-head">
        <span>{{ t("settingsDialog.spill") }}</span>
        <div class="spill-actions">
          <PgButton size="sm" v-if="meAdmin" data-testid="spill-browse-open" @click="spillBrowserVisible = true">
            {{ t("spillBrowser.browse") }}
          </PgButton>
          <PgButton size="sm" :disabled="pruning" @click="pruneSpillNow">
            {{ t("settingsDialog.pruneNow") }}
          </PgButton>
        </div>
      </div>
      <p class="hint spill-root"><span>{{ t("spillBrowser.rootLabel") }}</span><code>{{ storage.dir }}</code></p>
      <div class="prow-line">
        <label class="fld num">
          <span>{{ t("settingsDialog.storageRetention") }}</span>
          <input v-model.number="storage.days" type="number" min="0" max="3650" step="1" />
        </label>
      </div>
      <p class="hint">{{ t("settingsDialog.storageRetentionHint") }}</p>
      <p class="hint" v-tip="storage.dir">
        {{ t("settingsDialog.storageUsage", { files: storage.files, size: formatMB(storage.bytes) }, storage.files) }}
      </p>
      <p class="hint">{{ lastSweepText }}</p>
      <p v-if="storageError" class="note bad">{{ t("settingsDialog.storageLoadFailed") }}{{ storageError }}</p>
    </div>
    <div v-if="storage" class="sect">
      <div class="sect-head">
        <span>{{ t("settingsDialog.turnsTitle") }}</span>
        <span class="hint">{{ turnsEffectiveText }}</span>
      </div>
      <div class="prow-line">
        <div class="fld">
          <span :id="turnsLabel">{{ t("settingsDialog.turnsField") }}</span>
          <div class="fld__row">
            <el-switch v-model="storage.turnsLimited" :active-text="t('settingsDialog.turnsLimitEnabled')" :aria-label="t('settingsDialog.turnsField')" />
            <input v-if="storage.turnsLimited" v-model.number="storage.turns" type="number" min="1" max="1000" step="1" :aria-labelledby="turnsLabel" />
          </div>
        </div>
      </div>
      <p class="hint">{{ t("settingsDialog.turnsHint", { flag: storage.turnsFlag }) }}</p>
    </div>
    <div v-else-if="storageError" class="sect">
      <div class="sect-head">
        <span>{{ t("settingsDialog.storage") }}</span>
      </div>
      <p class="note bad">{{ t("settingsDialog.storageLoadFailed") }}{{ storageError }}</p>
    </div>
  </section>
</template>

<style lang="scss">
/* Unscoped, under the class the dialog box and the embedded page both carry;
   the shared form rules are in settingsShared.scss. */
.settings-dialog {
  .spill-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }
  .spill-root {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 6px;
  }
  .spill-root code {
    color: var(--el-text-color-regular);
    overflow-wrap: anywhere;
    user-select: text;
  }
}
</style>
