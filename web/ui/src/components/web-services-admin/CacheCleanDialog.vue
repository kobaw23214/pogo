<script setup lang="ts">
import { computed, ref, shallowRef, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { CacheScope, RepositoryKind } from "@/api/webDependencies";
import { PgButton, toast } from "@/components/base";
import { Warning } from "@/components/icons/lineIcons";
import CacheKinds from "./CacheKinds.vue";
import CacheScopes from "./CacheScopes.vue";
import "./depsDialog.scss";
import { adminProblem, dependencyReason } from "./adminProblem";
import { sayBytes, sayNames } from "./amounts";
import { amountIn, kindsIn } from "./cacheScope";
import type { DependenciesStore } from "./useDependencies";

/** Clearing the cache: which kinds, and how long nothing has asked for it; and
 *  where there is a base library, whether of it. Focus starts on 取消. */
const props = defineProps<{ open: boolean; store: DependenciesStore }>();
const emit = defineEmits<{ close: [] }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.cache.${key}`, params);

const DAY = 24 * 3600;
const CHOICES = [30 * DAY, 90 * DAY, 180 * DAY, 0] as const;

const uid = useId();
const shown = computed({ get: () => props.open, set: (on) => { if (!on && !busy.value) emit("close"); } });
const cache = computed(() => props.store.state.value!.cache);
/** The base library is cleared only when it is asked for. */
const scoped = computed(() => props.store.hasBase.value && !!cache.value.base_entries);
const scope = ref<CacheScope>("cache");
const whole = computed(() => amountIn(cache.value, scope.value));
const kinds = shallowRef<RepositoryKind[]>([]);
const unused = ref<number>(CHOICES[0]);
const busy = ref(false);
const error = ref("");
const cancel = ref<InstanceType<typeof PgButton> | null>(null);
const fill = () => { kinds.value = kindsIn(cache.value, scope.value).filter((row) => row.entries).map((row) => row.kind); };
watch(() => props.open, (now) => {
  error.value = "";
  if (!now) return;
  scope.value = "cache";
  fill();
  unused.value = CHOICES[0];
}, { immediate: true });
watch(scope, fill);

const label = (seconds: number) => (seconds ? t("webServiceSettings.cache.cleaning.days", { n: seconds / DAY }, seconds / DAY) : say("cleaning.all"));
/** Kinds without an address: what is cleared of them cannot be fetched again. */
const offline = computed(() => props.store.repositories.value.filter((row) => !row.url && kinds.value.includes(row.kind)).map((row) => t(`webServiceSettings.repos.name.${row.kind}`)));
/** The button says what goes: of the base library, or all of it. */
const yes = computed(() => say(scope.value === "base" ? "cleaning.yesBase" : scope.value === "all" ? "cleaning.yesAll" : "cleaning.yes"));

async function clean() {
  if (busy.value || !kinds.value.length) return;
  busy.value = true;
  error.value = "";
  try {
    const every = kinds.value.length === cache.value.kinds.length;
    const done = await props.store.api.clean({ ...(every ? {} : { kinds: kinds.value }), ...(unused.value ? { unused_seconds: unused.value } : {}), ...(scope.value !== "cache" ? { scope: scope.value } : {}) });
    toast(done.entries ? t("webServiceSettings.cache.cleaning.done", { n: done.entries, size: sayBytes(t, String(locale.value), done.bytes) }, done.entries) : say("cleaning.none"), { tone: "success" });
    void props.store.refresh();
    emit("close");
  } catch (cause) {
    error.value = say("cleaning.failed", { reason: dependencyReason(adminProblem(cause)) });
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="shown" :title="say('cleaning.title')" width="min(456px, calc(100vw - 32px))" class="deps-dialog" append-to-body :show-close="false" :close-on-click-modal="!busy" :close-on-press-escape="!busy" data-testid="ws-admin-cache-clean-dialog" @opened="cancel?.$el?.focus()">
    <div v-if="scoped" class="scope" data-testid="ws-admin-cache-clean-scope">
      <span :id="`${uid}-scope`" class="which__label">{{ say("cleaning.scope.label") }}</span>
      <CacheScopes v-model="scope" :cache="cache" :scopes="['cache', 'base', 'all']" words="webServiceSettings.cache.cleaning.scope" :label="say('cleaning.scope.label')" :disabled="busy" />
    </div>
    <p v-if="!whole.entries" class="text">{{ say("cleaning.none") }}</p>
    <template v-else>
      <span class="which__label is-block">{{ say("kinds") }}</span>
      <CacheKinds v-model="kinds" :cache="cache" :scope="scope" :disabled="busy" />
      <div class="which">
        <label :for="`${uid}-which`" class="which__label">{{ say("cleaning.unused") }}</label>
        <el-select :id="`${uid}-which`" v-model="unused" class="which__select" :disabled="busy" data-testid="ws-admin-cache-clean-which">
          <el-option v-for="seconds in CHOICES" :key="seconds" :value="seconds" :label="label(seconds)" />
        </el-select>
      </div>
      <p class="hint">{{ say(offline.length ? "cleaning.hintOffline" : "cleaning.hint") }}</p>
      <div v-if="scope !== 'cache' || offline.length" class="warns" data-testid="ws-admin-cache-clean-warns">
        <p v-if="scope !== 'cache'" class="warn" data-testid="ws-admin-cache-clean-base-warn"><Warning class="warn__mark" /><span>{{ say("cleaning.baseWarn") }}</span></p>
        <p v-if="offline.length" class="warn"><Warning class="warn__mark" /><span>{{ say("cleaning.offline", { names: sayNames(offline, String(locale), 4) }) }}</span></p>
      </div>
    </template>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <template #footer>
      <PgButton ref="cancel" :disabled="busy" @click="emit('close')">{{ t("common.cancel") }}</PgButton>
      <PgButton v-if="whole.entries" danger :loading="busy" :disabled="!kinds.length" data-testid="ws-admin-cache-clean-yes" @click="clean">{{ yes }}</PgButton>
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

.which__label.is-block {
  display: block;
  margin-bottom: 4px;
}

.which {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 12px;
  margin-top: 14px;
}

.which__label {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.which__select {
  flex: 1 1 180px;
  max-width: 240px;
}

.which__select :deep(.el-select__placeholder:not(.is-transparent)) {
  color: var(--el-text-color-primary);
}

.hint,
.error,
.warn {
  margin: 12px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.error {
  color: var(--pg-danger-text);
}

/* What cannot be had back, in one amber block (62). */
.warns {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 12px;
  padding: 10px 12px;
  border: 1px solid var(--el-color-warning-light-7);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
}

.warn {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin: 0;
  color: var(--pg-warning-text);
}

.warn__mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 2px;
}
</style>
