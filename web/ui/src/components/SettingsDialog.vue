<script setup lang="ts">
// Import order is cascade order here: the container's chrome, then the rules
// every settings page shares, then the pages with their own rules (see the
// note at the top of settings/settingsShared.scss).
import SettingsContainer from "./SettingsContainer.vue";
import { scrollMotion } from "@/agent/reducedMotion";
import "./settings/settingsShared.scss";
import { PgButton } from "@/components/base";
import { CONFIRM_CLASS } from "@/components/base/confirm";
import { vTip } from "@/components/base/tip";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { ElMessageBox } from "element-plus";
import { registerStudioNavigationGuard } from "@/agent/studioNavigation";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import McpExportDialog from "./McpExportDialog.vue";
import IconLibrarySettings from "./IconLibrarySettings.vue";
import { savePagesAtStake } from "./settings/leaveSave";
import SpillBrowser from "./SpillBrowser.vue";
import type { PlatformAgent } from "@/agent/platformTypes";
import MemoryPreferences from "./MemoryPreferences.vue";
import McpMonitorPanel from "./McpMonitorPanel.vue";
import AccountPage from "./settings/AccountPage.vue";
import AssistantPage from "./settings/AssistantPage.vue";
import AttachPage from "./settings/AttachPage.vue";
import McpClientPage from "./settings/McpClientPage.vue";
import McpServePage from "./settings/McpServePage.vue";
import ModelServicePage from "./settings/ModelServicePage.vue";
import PaneHead from "./settings/PaneHead.vue";
import SandboxPage from "./settings/SandboxPage.vue";
import StoragePage from "./settings/StoragePage.vue";
import WorkflowPage from "./settings/WorkflowPage.vue";
import WebServicesAdminPage from "./web-services-admin/WebServicesAdminPage.vue";
import { useAccountSettings } from "./settings/useAccountSettings";
import { useAssistantSettings } from "./settings/useAssistantSettings";
import { useAttachSettings } from "./settings/useAttachSettings";
import { useMcpSettings } from "./settings/useMcpSettings";
import { useModelService } from "./settings/useModelService";
import { explainSaveWarning } from "./settings/modelPresentation";
import { useSandboxSettings } from "./settings/useSandboxSettings";
import { useStorageSettings } from "./settings/useStorageSettings";
import { useWorkflowSettings } from "./settings/useWorkflowSettings";
import { useWebServicesPage } from "./web-services-admin/useWebServicesPage";
import { takeFillSeek } from "./web-services/missingDeps";
import {
  navShowsSheet,
  normalizeEmbeddedSection,
  sheetForSection,
  type SettingsSection,
  type SettingsSheet,
} from "./settingsSections";

// The settings shell: which page is showing, the nav that switches between
// them, the footer's save for the page on screen, and the guard that asks
// before unsaved edits are left behind. Each page is a component under
// ./settings/ and each store's state is a composable there; the shell owns the
// stores so a page's edits survive a visit to another page.
//
// Two ways in over the same pages: the fullscreen dialog (every page in one
// nav) and an embedded Studio module (one module's pages at a time).

const iconLibrary = ref<{ save(): Promise<void> } | null>(null);
const iconLibraryDirty = ref(false);

const props = defineProps<{ modelValue: boolean; embedded?: boolean; section?: SettingsSection; memoryAgentId?: string; memoryAgents?: PlatformAgent[] }>();
const emit = defineEmits<{
  "update:modelValue": [boolean];
  saved: [];
  // A cross-module link (skill monitor → MCP trace) needs the Studio sidebar
  // to switch modules: the parent answers by updating `section`.
  "navigate-section": [SettingsSection];
  // What the page on screen holds that is not saved yet. An embedding page
  // puts the count and the Save and Discard buttons in its own head and calls
  // savePending / discardPending (exposed below) when they are pressed.
  pending: [{ count: number; saving: boolean }];
}>();

const { t } = useI18n();

/** A warning the server returned with a save, in the page's words when it is
 *  one the page knows (modelPresentation.ts), else as the server wrote it. */
function warningText(text: string): string {
  const known = explainSaveWarning(text);
  return known ? t(`modelSettings.${known.key}`, known.params) : text;
}

const visible = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit("update:modelValue", v),
});

const modelStore = useModelService({
  onParseError: () => void goAnchor("config"),
  onSaved: () => emit("saved"),
});
const storageStore = useStorageSettings();
const sandboxStore = useSandboxSettings();
const assistantStore = useAssistantSettings();
const workflowStore = useWorkflowSettings();
const attachStore = useAttachSettings();
const accountStore = useAccountSettings();
const mcpStore = useMcpSettings();

