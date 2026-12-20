<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { OpenExternal } from "@/components/icons/lineIcons";
import { serviceOpens, serviceStatus, type ServiceItem } from "@/components/web-services/model";
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import StatusDot from "@/components/web-services/StatusDot.vue";
import { useServiceWords } from "@/components/web-services/useServiceWords";

/**
 * The services a turn proposed a version of or opened, each as a card under
 * its answer (ui-details 54): a dot, the name, the language, the version and
 * how it is; "在面板里看" and "打开" at the right. A service the viewer's panel
 * does not have (another account's, in a group) has no card.
 */
const props = defineProps<{ ids: string[] }>();
const { t } = useI18n();
const panel = inject(webServicesPanelKey, null);
// The panel's place for what this names (ui-details 54); none where the page has no panel.
const show = inject(webServicesPanelKey, null)?.reveal ?? null;
const { language, versionWord, stateWord } = useServiceWords();
const cards = computed(() => props.ids.map(id => panel?.itemOf(`unit:${id}`)).filter((item): item is ServiceItem => !!item));
// What runs for a while only: whether it can be opened turns with the clock.
const now = ref(Date.now());
let clock: ReturnType<typeof setInterval> | undefined;
onMounted(() => { clock = setInterval(() => { now.value = Date.now(); }, 30_000); });
onBeforeUnmount(() => clearInterval(clock));
const line = (item: ServiceItem) => [language(item), item.version > 0 ? versionWord(item.versionLabel) : "", stateWord(item)].filter(Boolean).join(" · ");
</script>

<template>
  <ul v-if="cards.length" class="service-cards" data-testid="service-cards">
    <li v-for="item in cards" :key="item.id" class="service-card" :aria-label="t('webServiceSteps.cardService.label', { name: item.name, line: line(item) })">
      <StatusDot :tone="serviceStatus(item).dot" />
      <span class="service-card-words">
        <span class="service-card-name">{{ item.name }}</span>
        <span class="service-card-line">{{ line(item) }}</span>
      </span>
      <!-- In a narrow column the two go to a line of their own together. -->
      <span class="service-card-acts">
        <PgButton v-if="show" size="sm" data-testid="service-card-panel" @click="show({ kind: 'unit', id: item.id, tab: 'overview' })">{{ t("webServiceSteps.cardService.inPanel") }}</PgButton>
        <PgButton size="sm" variant="solid" data-testid="service-card-open" :disabled="!serviceOpens(item, now)" @click="panel?.open(item)"><OpenExternal class="service-card-icon" />{{ t("webServiceSteps.cardService.open") }}</PgButton>
      </span>
    </li>
  </ul>
</template>

<style scoped>
/* Board 54: 56 high, a frame of radius 12; the name 14/22 over the facts in the note size. */
.service-cards { display: flex; flex-direction: column; gap: 8px; margin: 12px 0 0; padding: 0; list-style: none; }
.service-card { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 10px; min-height: 56px; box-sizing: border-box; padding: 8px 12px 8px 14px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); }
.service-card-words { display: flex; flex-direction: column; flex: 1 1 10rem; min-width: 0; }
.service-card-name { font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 500; color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.service-card-line { font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.service-card-acts { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 8px; margin-left: auto; }
.service-card-icon { width: 14px; height: 14px; margin-right: 6px; }
</style>
