<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { SHORTCUTS, isMacPlatform, shortcutKeys, type ShortcutId } from "@/agent/keyboardShortcuts";
import KeyCaps from "./KeyCaps.vue";

/**
 * Every keyboard shortcut on one card (⌘/, ui-details 24): what it does on
 * the left, its keys on the right, in the order of src/agent/keyboardShortcuts.ts.
 * The keys are this computer's: ⌘ on a Mac, Ctrl elsewhere; the line under the
 * table says what changes on the other kind.
 */
const props = defineProps<{ open: boolean; mac?: boolean; hidden?: readonly ShortcutId[] }>();
const emit = defineEmits<{ "update:open": [open: boolean] }>();
const { t } = useI18n();
const mac = computed(() => props.mac ?? isMacPlatform());
const rows = computed(() => SHORTCUTS.filter((shortcut) => !props.hidden?.includes(shortcut.id))
  .map((shortcut) => ({ id: shortcut.id, keys: shortcutKeys(shortcut.id, mac.value) })));
</script>

<template>
  <el-dialog
    :model-value="open"
    :title="t('commandPalette.keys.title')"
    width="min(480px, calc(100vw - 32px))"
    class="shortcut-list"
    append-to-body
    @update:model-value="(value: boolean) => emit('update:open', value)"
  >
    <table class="sl-table" data-testid="shortcut-list">
      <tbody>
        <tr v-for="row in rows" :key="row.id" :data-shortcut="row.id">
          <th scope="row">{{ t(`commandPalette.keys.${row.id}`) }}</th>
          <td><KeyCaps :keys="row.keys" /></td>
        </tr>
      </tbody>
    </table>
    <p class="sl-note">{{ t(mac ? "commandPalette.keys.noteMac" : "commandPalette.keys.noteOther") }}</p>
  </el-dialog>
</template>

<style scoped>
.sl-table { width: 100%; border-collapse: collapse; }
.sl-table tr + tr { border-top: 1px solid var(--el-border-color-extra-light); }
.sl-table th { padding: 9px 12px 9px 0; color: var(--el-text-color-primary); font-size: var(--pg-font-ui); font-weight: 400; line-height: 1.375rem; text-align: left; }
.sl-table td { padding: 9px 0; text-align: right; white-space: nowrap; vertical-align: middle; }
.sl-note { margin: 12px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: 1.25rem; }
</style>