const { configReady, loading, loadError, load, configDirty, lastEdited, rowsFromRaw, rawFullscreen, warnings, saving, save } = modelStore;
const { storage, prefsLoaded, storageDirty, storageError, storageLoading, storageSaving, loadStorage, saveStorage, spillBrowserVisible } = storageStore;
const { sandbox, sandboxDirty, sandboxError, sandboxLoading, sandboxSaving, loadSandbox, saveSandbox } = sandboxStore;
const { assistant, assistantDirty, assistantError, assistantLoading, assistantSaving, loadAssistant, saveAssistant } = assistantStore;
const { workflow, workflowDirty, workflowError, workflowLoading, workflowSaving, loadWorkflow, saveWorkflow } = workflowStore;
const { attachPolicy, attachDirty, attachError, attachLoading, attachSaving, loadAttach, saveAttach } = attachStore;
const { meAdmin, authReady, authLoading, authError, accountsReady, accountsLoading, accountsError, loadAuthMode } = accountStore;
const {
  mcpReady, mcpLoading, mcpError, mcpSaving, mcpSrvDirty, mcpSrvState,
  loadMCP, saveMCPServe, openMCPExport, mcpExportVisible, mcpExportMode, mcpExportList, mcpSrvSavedTokenEnv,
} = mcpStore;

// The dialog is a split layout, GitHub-settings shaped. Two sheets: the model
// service (providers, models and the raw file are three faces of one
// providers.json, so they live together in one scrolling sheet — the nav
// entries under that group are anchors into it, not page switches) and
// storage, which is a separate store. Anchors highlight by scroll position,
// the way a GitHub settings page's sections relate to its sidebar.
//
// Embedded (Studio module) mode reuses the same sheets one module at a time:
// the shell's sidebar owns the module level, this nav shows only the active
// module's subnavigation (see settingsSections.ts for the shared map).
const sheet = ref<SettingsSheet>("service");
const activeSection = computed<SettingsSection | null>(() =>
  normalizeEmbeddedSection(props.embedded, props.section),
);
function navShows(s: SettingsSheet): boolean {
  return navShowsSheet(s, activeSection.value);
}
// Read when its sheet is first on screen, and again each time it comes back.
const webServicesStore = useWebServicesPage({ active: () => visible.value && sheet.value === "websites" });
/** A part of the Web services page to show when it opens: the card of filling in, which a build's missing dependencies lead to. */
const webServicesSeek = ref("");
// An import that waits to be confirmed puts a dot on the tab (ui-details 62), so
// whether one waits is asked when the settings open, before the page is.
watch(visible, (now) => {
  if (now && navShows("websites") && !webServicesStore.dependencies.state.value) void webServicesStore.dependencies.refresh();
}, { immediate: true });
const mcpMonitorTrace = ref("");
const anchors = ["providers", "models", "config"] as const;
type Anchor = (typeof anchors)[number];
const anchor = ref<Anchor>("providers");
const paneEl = ref<HTMLElement | null>(null);
const memoryManager = ref<{ confirmLeave(): Promise<boolean> } | null>(null);
const memoryDirty = ref(false);

async function changeSheet(next: SettingsSheet) {
  if (sheet.value === "memory" && next !== "memory" && memoryDirty.value) {
    if (!(await memoryManager.value?.confirmLeave())) return;
  }
  sheet.value = next;
}

function onMemoryAutoChanged(on: boolean) {
  if (prefsLoaded.value) prefsLoaded.value.memory_auto = on;
}

async function goAnchor(a: Anchor) {
  if (sheet.value === "memory" && memoryDirty.value && !(await memoryManager.value?.confirmLeave())) return;
  sheet.value = "service";
  // Light the clicked entry now; the smooth scroll's scrollspy events converge
  // on the same anchor at the destination.
  anchor.value = a;
  // The form views must not show a world the raw editor already changed.
  if (a !== "config" && lastEdited.value === "raw") rowsFromRaw();
  void nextTick(() => {
    const pane = paneEl.value;
    const target = pane?.querySelector<HTMLElement>(`[data-anchor="${a}"]`);
    if (!pane || !target) return;
    // scrollIntoView also moves hidden ancestors and the document. Only
    // this pane owns the form's scroll position; Studio chrome stays put.
    const padding = Number.parseFloat(getComputedStyle(pane).paddingTop) || 0;
    const top = pane.scrollTop + target.getBoundingClientRect().top
      - pane.getBoundingClientRect().top - pane.clientTop - padding;
    pane.scrollTo({ top: Math.max(0, top), behavior: scrollMotion() });
  });
}

