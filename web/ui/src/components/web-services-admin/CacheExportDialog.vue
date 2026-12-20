<script setup lang="ts">
import { computed, ref, shallowRef, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { cacheExportURL, type CacheScope, type RepositoryKind } from "@/api/webDependencies";
import { PgButton, toast } from "@/components/base";
import CacheKinds from "./CacheKinds.vue";
import CacheScopes from "./CacheScopes.vue";
import "./depsDialog.scss";
import { adminProblem, dependencyReason } from "./adminProblem";
import { sayBytes } from "./amounts";
import { amountIn, kindsIn } from "./cacheScope";
import type { DependenciesStore } from "./useDependencies";

/** Taking the cache out as one file: all of it, or the base library alone, or
 *  what else there is. */
const props = defineProps<{ open: boolean; store: DependenciesStore }>();
const emit = defineEmits<{ close: [] }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.cache.${key}`, params);
const uid = useId();

const shown = computed({ get: () => props.open, set: (on) => { if (!on) emit("close"); } });
const cache = computed(() => props.store.state.value!.cache);
/** A choice only where there is a base library. */
const scoped = computed(() => props.store.hasBase.value && !!cache.value.base_entries);
const scope = ref<CacheScope>("all");
const kinds = shallowRef<RepositoryKind[]>([]);
const busy = ref(false);
const error = ref("");
const fill = () => { kinds.value = kindsIn(cache.value, scope.value).filter((row) => row.entries).map((row) => row.kind); };
watch(() => props.open, (now) => {
  error.value = "";
  scope.value = "all";
  if (now) fill();
}, { immediate: true });
watch(scope, fill);

const whole = computed(() => amountIn(cache.value, scope.value));
// The same content under two names is counted under both and taken once.
const about = computed(() => Math.min(whole.value.bytes, kindsIn(cache.value, scope.value).filter((row) => kinds.value.includes(row.kind)).reduce((sum, row) => sum + row.bytes, 0)));

async function start() {
  if (busy.value || !kinds.value.length) return;
  busy.value = true;
  error.value = "";
  try {
    // The browser downloads it and says nothing of a refusal: look first.
    await props.store.api.state();
    const link = document.createElement("a");
    link.href = cacheExportURL(kinds.value.length === cache.value.kinds.length ? [] : kinds.value, scope.value);
    link.download = "";
    link.click();
    toast(say("exporting.started", { size: sayBytes(t, String(locale.value), about.value) }), { tone: "success" });
    emit("close");
  } catch (cause) {
    error.value = dependencyReason(adminProblem(cause));
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="shown" :title="say('exporting.title')" width="min(456px, calc(100vw - 32px))" class="deps-dialog" append-to-body :show-close="false" data-testid="ws-admin-cache-export-dialog">
    <div v-if="scoped && cache.entries" class="scope" data-testid="ws-admin-cache-export-scope">
      <span :id="`${uid}-scope`" class="scope__label">{{ say("exporting.scope.label") }}</span>
      <CacheScopes v-model="scope" :cache="cache" :scopes="['all', 'base', 'cache']" words="webServiceSettings.cache.exporting.scope" :label="say('exporting.scope.label')" :disabled="busy" />
    </div>
    <p v-if="!whole.entries" class="text">{{ say("exporting.empty") }}</p>
    <template v-else>
      <span class="scope__label">{{ say("kinds") }}</span>
      <CacheKinds v-model="kinds" :cache="cache" :scope="scope" :disabled="busy" />
      <p class="hint">{{ say("exporting.hint") }}</p>
    </template>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <template #footer>
      <div class="foot">
        <span v-if="whole.entries && kinds.length" class="about">{{ say("about", { size: sayBytes(t, String(locale), about) }) }}</span>
        <PgButton :variant="whole.entries ? 'outline' : 'solid'" @click="emit('close')">{{ whole.entries ? t("common.cancel") : say("importing.close") }}</PgButton>
        <PgButton v-if="whole.entries" variant="solid" :loading="busy" :disabled="!kinds.length" data-testid="ws-admin-cache-export-yes" @click="start">{{ say("exporting.yes") }}</PgButton>
      </div>
    </template>
  </el-dialog>
</template>

<style scoped>
.text {
  margin: 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

.scope {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 14px;
}

.scope__label {
  display: block;
  margin-bottom: 4px;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.hint,
.error {
  margin: 12px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.error {
  color: var(--pg-danger-text);
}

.foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

.about {
  align-self: center;
  margin-inline-end: auto;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-variant-numeric: tabular-nums;
}
</style>
