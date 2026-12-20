<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { PgField } from "@/components/base";
import type { Registry } from "./pluginDependencies";

const { t } = useI18n();
const registry = defineModel<Registry>({ required: true });
defineProps<{ disabled?: boolean }>();
</script>

<template>
  <PgField :label="t('pluginCenter.registry')" :hint="t('pluginCenter.registryHint')">
    <template #default="{ id, describedby }">
      <el-select :id="id" v-model="registry" :aria-describedby="describedby" :disabled="disabled" data-testid="plugin-registry">
        <el-option value="npm" label="npm · registry.npmjs.org" />
        <el-option value="npmmirror" label="npmmirror · registry.npmmirror.com" />
        <el-option value="offline" :label="t('pluginCenter.offlineOnly')" />
      </el-select>
    </template>
  </PgField>
</template>
