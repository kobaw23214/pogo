<script setup lang="ts">
import { reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import "./configPanels.scss";
import { IconPlus } from "./icons";
import ModelTable from "./ModelTable.vue";
import ProviderCurlDialog from "./ProviderCurlDialog.vue";
import ProviderPanel from "./ProviderPanel.vue";
import RawConfigPanel from "./RawConfigPanel.vue";
import type { ModelServiceStore, ProviderRow } from "./useModelService";

/**
 * The Models page (ui-details 38): the providers, one to a row; the models
 * they serve; and, folded away, the file all of it is written to.
 *
 * Nothing here saves. Edits collect in the store, the page head counts them
 * and offers Save and Discard (ManageView, through the shell), and leaving
 * with edits pending asks first.
 */
const props = defineProps<{ store: ModelServiceStore }>();
const { t } = useI18n();
const { rows, parseError, addProvider, removeProvider } = props.store;

// Which providers are open. A page with one provider shows it open: there is
// nothing else to look at, and a first visit should not start with a click.
const open = reactive(new Set<number>());
let opened = false;
watch(
  () => rows.providers.length,
  (count) => {
    if (opened || !count) return;
    opened = true;
    if (count === 1) open.add(rows.providers[0].uid);
  },
  { immediate: true },
);

function toggle(p: ProviderRow) {
  if (open.has(p.uid)) open.delete(p.uid);
  else open.add(p.uid);
}

function add() {
  open.add(addProvider().uid);
}

function remove(p: ProviderRow) {
  open.delete(p.uid);
  removeProvider(p);
}

// A file the server cannot read still has its text: that is where it is fixed.
const rawOpen = ref(false);
watch(parseError, (broken) => {
  if (broken) rawOpen.value = true;
}, { immediate: true });

const requestDialog = ref<InstanceType<typeof ProviderCurlDialog> | null>(null);
function testModel(provider: ProviderRow, model: string, mode: "vision" | "metadata") {
  requestDialog.value?.open(provider, { model, mode });
}
</script>

<template>
  <div class="cfg-page">
    <p v-if="parseError" class="models-page__broken" role="alert">{{ t("modelSettings.rawBroken") }}</p>

    <section class="cfg-panel" data-anchor="providers" :aria-label="t('modelSettings.providers')">
      <div class="cfg-panel__head">
        <h2 class="cfg-panel__title">{{ t("modelSettings.providers") }}</h2>
        <span class="cfg-panel__count">{{ t("modelSettings.countOf", { n: rows.providers.length }) }}</span>
        <span class="cfg-space" />
        <PgButton data-testid="provider-add" @click="add"><template #icon><IconPlus /></template>{{ t("modelSettings.addProvider") }}</PgButton>
      </div>
      <div v-if="!rows.providers.length" class="cfg-empty">
        <p class="cfg-empty__title models-page__empty-title">{{ t("modelSettings.emptyProviders") }}</p>
        <p class="cfg-empty__body">{{ t("modelSettings.emptyProvidersBody") }}</p>
      </div>
      <ProviderPanel
        v-for="p in rows.providers"
        :key="p.uid"
        :provider="p"
        :store="store"
        :open="open.has(p.uid)"
        @toggle="toggle(p)"
        @remove="remove(p)"
        @add-provider="add"
        @preview-curl="requestDialog?.open(p, { mode: 'preview' })"
      />
    </section>

    <ModelTable :store="store" @test="testModel" />

    <RawConfigPanel v-model:open="rawOpen" :store="store" />

    <!-- The request preview with its tests: its own dialog, teleported to body. -->
    <ProviderCurlDialog ref="requestDialog" :store="store" />
  </div>
</template>

<style scoped>
.models-page__broken {
  margin: 0;
  color: var(--pg-danger-text);
}

.models-page__empty-title {
  margin-top: 0;
}
</style>
