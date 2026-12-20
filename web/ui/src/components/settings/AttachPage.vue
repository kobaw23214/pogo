<script setup lang="ts">
import { PgButton } from "@/components/base";
import { useI18n } from "vue-i18n";
import { ChevronDown, ChevronRight, Search } from "@/components/icons/lineIcons";
import PaneHead from "./PaneHead.vue";
import type { AttachSettingsStore } from "./useAttachSettings";

// The attachments page: the upload allowlist as group toggles over the one
// list the server enforces, and the size cap.
const props = defineProps<{
  store: AttachSettingsStore;
  /** Inside a Studio page the save is in the page head, with every other page's. */
  embedded?: boolean;
}>();
const { t } = useI18n();
const {
  attachPolicy, attachError, attachSaving, attachPick, attachQuery, DANGER_GROUPS, attachFiltered,
  attachGroupCollapsed, toggleAttachCollapsed, CAP_STOPS, capIdx, capLabel,
  groupOn, groupPart, groupCount, toggleExt, toggleGroup, attachDirty, saveAttach,
} = props.store;
</script>

<template>
  <section class="pane-page">
    <PaneHead :title="t('settingsDialog.attach')" :desc="t('settingsDialog.descAttach')" />
    <div v-if="attachPolicy" class="sect">
      <div class="sect-head">
        <span>{{ t("settingsDialog.attachGroups") }}</span>
        <el-input
          v-model="attachQuery"
          class="attach-search"
          size="small"
          clearable
          :placeholder="t('settingsDialog.attachSearch')"
          :prefix-icon="Search"
        />
      </div>
      <!-- Each category is a collapsible card: a tri-state header
           checkbox over the chips beneath it plus a count badge.
           Chips replace flat checkboxes — at 60+ options a filled
           pill scans far better than a wall of ticked boxes. -->
      <div
        v-for="g in attachFiltered"
        :key="g.id"
        class="attach-cat"
        :class="{ danger: DANGER_GROUPS.has(g.id) }"
      >
        <div class="attach-cat-head">
          <button
            class="attach-cat-fold"
            type="button"
            :aria-expanded="!attachGroupCollapsed(g.id)"
            :aria-label="`${t(attachGroupCollapsed(g.id) ? 'common.expand' : 'common.collapse')} ${t(`settingsDialog.attachGroup_${g.id}`)}`"
            @click="toggleAttachCollapsed(g.id)"
          >
            <el-icon :size="12">
              <ChevronDown v-if="!attachGroupCollapsed(g.id)" /><ChevronRight v-else />
            </el-icon>
          </button>
          <el-checkbox
            :model-value="groupOn(g.id)"
            :indeterminate="groupPart(g.id)"
            @update:model-value="(v: boolean) => toggleGroup(g.id, v)"
          >
            {{ t(`settingsDialog.attachGroup_${g.id}`) }}
          </el-checkbox>
          <span class="attach-cat-count">{{ groupCount(g.id) }}/{{ g.exts.length }}</span>
        </div>
        <p
          v-if="DANGER_GROUPS.has(g.id) && !attachGroupCollapsed(g.id)"
          class="attach-danger-hint"
          :class="{ hot: groupCount(g.id) > 0 }"
        >
          {{ t("settingsDialog.attachDangerHint") }}
        </p>
        <div v-show="!attachGroupCollapsed(g.id)" class="attach-chip-grid">
          <button
            v-for="e in g.shown"
            :key="e"
            type="button"
            class="attach-chip"
            :class="{ on: attachPick.has(e) }"
            @click="toggleExt(e, !attachPick.has(e))"
          >
            {{ e.slice(1) }}
          </button>
        </div>
      </div>
      <p v-if="!attachFiltered.length" class="hint">{{ t("settingsDialog.attachNoMatch") }}</p>
      <div class="sect-head cap-head">
        <span>{{ t("settingsDialog.attachCap") }}</span>
        <span class="attach-cap-value">{{ capLabel(CAP_STOPS[capIdx]) }}</span>
      </div>
      <!-- Index-driven slider: the thumb snaps to the stops above,
           which is the damping — no 993 MB caps nobody means. -->
      <el-slider
        v-model="capIdx"
        :min="0"
        :max="CAP_STOPS.length - 1"
        :step="1"
        show-stops
        :format-tooltip="(i: number) => capLabel(CAP_STOPS[i])"
      />
      <div class="attach-cap-scale">
        <span>10 MB</span><span>1 GB</span>
      </div>
      <p class="hint">{{ t("settingsDialog.attachHint") }}</p>
      <p v-if="attachError" class="note bad">{{ attachError }}</p>
      <!-- Sticky summary: what the policy currently says and the save
           that commits it, on screen while the group list scrolls. -->
      <div class="attach-summary">
        <span>{{
          t("settingsDialog.attachSummary", { n: attachPick.size, cap: capLabel(CAP_STOPS[capIdx]) })
        }}</span>
        <PgButton size="sm" v-if="!embedded" :disabled="attachSaving || !attachDirty" @click="saveAttach">
          {{ t("settingsDialog.attachSave") }}
        </PgButton>
      </div>
    </div>
    <div v-else-if="attachError" class="sect">
      <p class="note bad">{{ attachError }}</p>
    </div>
  </section>