// Scrollspy: the last section whose top passed the fold is the current one.
// Called on the pane's scroll; a switch to the storage sheet leaves the last
// anchor alone so switching back restores it.
function onPaneScroll() {
  const pane = paneEl.value;
  if (!pane || sheet.value !== "service") return;
  // Bottom pinned: the last section can be shorter than the pane and never
  // reach the fold — hitting the floor means it.
  if (pane.scrollTop + pane.clientHeight >= pane.scrollHeight - 2) {
    anchor.value = anchors[anchors.length - 1];
    return;
  }
  // Rects, not offsetTop: offsetTop is measured from the nearest positioned
  // ancestor (the el-dialog, not this pane), and that fixed offset exceeds
  // the 48px fold — the old offsetTop math could never light a section the
  // scroll landed exactly on.
  const paneTop = pane.getBoundingClientRect().top;
  let current: Anchor = anchors[0];
  for (const a of anchors) {
    const el = pane.querySelector(`[data-anchor="${a}"]`) as HTMLElement | null;
    if (el && el.getBoundingClientRect().top - paneTop <= 48) current = a;
  }
  anchor.value = current;
}

// ── What is not saved yet ───────────────────────────────────────────────────
// Each page that holds edits back counts them (a field of a row, a row added
// or removed) and can drop them. The shell adds the counts up for the page on
// screen — which the Studio page head shows beside Save and Discard — and for
// everything a leave would lose, which is what the leave guard asks about.

const SAVING_SHEETS = ["service", "storage", "sandbox", "attach", "assistant", "workflows", "websites", "mcpServe"] as const;
type SavingSheet = (typeof SAVING_SHEETS)[number];

function changesOn(s: SettingsSheet): number {
  switch (s) {
    case "service":
      return modelStore.changeCount.value;
    case "storage":
      return storageStore.storageChangeCount.value;
    case "sandbox":
      return sandboxDirty.value ? 1 : 0;
    case "attach":
      return attachStore.attachChangeCount.value;
    case "assistant":
      return meAdmin.value && assistantDirty.value ? 1 : 0;
    case "workflows":
      return workflowStore.workflowChangeCount.value;
    case "mcpServe":
      return mcpStore.mcpSrvChangeCount.value;
    case "websites":
      return webServicesStore.changeCount.value;
    // These two keep their own state and say only whether it is dirty.
    case "icons":
      return iconLibraryDirty.value ? 1 : 0;
    case "memory":
      return memoryDirty.value ? 1 : 0;
    default:
      return 0;
  }
}

/** Every sheet a leave would take the user away from. */
function sheetsAtStake(): SettingsSheet[] {
  const all: SettingsSheet[] = ["service", "storage", "sandbox", "attach", "assistant", "workflows", "icons", "websites", "memory", "mcpServe"];
  return all.filter((s) => navShows(s));
}

function unsavedCount(): number {
  return sheetsAtStake().reduce((sum, s) => sum + changesOn(s), 0);
}

const savingNow = computed(() => {
  switch (sheet.value) {
    case "service":
      return saving.value;
    case "storage":
      return storageSaving.value;
    case "sandbox":
      return sandboxSaving.value;
    case "attach":
      return attachSaving.value;
    case "assistant":
      return assistantSaving.value;
    case "workflows":
      return workflowSaving.value;
    case "websites":
      return webServicesStore.saving.value;
    case "mcpServe":
      return mcpSaving.value;
    default:
      return false;
  }
});

function isSavingSheet(s: SettingsSheet): s is SavingSheet {
  return (SAVING_SHEETS as readonly string[]).includes(s);
}

/** Save what one page holds. A refusal shows on that page (its error line or a toast) and its edits stay. */
async function saveOn(s: SettingsSheet) {
  switch (s) {
    case "service":
      return save();
    case "storage":
      return saveStorage();
    case "sandbox":
      return saveSandbox();
    case "attach":
      return saveAttach();
    case "assistant":
      if (meAdmin.value) return saveAssistant();
      return;
    case "workflows":
      return saveWorkflow();
    case "mcpServe":
      return saveMCPServe();
    case "icons":
      return iconLibrary.value?.save();
    case "websites":
      return webServicesStore.save();
  }
}

/** Save what the page on screen holds. */
async function savePending() {
  if (isSavingSheet(sheet.value)) await saveOn(sheet.value);
}

