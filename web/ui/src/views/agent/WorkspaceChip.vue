<script setup lang="ts">
import { ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { Folder } from "@/components/icons/lineIcons";

// The top bar's workspace (board 08): the folder's name only, and on a click
// the whole path, which can be copied, and a way to the file panel. The full
// server path used to sit in the bar itself, long enough to run under the
// mode switch when the window narrowed.
defineProps<{
  /** The full path; the popover shows it. */
  path: string;
  /** What the chip says: the folder's name, or "workspace" when the name is an internal id. */
  label: string;
}>();

const emit = defineEmits<{ openFiles: []; copy: [] }>();

const { t } = useI18n();
const open = ref(false);

function openFiles() {
  open.value = false;
  emit("openFiles");
}
</script>

<template>
  <el-popover v-model:visible="open" trigger="click" placement="bottom-start" :width="360" popper-class="workspace-popover">
    <template #reference>
      <button type="button" class="ws-chip" :class="{ open }" :aria-expanded="open" :aria-label="t('agentView.topbar.workspaceOf', { name: label })" data-testid="workspace-chip">
        <Folder width="14" height="14" />
        <span class="ws-name">{{ label }}</span>
      </button>
    </template>
    <div class="ws-pop">
      <div class="ws-pop-title">{{ t("agentView.topbar.workspace") }}</div>
      <code class="ws-pop-path">{{ path }}</code>
      <div class="ws-pop-actions">
        <PgButton variant="outline" size="sm" @click="emit('copy')">{{ t("agentView.topbar.copyPath") }}</PgButton>
        <PgButton variant="outline" size="sm" @click="openFiles">{{ t("agentView.topbar.openFiles") }}</PgButton>
      </div>
    </div>
  </el-popover>
</template>

<style scoped lang="scss">
/* Board 08: 28 high, the folder's name at 13/20 beside a 14 icon, a hairline
   around it; open, it takes the hover ground and a stronger line. */
.ws-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  max-width: 220px;
  height: 28px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: 0.8125rem;
  line-height: 1.25rem;
  cursor: pointer;
  transition: background var(--pg-transition), border-color var(--pg-transition);

  svg {
    flex: 0 0 auto;
  }

  &:hover {
    background: var(--el-fill-color-light);
  }

  /* A class, not [aria-expanded]: the popover's trigger handling drops that attribute. */
  &.open {
    border-color: var(--el-border-color);
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 2px;
  }
}

.ws-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The popover: a label, the path, two actions (6, then 12 between them). */
.ws-pop {
  display: flex;
  flex-direction: column;
}

.ws-pop-title {
  font-size: 0.75rem;
  line-height: 1.125rem;
  font-weight: 600;
  color: var(--el-text-color-secondary);
}

.ws-pop-path {
  margin-top: 6px;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: var(--pg-font-code);
  line-height: var(--pg-line-code);
  color: var(--el-text-color-primary);
  word-break: break-all;
  user-select: all;
}

.ws-pop-actions {
  display: flex;
  gap: 8px;
  margin-top: 12px;
}
</style>

<!-- The popover is teleported: its box is styled by its popper class. -->
<style lang="scss">
.workspace-popover.el-popover.el-popper {
  padding: 14px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  box-shadow: var(--el-box-shadow);
}
</style>
