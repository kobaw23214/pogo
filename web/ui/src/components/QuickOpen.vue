<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from "vue";
import { Icon } from "@iconify/vue/offline";
import { useI18n } from "vue-i18n";
import { vTip } from "@/components/base/tip";
import { baseName, fileIcon } from "./fileIcons";

const props = defineProps<{ paths: string[]; workspace: string; loading: boolean }>();
const emit = defineEmits<{ open: [string] }>();

const { t } = useI18n();

const query = ref("");
const active = ref(0);
const inputEl = ref<HTMLInputElement | null>(null);
const listEl = ref<HTMLElement | null>(null);

const keyword = computed(() => query.value.trim());
const results = computed(() => {
  const literal = keyword.value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const pattern = literal ? new RegExp(`(${literal})`, "iu") : null;
  const folderStart = props.workspace ? props.workspace.length + 1 : 0;
  const matches = [];
  for (const path of props.paths) {
    const name = baseName(path);
    const parts = pattern ? name.split(pattern) : [name];
    if (pattern && parts.length === 1) continue;
    const folder = path.slice(folderStart, Math.max(0, path.lastIndexOf("/")));
    matches.push({ path, name, parts, folder });
    if (matches.length === 50) break;
  }
  return matches;
});
watch(results, () => {
  active.value = 0;
  if (listEl.value) listEl.value.scrollTop = 0;
});
watch(active, async () => {
  await nextTick();
  listEl.value?.children[active.value]?.scrollIntoView({ block: "nearest" });
});

onMounted(() => inputEl.value?.focus());

function onKeydown(e: KeyboardEvent) {
  if (e.defaultPrevented || e.isComposing || !results.value.length) return;
  if (e.key === "ArrowDown") {
    e.preventDefault();
    active.value = Math.min(active.value + 1, results.value.length - 1);
  } else if (e.key === "ArrowUp") {
    e.preventDefault();
    active.value = Math.max(active.value - 1, 0);
  } else if (e.key === "Enter") {
    const result = results.value[active.value];
    if (result) { e.preventDefault(); emit("open", result.path); }
  }
}
</script>

<template>
  <div class="quickopen">
    <input
      ref="inputEl"
      v-model="query"
      class="qinput"
      :aria-label="t('files.search')"
      :placeholder="t('quickOpen.placeholder')"
      spellcheck="false"
      @keydown="onKeydown"
    />
    <div class="qlist" ref="listEl" :aria-busy="loading">
      <button
        v-for="(result, i) in results"
        :key="result.path"
        type="button"
        class="qrow"
        :class="{ active: i === active }"
        v-tip="result.path"
        @click="emit('open', result.path)"
        @focus="active = i"
        @mousemove="active = i"
      >
        <Icon class="qicon" :icon="fileIcon(result.name)" aria-hidden="true" />
        <span class="qname"><template v-for="(part, index) in result.parts" :key="index"><mark v-if="index % 2">{{ part }}</mark><template v-else>{{ part }}</template></template></span>
        <span v-if="result.folder" class="qfolder">{{ result.folder }}</span>
      </button>
      <div v-if="loading" class="qempty" role="status">{{ t("common.loading") }}</div>
      <div v-else-if="keyword && !results.length" class="qempty" role="status">{{ t("quickOpen.noMatch") }}</div>
    </div>
  </div>
</template>

<style scoped lang="scss">
.quickopen {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.qinput {
  margin: 8px 10px;
  padding: 7px 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-tag);
  font-size: 0.8125rem;
  outline: none;
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);

  &:focus {
    border-color: var(--el-text-color-primary);
  }
}

.qlist {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding-bottom: 8px;
}

.qrow {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  border: 0;
  background: transparent;
  padding: 4px 14px;
  cursor: pointer;
  text-align: left;
  font-size: 0.75rem;

  &.active {
    background: var(--el-fill-color);
  }
}

.qicon {
  flex: 0 0 auto;
  width: 16px;
  height: 16px;
}

.qname,
.qfolder {
  min-width: 0;
  font-family: ui-monospace, monospace;
}

.qname {
  color: var(--el-text-color-primary);
  overflow-wrap: anywhere;
}

.qfolder {
  flex: 1 1 0;
  margin-inline-start: 4px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--el-text-color-secondary);
}

mark {
  border-radius: 2px;
  background: var(--el-color-primary-light-8);
  color: var(--el-color-primary-dark-2);
  font-weight: 600;
}

.qempty {
  padding: 14px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
</style>