/** Saves what every page at stake holds; true when all of it saved (settings/leaveSave.ts). */
function saveAtStake(): Promise<boolean> {
  return savePagesAtStake<SettingsSheet>({
    pages: sheetsAtStake(),
    changes: changesOn,
    save: saveOn,
    // The icon library reports its state by an event.
    settle: () => nextTick(),
    show: (s) => { sheet.value = s; },
  });
}

function discardOn(s: SettingsSheet) {
  switch (s) {
    case "service":
      return void modelStore.discard();
    case "storage":
      return storageStore.discardStorage();
    case "sandbox":
      return sandboxStore.discardSandbox();
    case "attach":
      return attachStore.discardAttach();
    case "assistant":
      return assistantStore.discardAssistant();
    case "workflows":
      return workflowStore.discardWorkflow();
    case "mcpServe":
      return mcpStore.discardMCPServe();
    case "websites":
      return webServicesStore.discard();
  }
}

/** Drop what the page on screen holds. */
function discardPending() {
  discardOn(sheet.value);
}

// Leaving with unsaved edits asks first, once, saying how many. Every way out
// routes through here — the Studio's navigation, the dialog's close button,
// X, Esc and the overlay — so none of them discards silently.
async function tryClose(done: () => void) {
  if (memoryDirty.value) {
    if (!(await memoryManager.value?.confirmLeave())) return;
    await nextTick();
  }
  const count = unsavedCount();
  if (!count) {
    done();
    return;
  }
  // Saving is the box's own answer — the solid button, where focus starts —
  // and it leaves once everything at stake has saved. Esc, X and a click
  // outside mean staying. Discarding is the other button and has to be chosen
  // (ui-details 27: a destructive answer is never the default).
  try {
    // The confirm box's look (base/confirm.ts) with its own two answers:
    // discarding is the red one.
    await ElMessageBox.confirm(t("studioShell.leaveBody", { count }, count), t("studioShell.leaveTitle"), {
      type: "",
      customClass: CONFIRM_CLASS,
      showClose: false,
      confirmButtonText: t("studioShell.leaveSave"),
      cancelButtonText: t("studioShell.leaveDiscard"),
      cancelButtonClass: `${CONFIRM_CLASS}__danger`,
      distinguishCancelAndClose: true,
    });
    // What did not save stays here, on its own page, and so does the user.
    if (await saveAtStake()) done();
  } catch (action) {
    if (action !== "cancel") return; // closed without choosing: stay
    // The page stays mounted behind the Studio's other modules: what was
    // given up must not be waiting there on the way back.
    for (const s of sheetsAtStake()) discardOn(s);
    done();
  }
}

// The handed-over access key and any half-filled account form close when the
// account sheet is left.
watch(sheet, (next) => {
  if (next !== "account") accountStore.leaveSheet();
});

// ── 打开与模块路由 / Open & module routing ────────────────────────────────────
function hasUnsavedChanges(): boolean {
  return unsavedCount() > 0;
}

async function confirmLeave(): Promise<boolean> {
  if (!visible.value) return true;
  let allowed = false;
  await tryClose(() => { allowed = true; });
  return allowed;
}

function preventDiscard(event: BeforeUnloadEvent) {
  if (props.embedded && visible.value && hasUnsavedChanges()) {
    event.preventDefault();
    event.returnValue = "";
  }
}

let unregisterNavigation: (() => void) | undefined;
onMounted(() => {
  if (props.embedded) {
    unregisterNavigation = registerStudioNavigationGuard(confirmLeave);
    window.addEventListener("beforeunload", preventDiscard);
    // The Skill monitor now lives on its own management page. Its "view this
    // trace in the MCP monitor" link parks the trace id here and navigates to
    // the MCP module; consume it once so the correlation survives the move.
    try {
      const trace = sessionStorage.getItem("pogo:skill-mcp-trace");
      if (trace) {
        mcpMonitorTrace.value = trace;
        sheet.value = "mcpMonitor";
        sessionStorage.removeItem("pogo:skill-mcp-trace");
      }
    } catch {
      // private mode etc. — arrive without the correlation, that is all.
    }
    // A build's "fill in dependencies" lands on that card of the Web services page.
    if (takeFillSeek()) {
      sheet.value = "websites";
      webServicesSeek.value = "fill";
    }
  }
});
onBeforeUnmount(() => {
  unregisterNavigation?.();
  window.removeEventListener("beforeunload", preventDiscard);
});

// The host draws Save and Discard for the page on screen; a page that saves
// each edit as it is made (the MCP connections, the account) reports nothing.
watch(
  () => ({ count: isSavingSheet(sheet.value) ? changesOn(sheet.value) : 0, saving: savingNow.value }),
  (now, was) => {
    if (!was || now.count !== was.count || now.saving !== was.saving) emit("pending", now);
  },
  { immediate: true },
);