</template>

<style lang="scss">
/* Unscoped, under the class the dialog box and the embedded page both carry;
   the shared form rules are in settingsShared.scss. */
.settings-dialog {
  .attach-cat {
    padding: 6px 0 10px;
    border-bottom: 1px solid var(--el-border-color-extra-light);

    &:last-of-type {
      border-bottom: none;
    }
  }

  .attach-cat-head {
    display: flex;
    align-items: center;
    gap: 4px;

    .el-checkbox {
      flex: 1;
    }
  }

  .attach-cat-fold {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 20px;
    height: 20px;
    padding: 0;
    border: none;
    border-radius: 4px;
    background: transparent;
    color: var(--el-text-color-secondary);
    cursor: pointer;
    /* Drawn at 20 so the row keeps its rhythm; the part that takes a click is
       28 × 28 (ui-details 35). */
    position: relative;

    &::after {
      content: "";
      position: absolute;
      inset: -4px;
    }

    &:hover {
      color: var(--pg-accent-text);
      background: var(--el-fill-color-light);
    }
  }

  .attach-cat-count {
    font-family: var(--pg-mono, monospace);
    font-size: var(--pg-font-note);
    color: var(--el-text-color-secondary);
    background: var(--el-fill-color-light);
    border-radius: var(--pg-radius-full);
    padding: 1px 8px;
  }

  .attach-danger-hint {
    margin: 2px 0 2px 24px;
    font-size: 0.75rem;
    color: var(--el-text-color-secondary);

    /* .hot: at least one sample/archive type is on — the hint stops being
       informational and starts being a warning. */
    &.hot {
      color: var(--pg-danger-text);
    }
  }

  .attach-chip-grid {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    padding: 6px 0 2px 24px;
  }

  .attach-chip {
    font-family: var(--pg-mono, monospace);
    font-size: 0.75rem;
    line-height: 1;
    padding: 5px 10px;
    border-radius: var(--pg-radius-full);
    border: 1px solid var(--el-border-color);
    background: transparent;
    color: var(--el-text-color-secondary);
    cursor: pointer;
    transition:
      background-color var(--pg-dur-fast) var(--pg-ease), border-color var(--pg-dur-fast) var(--pg-ease), color var(--pg-dur-fast) var(--pg-ease);

    &:hover {
      border-color: var(--el-color-primary);
      color: var(--pg-accent-text);
    }

    &.on {
      background: var(--pg-accent-text);
      border-color: var(--pg-accent-text);
      color: var(--el-bg-color);
    }

    /* Picked sample/archive chips read as armed, not merely selected. */
    .attach-cat.danger &.on {
      background: var(--pg-danger-text);
      border-color: var(--pg-danger-text);
    }

    .attach-cat.danger &:hover {
      border-color: var(--el-color-danger);
      color: var(--pg-danger-text);
    }

    .attach-cat.danger &.on:hover {
      color: var(--el-bg-color);
    }
  }

  .attach-search {
    width: 200px;
  }

  /* Sticky so "what will be saved" and the save button stay on screen while
     the group list scrolls; negative side margins stretch the background
     over .sect's padding. */
  .attach-summary {
    position: sticky;
    bottom: 0;
    z-index: 1;
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin: 2px -10px 0;
    padding: 8px 10px 0;
    border-top: 1px solid var(--el-border-color-lighter);
    background: var(--el-bg-color);
    font-size: var(--pg-font-aux);
    color: var(--el-text-color-secondary);
  }

  .cap-head {
    margin-top: 14px;

    .attach-cap-value {
      font-family: var(--pg-mono, monospace);
      font-size: 0.8125rem;
      color: var(--pg-accent-text);
    }
  }

  .attach-cap-scale {
    display: flex;
    justify-content: space-between;
    font-size: 0.75rem;
    color: var(--el-text-color-secondary);
    margin-top: -6px;
  }
}
</style>
