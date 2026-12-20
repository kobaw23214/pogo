<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Check, Search } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import MemberAvatar from "@/components/MemberAvatar.vue";
import { loadAvatars } from "@/agent/avatars";

/**
 * The accounts one can bring into a room, as a list of faces to pick from:
 * avatar, name, a tick when picked. A search box narrows it by name (the
 * directory answers names only). Accounts already in the room are left out.
 */
const props = defineProps<{
  modelValue: string[];
  /** Names not to offer: the room's members, the person themself. */
  exclude?: readonly string[];
  disabled?: boolean;
}>();
const emit = defineEmits<{ "update:modelValue": [string[]] }>();
const { t } = useI18n();

const query = ref("");
const names = ref<string[]>([]);
const loading = ref(false);
let seq = 0;
async function search(q: string) {
  const mine = ++seq;
  loading.value = true;
  try {
    const found = await api.directoryUsers(q);
    if (mine === seq) names.value = found;
  } catch {
    if (mine === seq) names.value = [];
  } finally {
    if (mine === seq) loading.value = false;
  }
}
let timer: ReturnType<typeof setTimeout> | undefined;
watch(query, (q) => {
  clearTimeout(timer);
  timer = setTimeout(() => void search(q.trim()), 200);
});
onMounted(() => {
  void loadAvatars();
  void search("");
});

const excluded = computed(() => new Set(props.exclude ?? []));
const offered = computed(() => names.value.filter((n) => !excluded.value.has(n)));
const picked = computed(() => new Set(props.modelValue));
function toggle(name: string) {
  if (props.disabled) return;
  const next = new Set(props.modelValue);
  if (next.has(name)) next.delete(name);
  else next.add(name);
  emit("update:modelValue", [...next]);
}
</script>

<template>
  <div class="account-picker" data-testid="room-account-picker">
    <el-input v-model="query" :prefix-icon="Search" :placeholder="t('roomMembers.addSearch')" clearable :disabled="disabled" size="default" />
    <ul class="ap-list" role="listbox" aria-multiselectable="true" :aria-label="t('roomMembers.pickHint')">
      <li v-for="name in offered" :key="name">
        <button
          type="button"
          class="ap-row"
          role="option"
          :aria-selected="picked.has(name)"
          :class="{ picked: picked.has(name) }"
          :disabled="disabled"
          :data-testid="`room-pick-${name}`"
          @click="toggle(name)"
        >
          <span class="ap-face" aria-hidden="true"><MemberAvatar :name="name" /></span>
          <span class="ap-name">{{ name }}</span>
          <span class="ap-check" aria-hidden="true">
            <Check v-if="picked.has(name)" />
          </span>
        </button>
      </li>
      <li v-if="!loading && !offered.length" class="ap-empty">{{ t('roomMembers.noAccounts') }}</li>
    </ul>
  </div>
</template>

<style scoped>
.account-picker {
  display: grid;
  gap: 8px;
  min-width: 0;
}
.ap-list {
  list-style: none;
  margin: 0;
  padding: 4px;
  max-height: 280px;
  overflow-y: auto;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}
.ap-row {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  padding: 7px 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
.ap-row:hover:not(:disabled) {
  background: var(--el-fill-color-light);
  transition-duration: 0s;
}
/* A row of a scrolling list: the ring is drawn inside it (ui-details 45). */
.ap-row:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: -2px;
}
.ap-row.picked {
  background: var(--pg-accent-wash, var(--el-color-primary-light-9));
}
.ap-row:disabled {
  cursor: not-allowed;
  opacity: 0.6;
}
.ap-face {
  display: inline-flex;
  width: 30px;
  height: 30px;
  flex: none;
  border-radius: 50%;
  overflow: hidden;
  align-items: center;
  justify-content: center;
  background: var(--el-fill-color);
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--el-text-color-regular);
}
.ap-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ap-check {
  display: inline-flex;
  width: 18px;
  height: 18px;
  flex: none;
  border-radius: 50%;
  border: 1.5px solid var(--el-border-color);
  color: var(--el-bg-color);
  align-items: center;
  justify-content: center;
}
.ap-row.picked .ap-check {
  border-color: var(--pg-accent-text);
  background: var(--pg-accent-text);
}
.ap-check svg {
  width: 12px;
  height: 12px;
}
.ap-empty {
  padding: 18px 8px;
  text-align: center;
  font-size: var(--pg-font-aux);
  color: var(--el-text-color-secondary);
}
</style>
