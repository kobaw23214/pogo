<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { vTip } from "@/components/base/tip";
import { LOCALE_LABELS, SUPPORTED_LOCALES, setLocale, type Locale } from "@/i18n";
import { Check, Globe } from "@/components/icons/lineIcons";

const { t, locale } = useI18n();
const current = computed(() => locale.value as Locale);
</script>

<template>
  <el-dropdown trigger="click" placement="top-start" @command="(language: Locale) => setLocale(language)">
    <button type="button" class="lang-btn" :aria-label="t('agentView.lang.label') + ': ' + LOCALE_LABELS[current]" v-tip="t('agentView.lang.label')">
      <Globe width="14" height="14" />
      <span :lang="current">{{ LOCALE_LABELS[current] }}</span>
    </button>
    <template #dropdown>
      <el-dropdown-menu>
        <el-dropdown-item v-for="language in SUPPORTED_LOCALES" :key="language" :command="language" :aria-current="language === current || undefined">
          <!-- The one in use is ticked at the right, as in every other menu (base/PgMenu.vue). -->
          <span class="lang-name" :lang="language">{{ LOCALE_LABELS[language] }}</span>
          <Check v-if="language === current" class="lang-tick" />
          <span v-else class="lang-tick" aria-hidden="true" />
        </el-dropdown-item>
      </el-dropdown-menu>
    </template>
  </el-dropdown>
</template>

<style scoped>
.lang-btn { display: inline-flex; align-items: center; gap: 6px; max-width: 100%; padding: 6px 8px; border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--el-text-color-regular); font-size: 0.75rem; cursor: pointer; }
.lang-btn svg { flex: none; }
.lang-btn span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.lang-btn:hover { background: var(--el-fill-color-light); }
.lang-btn:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
@media (max-width: 900px) { .lang-btn { min-height: 44px; } }
.lang-name { flex: 1 1 auto; }
.lang-tick { flex: none; width: 16px; height: 16px; margin-left: 12px; fill: none; stroke: var(--el-text-color-primary); stroke-width: 1.5px; stroke-linecap: round; stroke-linejoin: round; }
</style>
