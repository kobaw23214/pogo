<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Close, FolderAdd, Lightning, Plus, Search } from "@/components/icons/lineIcons";
import { PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import type { StarterCard } from "@/api/types";
import { shortcutsApi, type ShortcutSnapshot, type ShortcutsView } from "@/api/shortcuts";
import type { InformationEntry } from "@/api/information";
import { useAgentPageContext } from "@/agent/page/context";
import { starterShortcutForCard } from "@/agent/starterShortcutProjection";
import PanelPills from "./PanelPills.vue";
import ShortcutsPanel from "./ShortcutsPanel.vue";
import StarterCards from "./StarterCards.vue";
import StarterDraftFooter from "./StarterDraftFooter.vue";
import InformationLibrary from "./studio/InformationLibrary.vue";

/**
 * The shortcuts sheet of the right panel (ui-details 47), built like the files
 * panel (25, 41): one 44-high bar with three pills — the Agent's own
 * shortcuts, the information library, the home page's cards — and the
 * buttons of the part on show; under it, that part. The library and the cards
 * are mounted the first time they are shown. Leaving a part asks the part
 * first when it holds an unsaved edit.
 */
const props = withDefaults(defineProps<{ agentId?: string; sessionId?: string | null; disabled?: boolean; active?: boolean; informationBusy?: boolean }>(), { agentId: "", sessionId: "", disabled: false, active: true, informationBusy: false });
const emit = defineEmits<{ insert: [shortcut: ShortcutSnapshot]; insertInformation: [entry: InformationEntry]; close: [] }>();
const { t } = useI18n();
// AgentView already provides this page to its descendants. The tab and dialog
// use the same refs and save hooks, including the Studio/global distinction.
const {
  starterCards, starters, canEditStarters, prepareStarterDraft, resetStarterDraft, saveStudioStarters, loadStarters, panels, isStudio,
  canSaveStarterDraft, savingStarterDraft, saveCurrentStarterDraft,
} = useAgentPageContext();
type Section = "private" | "information" | "cards";
const section = ref<Section>("private"), visitedInformation = ref(false), visitedCards = ref(false);
const privateSearch = ref(false), cardsSearch = ref(false);
const cardsQuery = ref(""), cardsError = ref(""), pickingCard = ref(false);
const cardsPanel = ref<InstanceType<typeof StarterCards> | null>(null), cardsSearchInput = ref<HTMLInputElement | null>(null);
let cardsReload: Promise<void> | undefined;
const privateView = ref<ShortcutsView | null>(null);
const information = ref<{ confirmLeave(): Promise<boolean> } | null>(null);
const privatePanel = ref<{ confirmLeave(): Promise<boolean>; openAdd?(parent?: string): void; addFolder?(parent?: string): void } | null>(null);
const privateSearchButton = ref<InstanceType<typeof PgIconButton> | null>(null), cardsSearchButton = ref<InstanceType<typeof PgIconButton> | null>(null);
let navigationSequence = 0, disposed = false, navigating = false;
const blocked = computed(() => props.disabled || props.informationBusy);
const folders = computed(() => privateView.value?.agent_id === (props.agentId || "") ? privateView.value.folders || [] : []);
const pills = computed(() => [
  { value: "private" as const, label: t("shortcuts.title") },
  { value: "information" as const, label: t("shortcutWorkspace.repositoryFolder") },
  { value: "cards" as const, label: t("shortcutWorkspace.cardsFolder") },
]);
const newItems = computed<PgMenuEntry[]>(() => {
  const shortcuts = privateView.value?.agent_id === (props.agentId || "") ? privateView.value.shortcuts.length : 0;
  return [
    { key: "shortcut", label: t("shortcutWorkspace.newShortcut"), icon: Lightning, disabled: !privateView.value || shortcuts >= 256 },
    { key: "folder", label: t("shortcutWorkspace.addFolder"), icon: FolderAdd, disabled: !privateView.value || folders.value.length >= 256 },
  ];
});
function receivedView(value: ShortcutsView) { if (!disposed && value.agent_id === (props.agentId || "")) privateView.value = value; }
async function leaveCurrent() {
  if (privatePanel.value && !await privatePanel.value.confirmLeave()) return false;
  return !(section.value === "information" && information.value && !await information.value.confirmLeave());
}
async function navigate(next: Section) {
  if (blocked.value || navigating || next === section.value || !pills.value.some(pill => pill.value === next)) return;
  const ticket = ++navigationSequence, agent = props.agentId, session = props.sessionId; navigating = true;
  try {
    if (!await leaveCurrent()) return;
    if (disposed || ticket !== navigationSequence || agent !== props.agentId || session !== props.sessionId || blocked.value) return;
    if (next === "information") visitedInformation.value = true;
    if (next === "cards") visitedCards.value = true;
    section.value = next;
  } finally { if (ticket === navigationSequence) navigating = false; }
}
async function close() {
  if (blocked.value || navigating) return;
  const ticket = ++navigationSequence, agent = props.agentId, session = props.sessionId; navigating = true;
  try { if (!await leaveCurrent()) return; if (!disposed && ticket === navigationSequence && agent === props.agentId && session === props.sessionId && !blocked.value) emit("close"); }
  finally { if (ticket === navigationSequence) navigating = false; }
}
function onNew(key: string) {
  if (blocked.value || navigating || section.value !== "private") return;
  if (key === "shortcut") privatePanel.value?.openAdd?.("");
  else if (key === "folder") privatePanel.value?.addFolder?.("");
}
/** Search was closed from its own row (Esc): focus goes back to the button that opened it. */
function searchClosed(part: "private" | "cards") {
  void nextTick(() => ((part === "private" ? privateSearchButton : cardsSearchButton).value?.$el as HTMLElement | undefined)?.focus());
}
function insertInformation(entry: InformationEntry) { if (!disposed && !navigating && !blocked.value && props.active && section.value === "information" && entry.kind !== "folder") emit("insertInformation", entry); }
function insertShortcut(value: ShortcutSnapshot) { if (!disposed && !navigating && !blocked.value && props.active && (section.value === "private" || section.value === "cards")) emit("insert", value); }
function newCard() { if (!blocked.value && !navigating && props.active && section.value === "cards" && canEditStarters.value) cardsPanel.value?.openAdd(); }
function cardsSaved() {
  const agent = props.agentId, ticket = navigationSequence;
  cardsError.value = "";
  cardsReload = Promise.all([loadStarters(), shortcutsApi.list(agent || "")]).then(([, view]) => { receivedView(view); }).catch(error => {
    if (!disposed && agent === props.agentId && ticket === navigationSequence) cardsError.value = t("shortcuts.loadFailed", { message: error instanceof Error ? error.message : String(error) });
  });
  return cardsReload;
}
async function pickCard(card: StarterCard, index = -1) {
  if (disposed || navigating || blocked.value || !props.active || section.value !== "cards" || pickingCard.value || card.panel) return;
  const agent = props.agentId, session = props.sessionId, ticket = navigationSequence;
  pickingCard.value = true; cardsError.value = "";
  try {
    // A just-saved row may precede the page refetch. Wait for it, then request
    // the current content-addressed IDs rather than reusing an old hash.
    await cardsReload;
    const view = await shortcutsApi.list(agent || "");
    if (disposed || agent !== props.agentId || session !== props.sessionId || ticket !== navigationSequence) return;
    const snapshot = starterShortcutForCard(card, index, starterCards.value, view);
    if (!snapshot) throw new Error(t("starterCards.referenceChanged"));
    insertShortcut(snapshot);
  } catch (error) {
    if (!disposed && agent === props.agentId && session === props.sessionId && ticket === navigationSequence) cardsError.value = t("shortcuts.loadFailed", { message: error instanceof Error ? error.message : String(error) });
  } finally { pickingCard.value = false; }
}
function closeCardsSearch() { cardsQuery.value = ""; cardsSearch.value = false; searchClosed("cards"); }
watch(cardsSearch, open => { if (open) void nextTick(() => cardsSearchInput.value?.focus()); else cardsQuery.value = ""; });
watch(() => props.agentId, () => { navigationSequence++; navigating = false; privateView.value = null; section.value = "private"; privateSearch.value = false; cardsSearch.value = false; cardsQuery.value = ""; cardsError.value = ""; cardsReload = undefined; });
onBeforeUnmount(() => { disposed = true; navigationSequence++; });
defineExpose({ navigate });
</script>
<template>
  <section class="shortcut-workspace" data-testid="shortcut-workspace" :aria-label="t('shortcuts.title')">
    <header class="head">
      <PanelPills id="shortcuts" :model-value="section" :pills="pills" :label="t('shortcutWorkspace.tabsLabel')" class="pills" @update:model-value="navigate" />
      <span class="gap" />
      <template v-if="section === 'private'">
        <PgIconButton ref="privateSearchButton" :size="28" :label="t('shortcutWorkspace.search')" :active="privateSearch" :aria-pressed="privateSearch" :disabled="blocked" data-testid="shortcuts-search-toggle" @click="privateSearch = !privateSearch"><Search /></PgIconButton>
        <PgMenu :items="newItems" :label="t('shortcutWorkspace.newMenu')" placement="bottom-end" @select="onNew">
          <template #trigger="{ props: bind }">
            <PgIconButton v-bind="bind" :size="28" :label="t('shortcutWorkspace.newMenu')" :tip="t('shortcutWorkspace.newShortcut')" :disabled="blocked || !privateView" data-testid="shortcut-new"><Plus /></PgIconButton>
          </template>
        </PgMenu>
      </template>
      <template v-else-if="section === 'cards'">
        <PgIconButton ref="cardsSearchButton" :size="28" :label="t('shortcutWorkspace.searchCards')" :active="cardsSearch" :aria-pressed="cardsSearch" :disabled="blocked" data-testid="shortcuts-search-toggle" @click="cardsSearch = !cardsSearch"><Search /></PgIconButton>
        <PgIconButton v-if="canEditStarters" :size="28" :label="t('starterCards.newCard')" :disabled="blocked || cardsPanel?.editing || cardsPanel?.saving" data-testid="starter-new" @click="newCard"><Plus /></PgIconButton>
      </template>
      <PgIconButton :size="28" :label="t('shortcuts.closePanel')" :disabled="blocked" data-testid="shortcuts-close" @click="close"><Close /></PgIconButton>
    </header>
    <div class="content">
      <ShortcutsPanel
        id="shortcuts-panel-private"
        ref="privatePanel"
        v-show="section === 'private'"
        v-model:search-open="privateSearch"
        role="tabpanel"
        aria-labelledby="shortcuts-tab-private"
        private-only
        :agent-id="agentId"
        :session-id="sessionId"
        :active="active && section === 'private'"
        :disabled="blocked"
        @view="receivedView"
        @insert="insertShortcut"
        @search-closed="searchClosed('private')"
      />
      <div v-if="visitedInformation" v-show="section === 'information'" id="shortcuts-panel-information" role="tabpanel" aria-labelledby="shortcuts-tab-information" class="workspace-information" data-testid="shortcut-information-folder"><InformationLibrary ref="information" picker :active="active && section === 'information'" :disabled="blocked" @select="insertInformation" /></div>
      <div
        v-if="visitedCards"
        id="shortcuts-panel-cards"
        v-show="section === 'cards'"
        class="workspace-cards"
        role="tabpanel"
        aria-labelledby="shortcuts-tab-cards"
      >
        <div v-if="cardsSearch" class="cards-search-row">
          <Search aria-hidden="true" />
          <input ref="cardsSearchInput" v-model="cardsQuery" type="search" :placeholder="t('starterCards.searchPlaceholder')" :aria-label="t('shortcutWorkspace.searchCards')" data-testid="shortcuts-search" @keydown.esc.stop.prevent="closeCardsSearch" />
          <PgIconButton :size="28" :label="t('shortcuts.clearSearch')" @click="closeCardsSearch"><Close /></PgIconButton>
        </div>
        <p v-if="cardsError" class="cards-error" role="alert">{{ cardsError }}</p>
        <div class="cards-content">
          <StarterCards
            :key="agentId"
            ref="cardsPanel"
            :cards="starterCards"
            :set="starters"
            :read-only="!canEditStarters"
            :on-save="isStudio && canEditStarters ? saveStudioStarters : undefined"
            :prepare-draft="prepareStarterDraft"
            :max-cards="isStudio ? 0 : undefined"
            :panels="isStudio ? undefined : panels"
            :agent-id="agentId || undefined"
            :query="cardsQuery"
            :disabled="blocked || !active || section !== 'cards'"
            :fallback="t(starterCards.length ? 'starterCards.pickHint' : 'starterCards.emptyShortcuts')"
            show-downloads
            @pick="pickCard"
            @saved="cardsSaved"
            @reset-draft="resetStarterDraft"
          />
        </div>
        <StarterDraftFooter
          class="cards-draft-foot"
          :has-cards="!!starterCards.length"
          :can-save-draft="canEditStarters ? canSaveStarterDraft : undefined"
          :saving-draft="savingStarterDraft"
          @save-draft="saveCurrentStarterDraft"
        />
        <footer class="cards-foot" data-testid="shortcuts-footer">{{ t('shortcutWorkspace.footerCards', { n: starterCards.length }, starterCards.length) }}</footer>
      </div>
    </div>
  </section>
</template>
<style scoped>
.shortcut-workspace { container: shortcut-workspace / inline-size; display: flex; flex-direction: column; height: 100%; min-height: 0; min-width: 0; color: var(--el-text-color-primary); background: var(--el-bg-color); }
/* The bar, as on 25 and 41: pills on the left, the part's buttons and close on the right. */
.head { flex: none; display: flex; align-items: center; gap: 4px; height: 44px; padding: 0 8px 0 12px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.head :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-secondary); }
.pills { min-width: 0; overflow: hidden; }
.gap { flex: 1 1 auto; }
.content { flex: 1 1 auto; min-width: 0; min-height: 0; display: flex; flex-direction: column; overflow: hidden; }
.content > .shortcuts-panel { flex: 1 1 auto; }