defineExpose({ savePending, discardPending });

// The dialog loads every store on open, as it always has. A Studio embed is
// mounted already open (modelValue never moves false → true), so the load
// pass also runs immediately — and loads only the active module's stores:
// account and general never fetch unrelated privileged config to decide what
// to show; the per-sheet loaders and the auth-mode call are the same ones.
function loadSection(s: SettingsSection) {
  if (s === "models") void load();
  else if (s === "mcp") void loadMCP();
  else if (s === "account") loadAuthMode();
  else if (s === "memory") return; // The owner-scoped catalog needs no privileged config or live chat.
  else {
    loadAuthMode(false);
    void loadStorage();
    void loadSandbox();
    void loadAssistant();
    void loadWorkflow();
    void loadAttach();
  }
}

// Keep the navigation mounted while each sheet resolves its first real
// snapshot. A later refresh leaves the populated form in place.
const initialPaneLoading = computed(() => {
  if (sheet.value === "account") return (!authReady.value && authLoading.value)
    || (meAdmin.value && !accountsReady.value && (authLoading.value || accountsLoading.value));
  if (sheet.value === "mcp" || sheet.value === "mcpServe") return !mcpReady.value && mcpLoading.value;
  if (sheet.value === "storage") return !storage.value && storageLoading.value;
  if (sheet.value === "sandbox") return !sandbox.value && sandboxLoading.value;
  if (sheet.value === "assistant") return (!assistant.value && assistantLoading.value) || (!authReady.value && authLoading.value);
  if (sheet.value === "workflows") return !workflow.value && workflowLoading.value;
  if (sheet.value === "attach") return !attachPolicy.value && attachLoading.value;
  if (sheet.value === "websites") return !webServicesStore.ready.value && !webServicesStore.loadMessage.value;
  return false;
});
const initialPaneError = computed(() => {
  if (sheet.value === "account") return !authReady.value ? authError.value : meAdmin.value && !accountsReady.value ? authError.value || accountsError.value : "";
  if (sheet.value === "mcp" || sheet.value === "mcpServe") return !mcpReady.value ? mcpError.value : "";
  if (sheet.value === "storage") return !storage.value ? storageError.value : "";
  if (sheet.value === "sandbox") return !sandbox.value ? sandboxError.value : "";
  if (sheet.value === "assistant") return !authReady.value ? authError.value : !assistant.value ? assistantError.value : "";
  if (sheet.value === "workflows") return !workflow.value ? workflowError.value : "";
  if (sheet.value === "attach") return !attachPolicy.value ? attachError.value : "";
  if (sheet.value === "websites") return webServicesStore.loadMessage.value;
  return "";
});
function retryPane() {
  if (sheet.value === "account") void loadAuthMode();
  else if (sheet.value === "mcp" || sheet.value === "mcpServe") void loadMCP();
  else if (sheet.value === "storage") void loadStorage();
  else if (sheet.value === "sandbox") void loadSandbox();
  else if (sheet.value === "assistant") {
    if (!authReady.value) void loadAuthMode(false);
    if (!assistant.value) void loadAssistant();
  }
  else if (sheet.value === "workflows") void loadWorkflow();
  else if (sheet.value === "attach") void loadAttach();
  else if (sheet.value === "websites") void webServicesStore.load();
}

// Lives at the end of setup on purpose: immediate: true runs this during
// setup, and the loaders below touch refs declared throughout the file.
watch(
  visible,
  (v) => {
    if (!v) {
      rawFullscreen.value = false;
      spillBrowserVisible.value = false;
      return;
    }
    if (activeSection.value) {
      sheet.value = sheetForSection(sheet.value, activeSection.value);
      loadSection(activeSection.value);
      return;
    }
    sheet.value = "service";
    anchor.value = "providers";
    void load();
    void loadStorage();
    void loadSandbox();
    void loadAssistant();
    void loadWorkflow();
    void loadAttach();
    void loadMCP();
    void loadAuthMode();
  },
  { immediate: true },
);

// Studio's sidebar switches modules by changing `section`. The sheet follows
// unless it already belongs to the new module — the trace handoff from the
// relocated Skill monitor sets mcpMonitor before the section arrives, so the
// aligned section must keep that target rather than resetting to the first.
watch(activeSection, (s, prev) => {
  if (!s || !visible.value) return;
  sheet.value = sheetForSection(sheet.value, s);
  if (s !== prev) loadSection(s);
});
</script>

