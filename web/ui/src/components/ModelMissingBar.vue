<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { navigateStudio } from "@/api/platform";
import { Warning } from "@/components/icons/lineIcons";

/**
 * The line above the message box while no model is connected (board 65).
 *
 * An installation that shipped without keys runs on a placeholder model until
 * an administrator connects the company's own; nothing can be sent on it. The
 * box stays usable — typing, and the draft is kept — and its send button is
 * off. An administrator is told what the placeholder is and given the way to
 * the Models page; anyone else is told whom to ask.
 *
 * The words are a status, read once and not taking focus. The button is the
 * stop before the box in the tab order: this line sits right above it.
 */
defineProps<{ admin: boolean }>();
const { t } = useI18n();

function connect() {
  void navigateStudio("/manage/models");
}
</script>

<template>
  <div class="model-missing" :class="{ 'has-action': admin }" data-testid="model-missing">
    <Warning class="sign" width="16" height="16" />
    <p class="text" role="status">{{ t(admin ? "modelMissing.adminBody" : "modelMissing.memberBody") }}</p>
    <PgButton v-if="admin" size="sm" class="go" data-testid="model-missing-connect" @click="connect">{{ t("modelMissing.connect") }}</PgButton>
  </div>
</template>

<style scoped>
.model-missing {
  display: flex;
  align-items: center;
  gap: 8px 10px;
  min-height: 44px;
  box-sizing: border-box;
  margin: 0 0 8px;
  padding: 6px 8px 6px 12px;
  border: 1px solid var(--el-color-warning-light-5);
  border-radius: var(--pg-radius-card);
  background: var(--el-color-warning-light-9);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.model-missing:not(.has-action) {
  padding-right: 12px;
}
.sign {
  flex: none;
  align-self: flex-start;
  margin-top: 3px;
  color: var(--pg-warning-text);
}
.text {
  flex: 1 1 auto;
  min-width: 0;
  margin: 0;
  overflow-wrap: anywhere;
}
.go {
  flex: none;
  margin-left: auto;
}

/* A phone (board 65): the words over the button, the button the whole width. */
@media (max-width: 600px) {
  .model-missing.has-action {
    flex-wrap: wrap;
    padding: 8px 12px 12px;
  }
  .model-missing.has-action .text {
    flex-basis: calc(100% - 26px);
  }
  .model-missing.has-action .go {
    flex: 1 0 100%;
    height: 44px;
    margin-left: 0;
  }
}
</style>