/* The information library brings its own search and tree (board 48); here it
   only fills the space under the bar. */
.workspace-information { flex: 1; min-height: 0; min-width: 0; display: flex; flex-direction: column; overflow: hidden; }
.workspace-information :deep(.information-library) { flex: 1 1 auto; }
.workspace-cards { flex: 1; min-width: 0; min-height: 0; display: flex; flex-direction: column; overflow: hidden; }
.cards-content { flex: 1; min-height: 0; overflow-y: auto; padding: 8px; }
.cards-draft-foot { flex: none; padding: 12px 8px; }
.cards-search-row { flex: none; display: flex; align-items: center; gap: 8px; height: 40px; padding: 0 8px 0 12px; border-bottom: 1px solid var(--el-border-color-extra-light); box-sizing: border-box; }
.cards-search-row > svg { flex: none; width: 16px; height: 16px; color: var(--el-text-color-secondary); }
.cards-search-row input { flex: 1; min-width: 0; height: 28px; padding: 0; border: 0; outline: 0; background: transparent; color: var(--el-text-color-primary); font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.cards-search-row input::placeholder { color: var(--el-text-color-placeholder); }
.cards-search-row:focus-within { box-shadow: inset 0 calc(-1 * 2px) 0 var(--pg-accent-line); }
.cards-error { margin: 0; padding: 8px 16px; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.cards-foot { flex: none; display: flex; align-items: center; height: 36px; padding: 0 16px; border-top: 1px solid var(--el-border-color-extra-light); box-sizing: border-box; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
@container shortcut-workspace (max-width: 460px) {
  .head { padding: 0 4px 0 8px; gap: 2px; }
  .head :deep(.pill) { padding: 0 8px; }
}
</style>