<template>
  <SettingsContainer
    v-model="visible"
    :embedded="embedded"
    :footer-visible="!embedded"
    :title="t('settingsDialog.title')"
    :before-close="tryClose"
  >
    <!-- Loading replaces only a pane with nothing on it yet. Once a file is
         on screen, re-loads refresh in place rather than tearing it down. -->
    <div v-if="(!embedded || activeSection === 'models') && !configReady && loading" role="status" :aria-label="t('common.loading')" aria-busy="true"><StudioEntrySkeleton area="settings" /></div>
    <div v-else-if="(!embedded || activeSection === 'models') && !configReady && loadError">
      <p class="note bad" role="alert">{{ t("settingsDialog.loadFailed") }}{{ loadError }}</p>
      <PgButton size="sm" @click="load">{{ t('common.retry') }}</PgButton>
    </div>
    <template v-else>
      <!-- A re-load failed with the previous file still showing: say so above
           the pane instead of replacing it. -->
      <div v-if="(!embedded || activeSection === 'models') && loadError" class="note bad">{{ t("settingsDialog.loadFailed") }}{{ loadError }}</div>
      <!-- GitHub-settings shaped: the nav is an index of pages grouped by
           concern; the pane is one page at a time with its own header. -->
      <div class="settings-split">
        <nav v-if="activeSection !== 'account' && activeSection !== 'memory' && activeSection !== 'models'" class="settings-nav" :aria-label="t('settingsCoverage.settingsNavigation')">
          <!-- The service group's entries are anchors into its one sheet; the
               storage entry is a sheet of its own. Visually one list. -->
          <!-- Embedded in Studio, the shell's sidebar owns the module level,
               so each group below shows only while its module is active. -->
          <template v-if="navShows('service')">
            <div class="nav-group">{{ t("settingsDialog.navModelService") }}</div>
            <button
              class="nav-item"
              :class="{ on: sheet === 'service' && anchor === 'providers' }"
              :aria-current="sheet === 'service' && anchor === 'providers'"
              @click="goAnchor('providers')"
            >
              <span>{{ t("settingsDialog.providers") }}</span>
              <span v-if="configDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
            <button
              class="nav-item"
              :class="{ on: sheet === 'service' && anchor === 'models' }"
              :aria-current="sheet === 'service' && anchor === 'models'"
              @click="goAnchor('models')"
            >
              <span>{{ t("settingsDialog.modelSelection") }}</span>
              <span v-if="configDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
            <button
              class="nav-item"
              :class="{ on: sheet === 'service' && anchor === 'config' }"
              :aria-current="sheet === 'service' && anchor === 'config'"
              @click="goAnchor('config')"
            >
              <span>{{ t("settingsDialog.configFile") }}</span>
              <span v-if="configDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
          </template>
          <template v-if="navShows('storage')">
            <div class="nav-group">{{ t("settingsDialog.navWorkspace") }}</div>
            <button
              class="nav-item"
              :class="{ on: sheet === 'storage' }"
              :aria-current="sheet === 'storage'"
              @click="changeSheet('storage')"
            >
              <span>{{ t("settingsDialog.storage") }}</span>
              <span v-if="storageDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
            <button
              class="nav-item"
              :class="{ on: sheet === 'sandbox' }"
              :aria-current="sheet === 'sandbox'"
              @click="changeSheet('sandbox')"
            >
              <span>{{ t("settingsDialog.sandbox") }}</span>
              <span v-if="sandboxDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
            <button
              class="nav-item"
              :class="{ on: sheet === 'attach' }"
              :aria-current="sheet === 'attach'"
              @click="changeSheet('attach')"
            >
              <span>{{ t("settingsDialog.attach") }}</span>
              <span v-if="attachDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
            <button
              class="nav-item"
              :class="{ on: sheet === 'assistant' }"
              :aria-current="sheet === 'assistant'"
              @click="changeSheet('assistant')"
            >
              <span>{{ t("assistantMode.modeAssistant") }}</span>
              <span v-if="meAdmin && assistantDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
            <button
              class="nav-item"
              :class="{ on: sheet === 'workflows' }"
              :aria-current="sheet === 'workflows'"
              @click="changeSheet('workflows')"
            >
              <span>{{ t("settingsDialog.workflows") }}</span>
              <span v-if="workflowDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
            <button class="nav-item" :class="{ on: sheet === 'icons' }" :aria-current="sheet === 'icons'" @click="changeSheet('icons')">
              <span>{{ t('iconLibrary.title') }}</span><span v-if="iconLibraryDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
          </template>
          <template v-if="navShows('websites')">
            <button class="nav-item" :class="{ on: sheet === 'websites' }" :aria-current="sheet === 'websites'" @click="changeSheet('websites')" data-testid="website-settings-open">
              <span>{{ t('webServiceSettings.title') }}</span>
              <span v-if="webServicesStore.changeCount.value" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
              <span v-else-if="webServicesStore.dependencies.waiting.value" class="dirty-dot is-waiting" role="img" :aria-label="t('webServiceSettings.cache.waitingDot')" v-tip="t('webServiceSettings.cache.waitingDot')" data-testid="website-settings-waiting" />
            </button>
          </template>
          <template v-if="navShows('memory')">
            <div class="nav-group">{{ t('memoryPanel.preferencesTitle') }}</div>
            <button class="nav-item" :class="{ on: sheet === 'memory' }" :aria-current="sheet === 'memory'" @click="changeSheet('memory')" data-testid="memory-settings-open">
              <span>{{ t('memoryPanel.preferencesTitle') }}</span>
              <span v-if="memoryDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
          </template>
          <template v-if="navShows('account')">
            <div class="nav-group">{{ t("settingsDialog.navAccount") }}</div>
            <button
              class="nav-item"
              :class="{ on: sheet === 'account' }"
              :aria-current="sheet === 'account'"
              @click="changeSheet('account')"
            >
              <span>{{ t("settingsDialog.accountSecurity") }}</span>
            </button>
          </template>
          <!-- mcp.json's two sections are two pages: connecting out (the card
               wall and its edit form) and serving others. -->
          <template v-if="navShows('mcp')">
            <div class="nav-group">{{ t("settingsDialog.navMCP") }}</div>
            <button
              class="nav-item"
              :class="{ on: sheet === 'mcp' }"
              :aria-current="sheet === 'mcp'"
              @click="changeSheet('mcp')"
            >
              <span>{{ t("mcpSettings.tabConnections") }}</span>
            </button>
            <button
              class="nav-item"
              :class="{ on: sheet === 'mcpServe' }"
              :aria-current="sheet === 'mcpServe'"
              @click="changeSheet('mcpServe')"
            >
              <span>{{ t("mcpSettings.tabServe") }}</span>
              <span v-if="mcpSrvDirty" class="dirty-dot" v-tip="t('settingsDialog.unsavedDot')" />
            </button>
            <button
              class="nav-item"
              :class="{ on: sheet === 'mcpMonitor' }"
              :aria-current="sheet === 'mcpMonitor'"
              @click="mcpMonitorTrace = ''; changeSheet('mcpMonitor')"
            >
              <span>{{ t("mcpSettings.tabCalls") }}</span>
            </button>
          </template>
          <!-- Embedded mode pins this sheet's action to the tab row's right
               end, so it stays put while the pane scrolls; its save is in the
               Studio page head with every other page's. The fullscreen dialog
               keeps both in the section head below. -->
          <div v-if="embedded && sheet === 'mcpServe'" class="nav-actions">
            <PgButton size="sm" :disabled="!mcpReady" @click="openMCPExport('serve')">{{ t("settingsDialog.mcpExportServe") }}</PgButton>
          </div>
        </nav>

        <div ref="paneEl" class="settings-pane form-body" @scroll.passive="onPaneScroll">
          <div v-if="initialPaneLoading" class="pane-page" role="status" :aria-label="t('common.loading')" aria-busy="true">
            <StudioEntrySkeleton area="form" style="padding: 0" />
          </div>
          <div v-else-if="initialPaneError" class="pane-page">
            <p class="note bad" role="alert">{{ initialPaneError }}</p>
            <PgButton size="sm" @click="retryPane">{{ t('common.retry') }}</PgButton>
          </div>
          <!-- ── 模型服务:接口 / 模型 / 配置文件,一份 providers.json 的三个视图 ── -->
          <!-- 模型服务:接口 / 模型 / 配置文件,一份 providers.json 的三个视图 -->
          <ModelServicePage v-else-if="sheet === 'service'" :store="modelStore" />

          <StoragePage v-else-if="sheet === 'storage'" :store="storageStore" :me-admin="meAdmin" />

          <!-- ── 账户：修改登录密码（模式感知：token 部署显示说明而非表单） ── -->
          <MemoryPreferences
            v-else-if="sheet === 'memory'"
            ref="memoryManager"
            :active="visible && sheet === 'memory'"
            :initial-agent-id="memoryAgentId"
            :agents="memoryAgents"
            @dirty-change="memoryDirty = $event"
            @auto-change="onMemoryAutoChanged"
          />
          <AccountPage v-else-if="sheet === 'account'" :store="accountStore" />

          <!-- 沙箱：OS 级约束的运行期开关 -->
          <SandboxPage v-else-if="sheet === 'sandbox'" :store="sandboxStore" />

          <!-- 附件:上传白名单的组开关,前后端共用一份列表 -->
          <AttachPage v-else-if="sheet === 'attach'" :store="attachStore" :embedded="embedded" />

          <AssistantPage v-else-if="sheet === 'assistant'" :store="assistantStore" :me-admin="meAdmin" />

          <!-- Workflows: how long one execution of an Agent workflow may run -->
          <WorkflowPage v-else-if="sheet === 'workflows'" :store="workflowStore" />

          <!-- mcp.json's two sections are two pages: connecting out, and serving others. -->
          <McpClientPage v-else-if="sheet === 'mcp'" :store="mcpStore" />
          <McpServePage v-else-if="sheet === 'mcpServe'" :store="mcpStore" :embedded="embedded" :active="visible" />

          <section v-else-if="sheet === 'mcpMonitor'" class="pane-page monitor-page">
            <PaneHead :title="t('mcpSettings.tabCalls')" />
            <McpMonitorPanel :active="visible && sheet === 'mcpMonitor'" :initial-trace-id="mcpMonitorTrace" />
          </section>

          <!-- Which types of service there are, and what builds and services may use -->
          <WebServicesAdminPage v-else-if="sheet === 'websites'" :store="webServicesStore" :seek="webServicesSeek" @sought="webServicesSeek = ''" />

          <IconLibrarySettings ref="iconLibrary" v-show="sheet === 'icons'" :active="visible && sheet === 'icons'" @dirty="iconLibraryDirty = $event" />

          <ul v-if="warnings.length" class="warnings">
            <li v-for="(wn, i) in warnings" :key="i">{{ warningText(wn) }}</li>
          </ul>
        </div>
      </div>
    </template>

    <template #footer>
      <el-button v-if="!embedded" @click="tryClose(() => (visible = false))">{{ t("common.close") }}</el-button>
      <!-- Every writable sheet saves from the same place: right of Close in
           the footer, one shape of button, instead of a save pinned to each
           section's header. The button reflects its sheet's own state —
           loading, and disabled when there is nothing loaded (or, for the
           allowlist, nothing changed) to save. -->
      <el-button
        v-if="sheet === 'service'"
        type="primary"
        :loading="saving"
        :disabled="loading || !!loadError"
        @click="save"
      >
        {{ t("common.save") }}
      </el-button>
      <el-button
        v-else-if="sheet === 'storage'"
        type="primary"
        :loading="storageSaving"
        :disabled="!storage"
        @click="saveStorage"
      >
        {{ t("common.save") }}
      </el-button>
      <el-button
        v-else-if="sheet === 'sandbox'"
        type="primary"
        :loading="sandboxSaving"
        :disabled="!sandbox"
        @click="saveSandbox"
      >
        {{ t("common.save") }}
      </el-button>
      <el-button
        v-else-if="sheet === 'attach'"
        type="primary"
        :loading="attachSaving"
        :disabled="!attachPolicy || !attachDirty"
        @click="saveAttach"
      >
        {{ t("common.save") }}
      </el-button>
      <el-button
        v-else-if="sheet === 'assistant' && meAdmin"
        type="primary"
        :loading="assistantSaving"
        :disabled="assistantLoading || !assistantDirty || assistantStore.invalid.value"
        @click="saveAssistant"
      >
        {{ t("common.save") }}
      </el-button>
      <el-button
        v-else-if="sheet === 'workflows'"
        type="primary"
        :loading="workflowSaving"
        :disabled="!workflow"
        @click="saveWorkflow"
      >
        {{ t("common.save") }}
      </el-button>
      <el-button
        v-else-if="sheet === 'websites'"
        type="primary"
        :loading="webServicesStore.saving.value"
        :disabled="!webServicesStore.changeCount.value"
        @click="webServicesStore.save"
      >
        {{ t("common.save") }}
      </el-button>
    </template>
  </SettingsContainer>

  <SpillBrowser v-if="meAdmin" v-model="spillBrowserVisible" :root="storage?.dir ?? ''" />

  <!-- The MCP export dialog: one component behind both entries (client sheet
       and serving sheet); fed only with the saved config/server_state. -->
  <McpExportDialog
    v-model="mcpExportVisible"
    :mode="mcpExportMode"
    :servers="mcpExportList"
    :serve-state="mcpSrvState"
    :serve-token-env="mcpSrvSavedTokenEnv"
  />
</template>
