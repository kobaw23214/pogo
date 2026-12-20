<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import BuildLimitsCard from "./BuildLimitsCard.vue";
import DependencyCacheCard from "./DependencyCacheCard.vue";
import DependencyFillCard from "./DependencyFillCard.vue";
import DependencyNotices from "./DependencyNotices.vue";
import EgressCard from "./EgressCard.vue";
import MaintenanceCard from "./MaintenanceCard.vue";
import RepositoriesCard from "./RepositoriesCard.vue";
import RuntimeTypesCard from "./RuntimeTypesCard.vue";
import SaveLine from "./SaveLine.vue";
import ServiceLimitsCard from "./ServiceLimitsCard.vue";
import { askFill } from "./seekCard";
import { useEgressAdmin, type EgressAdminStore } from "./useEgressAdmin";
import type { WebServicesPageStore } from "./useWebServicesPage";

/**
 * Settings › Web services (ui-details 55): which types this platform has, where
 * the dependencies of builds come from, and what builds and services may use.
 * From what is only read down to what is seldom changed; saving is the
 * settings' own (36), with what it would do to running services said beside the
 * page's name.
 */
const props = defineProps<{
  store: WebServicesPageStore;
  /** A card to show at once: "fill", which a build's missing dependencies lead to. */
  seek?: string;
  /** What services may reach outside: read here, each time the page is shown, where it is not given. */
  egress?: EgressAdminStore;
}>();
const emit = defineEmits<{ sought: [] }>();
const { t } = useI18n();
const { policy, dependencies, fill, network } = props.store;
const { state, types } = policy;
// Where Web services are set up; a server from before has no such card (404), and the page is as it was.
const egress = props.egress ?? useEgressAdmin({ active: () => !!state.value });

/**
 * Show the card that was asked for once it is there (showSoughtCard), and what this machine
 * missed with it: that list is read after the card shows, and its download is what the focus
 * goes to. A page without the card (no dependency proxy) stays at its top.
 */
const root = ref<HTMLElement | null>(null);
let ringAway: (() => void) | undefined;
watch(
  () => [props.seek, dependencies.known.value, dependencies.state.value, fill.problems.value] as const,
  async ([seek, known, , missed]) => {
    if (seek !== "fill") return;
    await nextTick();
    const card = root.value?.querySelector<HTMLElement>('[data-testid="ws-admin-fill"]');
    if (!card || !root.value) {
      if (known) emit("sought"); // it has none
      return;
    }
    if (missed === null) return; // not read yet (a list that cannot be read is read as none)
    ringAway?.();
    // 64: the card's ring, and the focus on what is pressed first there.
    ringAway = askFill(root.value);
    emit("sought");
  },
  { immediate: true },
);
onBeforeUnmount(() => ringAway?.());
</script>

<template>
  <section ref="root" class="ws-admin" data-testid="ws-admin">
    <SaveLine :store="store" />
    <div class="ws-admin__cards">
      <RuntimeTypesCard :store="policy" />
      <template v-if="dependencies.known.value && !dependencies.off.value">
        <!-- 55, 62: the three cards of dependencies under a heading of their own. -->
        <header class="ws-admin__group" data-testid="ws-admin-deps">
          <h3 class="ws-admin__group-title">{{ t("webServiceSettings.deps.title") }}</h3>
          <p class="ws-admin__group-hint">{{ t("webServiceSettings.deps.hint") }}</p>
        </header>
        <DependencyNotices :store="dependencies" :types="types" />
        <template v-if="dependencies.state.value">
          <RepositoriesCard :store="dependencies" />
          <DependencyCacheCard :store="dependencies" />
          <DependencyFillCard :store="fill" :types="types" />
        </template>
      </template>
      <BuildLimitsCard v-if="state?.build_limits" :store="policy" />
      <ServiceLimitsCard v-if="state" :store="policy" />
      <EgressCard v-if="state && egress.known.value && !egress.off.value" :store="egress" />
      <MaintenanceCard v-if="network.known.value && !network.off.value" :store="network" />
    </div>
  </section>
</template>

<style scoped>
.ws-admin {
  /* The settings pane owns scrolling; the page keeps its natural height. */
  flex: 0 0 auto;
  width: 100%;
  max-width: 968px;
  color: var(--el-text-color-primary);
}

.ws-admin__cards {
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding-top: 20px;
}

/* The heading of a group of cards, with a line under it (55). */
.ws-admin__group {
  margin-top: 8px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--el-border-color-light);
}

.ws-admin__group-title {
  margin: 0;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-body);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}

.ws-admin__group-hint {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

/* A field reached by Tab is not left under the line at the top. */
.ws-admin__cards :deep(:is(button, input, [tabindex])) {
  scroll-margin-top: 80px;
}

/* The card a link led to: a ring that fades. */
.ws-admin__cards :deep(.ws-card[tabindex="-1"]) {
  outline: none;
  transition: box-shadow 0.6s ease;
}

.ws-admin__cards :deep(.ws-card.is-sought) {
  box-shadow: 0 0 0 2px var(--el-color-primary);
}

@media (prefers-reduced-motion: reduce) {
  .ws-admin__cards :deep(.ws-card[tabindex="-1"]) {
    transition: none;
  }
}
</style>
