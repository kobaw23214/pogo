<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { Document, Folder, Plus } from "@/components/icons/lineIcons";
import { PgMenu, vTip, type PgMenuEntry } from "@/components/base";

/**
 * The way files get into a message by hand (ui-details 21): a plus at the
 * left end of the input's tool row, opening a menu that asks which — files,
 * or a whole folder — and says, under a rule, that dropping and pasting work
 * too. The page trips the matching file dialog; the menu has closed by then.
 */
const props = defineProps<{
  /**
   * More rows under the two doors, for the composer's own ways of arranging
   * what was added (board 05 keeps the tool row to one plus: where references
   * go lives here). Choosing one reports `extra` with its key.
   */
  extras?: PgMenuEntry[];
  hideAttachments?: boolean;
  /**
   * The button's name, when the menu holds more than files — phone-wide the
   * model and when-to-ask live in it too (board 13). Default: "add files".
   */
  label?: string;
  /**
   * What "choose files" takes, from the list the server enforces
   * (walkthrough 9: the menu said "text" while text was refused).
   */
  filesDescription?: string;
}>();
const emit = defineEmits<{ pick: [door: "files" | "folder"]; extra: [key: string] }>();
const { t } = useI18n();

const items = computed<PgMenuEntry[]>(() => props.hideAttachments ? (props.extras ?? []) : [
  { key: "files", label: t("attach.files"), description: props.filesDescription, icon: Document },
  { key: "folder", label: t("attach.folder"), description: t("attach.folderDesc"), icon: Folder },
  ...(props.extras?.length ? [{ separator: true } as PgMenuEntry, ...props.extras] : []),
  { separator: true },
  { heading: t("attach.hint") },
]);

function choose(key: string) {
  if (key === "files" || key === "folder") emit("pick", key);
  else emit("extra", key);
}
</script>

<template>
  <PgMenu :items="items" :label="label || t('attach.add')" placement="top-start" :width="300" @select="choose">
    <template #trigger="{ props: bind, open }">
      <button v-bind="bind" type="button" class="attach-add" :class="{ 'is-open': open }" :aria-label="label || t('attach.add')" v-tip="open ? undefined : label || t('attach.add')" data-testid="attach-add">
        <Plus width="16" height="16" />
      </button>
    </template>
  </PgMenu>
</template>

<style scoped>
.attach-add {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  cursor: pointer;
}
.attach-add:hover,
.attach-add.is-open {
  background: var(--el-fill-color);
  color: var(--el-text-color-primary);
}
.attach-add:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}
</style>
