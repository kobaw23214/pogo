<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { ElMessage } from "element-plus";
import { Icon } from "@iconify/vue/offline";
import StarterIconPicker from "./studio/StarterIconPicker.vue";
import { ChevronLeft, ChevronRight, Close, Download, Edit, Plus, Upload } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import type { PanelInfo, StarterCard, Starters } from "@/api/types";
import { starterSample } from "@/components/starterSample";
import { openerIconName, starterIconFor } from "@/components/starterIcons";
// An opening suggestion is not drawn with a mark that only says "AI" (starterIcons.ts).
const iconFor = (name?: string) => starterIconFor(openerIconName(name));
import InlineComposer from "@/components/InlineComposer.vue";
import type { OfficeReferenceSnapshot } from "@/api/types";
import OfficeReferenceDialog from "./OfficeReferenceDialog.vue";
import ShortcutReferenceDialog from "@/components/ShortcutReferenceDialog.vue";
import { saveHomepageStarters, type ShortcutSnapshot } from "@/api/shortcuts";
import { notifyStarterShortcutsChanged } from "@/agent/shortcutSources";
import { composerDisplayText, type ComposerPart } from "@/agent/composerParts";
import { cloneStarterDraft, prepareStableStarterDraft, starterCardComposerParts, starterDraftHasContent, starterDraftTitle, type PrepareStarterDraft, type StarterDraft } from "@/components/starterCardDraft";

// The empty conversation, which is the one screen where a general-purpose agent
// looks identical to every other one. A blank input signals infinite
// possibility and zero direction at the same time; a handful of concrete
// openings is what turns "ask me anything" into "here is what I am for".
//
// The content is the deployment's (a skill's starters.json), never pogo's:
// this component knows how to draw a card and nothing about what the cards say.
// The editor is the override layer: each card offers edit/delete, the toolbar
// adds / imports / samples — the browser pane's shortcut-card grammar. The
// first save writes the user set (POGO_STARTERS_FILE), which then wins over
// the skill's; `set` carries the followups through so editing cards never
// drops them.
const props = defineProps<{
  heading?: string;
  cards: StarterCard[];
  fallback: string;
  // The full effective set (heading/send/followups included), for saves.
  set?: Starters | null;
  // Registered dock panels, for the panel action's picker. Selection-only:
  // the server skips cards naming unregistered panels, so a typed name would
  // be a dead card the dialog helped build.
  panels?: PanelInfo[];
  // Agent-owned starters persist onto the Agent definition, not the global
  // file: onSave takes the whole card list and the caller owns the write
  // (AgentView PATCHes the Agent). readOnly stays for viewers without the
  // admin grant.
  readOnly?: boolean;
  // The picker dialog also exposes downloads to viewers without edit rights.
  showDownloads?: boolean;
  onSave?: (cards: StarterCard[]) => Promise<void>;
  prepareDraft?: PrepareStarterDraft;
  agentId?: string;
  // Kept for restricted deployments; omitted or 0 means no count cap.
  maxCards?: number;
  query?: string;
  disabled?: boolean;
}>();

const emit = defineEmits<{ pick: [card: StarterCard, index?: number]; saved: []; resetDraft: [] }>();

const { t } = useI18n();

// ── Editing ─────────────────────────────────────────────────────────────────
// Edits work on a local copy; a save is one PUT of the whole set, so the
// server file is never mid-edit. The copy resyncs whenever the effective set
// changes (reload after save, skill swap).
const working = ref<StarterCard[]>([...props.cards]);
watch(
  () => props.cards,
  (cs) => {
    working.value = [...cs];
  },
  { immediate: true },
);

const saving = ref(false);

// ── Pagination ───────────────────────────────────────────────────────────────
// Nine per page, with columns adapting to the container. Past that the cards
// stop being a glance, but a set may keep growing, so it pages instead of scrolling:
// arrows plus a page indicator. Falls back to the last valid page when the
// set shrinks.
const PAGE_SIZE = 9;
const page = ref(1);
// Keep the saved occurrence index through filtering and paging: duplicate
// titles and prompts still refer to the right starter shortcut.
const filteredCards = computed(() => {
  const query = (props.query || "").trim().toLocaleLowerCase();
  return working.value.map((card, index) => ({ card, index })).filter(({ card }) => !query
    || [card.title, card.label, card.prompt, card.parts?.length ? composerDisplayText(starterCardComposerParts(card)) : ""].some(text => text?.toLocaleLowerCase().includes(query)));
});
const pageCount = computed(() => Math.max(1, Math.ceil(filteredCards.value.length / PAGE_SIZE)));
const pagedCards = computed(() => {
  const from = (page.value - 1) * PAGE_SIZE;
  return filteredCards.value.slice(from, from + PAGE_SIZE);
});
watch(() => props.query, () => { page.value = 1; });
watch(pageCount, (n) => {
  if (page.value > n) page.value = n;
});

function pickCard(card: StarterCard, index: number) {
  if (!props.disabled && !saving.value) emit("pick", card, index);
}

async function persistSet(cards: StarterCard[]) {
  if (props.onSave) await props.onSave(cards);
  else {
    const next = { heading: props.set?.heading, send: props.set?.send, cards, followups: props.set?.followups };
    if (props.set?.revision) await saveHomepageStarters(next, props.set.revision);
    else await api.saveStarters(next);
  }
  // A parent's refetch can lag the save receipt. Commit the returned list now,
  // then allow that authoritative refetch to reconcile it without resetting page.
  working.value = [...cards];
  notifyStarterShortcutsChanged(props.agentId || "");
}

async function saveSet(cards: StarterCard[]): Promise<boolean> {
  if (props.readOnly || props.disabled || saving.value) return false;
  saving.value = true;
  try {
    await persistSet(cards);
    ElMessage.success(t("starterCards.saved"));
    emit("saved");
    return true;
  } catch (err) {
    ElMessage.error(t("starterCards.saveFailed", { msg: (err as Error).message }));
    return false;
  } finally {
    saving.value = false;
  }
}

function removeCard(i: number) {
  void saveSet(working.value.filter((_, j) => j !== i));
}

// ── The edit dialog ─────────────────────────────────────────────────────────

const cardCap = computed(() => props.maxCards ? props.maxCards : Number.POSITIVE_INFINITY);

const editing = ref(false);
watch(editing, open => { if (!open) emit("resetDraft"); }, { flush: "sync" });
const editIndex = ref(-1); // -1 = adding
const form = ref({
  title: "",
  label: "",
  icon: "",
  kind: "prompt" as "prompt" | "panel",
  prompt: "",
  panel: "",
  parts: [] as ComposerPart[],
  inputLayout: "top" as "top" | "inline",
});
const saveError = ref("");
const shortcutPreview = ref<ShortcutSnapshot | null>(null);
const officePreview = ref<OfficeReferenceSnapshot | null>(null);
function activateReference(part: ComposerPart) {
  if (part.type === "office") officePreview.value = JSON.parse(JSON.stringify(part.office));
  if (part.type === "shortcut") shortcutPreview.value = { id: part.shortcutId, title: part.title, content: part.text, ...(part.icon ? { icon: part.icon } : {}), ...(part.language ? { language: part.language } : {}), ...(part.parts ? { parts: JSON.parse(JSON.stringify(part.parts)) } : {}) };
}

function openAdd(draft?: StarterDraft) {
  if (props.readOnly || props.disabled || saving.value || working.value.length >= cardCap.value) return;
  if (!draft) emit("resetDraft");
  editIndex.value = -1;
  const detached = cloneStarterDraft(draft ?? { parts: [], inputLayout: "top" });
  form.value = { title: draft ? starterDraftTitle(detached) : "", label: "", icon: "", kind: "prompt", prompt: composerDisplayText(detached.parts), panel: "", ...detached };
  saveError.value = "";
  editing.value = true;
}

function openEdit(i: number) {
  if (props.readOnly || props.disabled || saving.value) return;
  emit("resetDraft");
  const c = working.value[i];
  editIndex.value = i;
  form.value = {
    title: c.title,
    label: c.label ?? "",
    icon: c.icon ?? "",
    kind: c.parts?.length || c.prompt ? "prompt" : "panel",
    prompt: c.prompt ?? "",
    panel: c.panel ?? "",
    parts: starterCardComposerParts(c),
    inputLayout: c.input_layout ?? "top",
  };
  saveError.value = "";
  editing.value = true;
}

function cancelEdit() {
  if (saving.value) return;
  editing.value = false;
}
watch(() => props.readOnly, value => { if (value) editing.value = false; });

const formError = computed(() => {
  const f = form.value;
  if (!f.title.trim()) return t("starterCards.errTitle");
  if (f.title.trim().length > 40) return t("starterCards.errTitleLong");
  if (f.kind === "prompt" && !starterDraftHasContent(f)) return t("starterCards.errAction");
  if (f.kind === "panel" && !f.panel.trim()) return t("starterCards.errAction");
  if (working.value.length >= cardCap.value && editIndex.value === -1) return t("starterCards.errMax", { n: cardCap.value });
  return "";
});

async function submitForm() {
  if (props.readOnly || props.disabled || formError.value || saving.value) return;
  const f = form.value;
  const draft = cloneStarterDraft(f);
  saving.value = true;
  saveError.value = "";
  try {
    const prepared = f.kind === "prompt" ? await (props.prepareDraft ? props.prepareDraft(draft) : prepareStableStarterDraft(draft)) : null;
    const card: StarterCard = {
      title: f.title.trim(),
      ...(f.label.trim() ? { label: f.label.trim() } : {}),
      ...(f.icon ? { icon: f.icon } : {}),
      ...(prepared ? { prompt: prepared.prompt || composerDisplayText(draft.parts), parts: prepared.parts, input_layout: prepared.input_layout } : { panel: f.panel.trim() }),
    };
    const next = [...working.value];
    const index = editIndex.value;
    if (index >= 0) next[index] = card;
    else next.push(card);
    await persistSet(next);
    const visibleIndex = filteredCards.value.findIndex(row => row.index === (index >= 0 ? index : next.length - 1));
    page.value = Math.floor(Math.max(0, visibleIndex) / PAGE_SIZE) + 1;
    editing.value = false;
    ElMessage.success(t("starterCards.saved"));
    emit("saved");
  } catch (err) {
    saveError.value = t("starterCards.saveFailed", { msg: (err as Error).message });
    // The mixed prompt and metadata stay in this dialog for an explicit retry.
  } finally {
    saving.value = false;
  }
}

// ── Import / sample ─────────────────────────────────────────────────────────

const fileInput = ref<HTMLInputElement | null>(null);

function pickImport() {
  if (props.readOnly) return;
  fileInput.value?.click();
}

async function onImportFile(e: Event) {
  if (props.readOnly) return;
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = ""; // allows picking the same file again after a failure
  if (!file) return;
  const text = await file.text().catch(() => "");
  let parsed: { heading?: string; cards?: StarterCard[] };
  try {
    parsed = JSON.parse(text);
  } catch {
    ElMessage.error(t("starterCards.importBadFile"));
    return;
  }
  if (!Array.isArray(parsed.cards)) {
    ElMessage.error(t("starterCards.importNoCards"));
    return;
  }
  saving.value = true;
  try {
    // An owned set (onSave) keeps its owner's heading — only the card list
    // travels; the file's heading applies to the global set alone.
    if (props.onSave) await props.onSave(parsed.cards);
    else {
      const next = {
        heading: typeof parsed.heading === "string" && parsed.heading ? parsed.heading : props.set?.heading,
        send: props.set?.send,
        cards: parsed.cards,
        followups: props.set?.followups,
      };
      if (props.set?.revision) await saveHomepageStarters(next, props.set.revision);
      else await api.saveStarters(next);
    }
    working.value = [...parsed.cards];
    notifyStarterShortcutsChanged(props.agentId || "");
    page.value = 1;
    ElMessage.success(t("starterCards.imported", { n: parsed.cards.length }));
    emit("saved");
  } catch (err) {
    ElMessage.error(t("starterCards.saveFailed", { msg: (err as Error).message }));
  } finally {
    saving.value = false;
  }
}

function downloadJSON(payload: unknown, filename: string) {
  const blob = new Blob([JSON.stringify(payload, null, 2)], { type: "application/json" });
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = filename;
  a.click();
  URL.revokeObjectURL(a.href);
}

function exportCards() {
  // Export the entire saved set, not just the current page, in the same
  // shape accepted by import. Keep heading/send/followups for a round trip.
  downloadJSON({
    heading: props.set?.heading ?? props.heading,
    send: props.set?.send,
    cards: working.value,
    followups: props.set?.followups,
  }, "starters.json");
}

function downloadSample() {
  // A fixed template rather than the live set: the sample is what a person who
  // has never seen the format starts from, and the built-in 20-card set (10
  // medium, 10 complex, 3 driving the browser) is a better starting point than
  // whatever happens to be on screen. Export is the separate live-set action.
  const payload = { note: t("starterCards.sampleNote"), ...starterSample };
  downloadJSON(payload, "starters.sample.json");
}

defineExpose({ openAdd, editing, saving });
</script>

<template>
  <div class="starters" data-testid="starter-cards">
    <p class="heading">
      {{ heading || fallback }}
    </p>
    <div v-if="filteredCards.length" class="cards">
      <div v-for="{ card: c, index } in pagedCards" :key="index" class="card-wrap">
        <button class="card" type="button" v-tip="[c.title, c.label].filter(Boolean).join('\n')" :disabled="saving || disabled" @click="pickCard(c, index)">
          <span class="card-icon-slot" aria-hidden="true"><Icon v-if="iconFor(c.icon)" class="card-icon" :icon="iconFor(c.icon)!" width="16" /></span>
          <span class="card-title">{{ c.title }}</span>
          <span v-if="c.label" class="card-label">{{ c.label }}</span>
        </button>
        <button
          v-if="!readOnly"
          class="fab edit"
          type="button"
          :disabled="saving || disabled"
          v-tip="t('starterCards.edit')"
          :aria-label="`${t('starterCards.edit')}：${c.title}`"
          @click.stop="openEdit(index)"
        >
          <el-icon><Edit /></el-icon>
        </button>
        <button
          v-if="!readOnly"
          class="fab del"
          type="button"
          :disabled="saving || disabled"
          v-tip="t('common.delete')"
          :aria-label="`${t('common.delete')}：${c.title}`"
          @click.stop="removeCard(index)"
        >
          <el-icon><Close /></el-icon>
        </button>
      </div>
    </div>
    <p v-else-if="query?.trim() && working.length" class="none">{{ t('shortcutWorkspace.noMatch', { query: query.trim() }) }}</p>
    <p v-else-if="!readOnly" class="none">{{ t("starterCards.none") }}</p>
    <!-- The pager only exists when there is more than one page; a single page
         of nine or fewer is just the grid. -->
    <nav v-if="pageCount > 1" class="pager" data-testid="starter-pager" :aria-label="t('starterCards.pagination')">
      <button type="button" class="page-btn" :disabled="page <= 1 || saving || disabled" v-tip="t('starterCards.prevPage')" :aria-label="t('starterCards.prevPage')" data-testid="starter-prev" @click="page--">
        <el-icon><ChevronLeft /></el-icon>
      </button>
      <span class="page-of">{{ t("starterCards.pageOf", { cur: page, total: pageCount }) }}</span>
      <button
        class="page-btn"
        type="button"
        :disabled="page >= pageCount || saving || disabled"
        v-tip="t('starterCards.nextPage')"
        :aria-label="t('starterCards.nextPage')"
        data-testid="starter-next"
        @click="page++"
      >
        <el-icon><ChevronRight /></el-icon>
      </button>
    </nav>
    <!-- Shared by the shortcuts tab and dialog, above the heading and grid. -->
    <div v-if="!readOnly || showDownloads" class="toolbar">
      <button v-if="!readOnly" class="tool" data-testid="starter-add" :disabled="saving || disabled || working.length >= cardCap" @click="openAdd()">
        <el-icon><Plus /></el-icon>
        <span>{{ t("starterCards.add") }}</span>
      </button>
      <button v-if="!readOnly" class="tool" data-testid="starter-import" :disabled="saving || disabled" @click="pickImport">
        <el-icon><Upload /></el-icon>
        <span>{{ t("starterCards.import") }}</span>
      </button>
      <button class="tool" data-testid="starter-export" :disabled="saving || disabled || !working.length" @click="exportCards">
        <el-icon><Download /></el-icon>
        <span>{{ t("starterCards.export") }}</span>
      </button>
      <button class="tool" data-testid="starter-sample" :disabled="disabled" @click="downloadSample">
        <el-icon><Download /></el-icon>
        <span>{{ t("starterCards.sample") }}</span>
      </button>
      <span v-if="saving" class="busy">{{ t("common.loading") }}</span>
      <input
        v-if="!readOnly"
        ref="fileInput"
        type="file"
        accept="application/json,.json"
        style="display: none"
        @change="onImportFile"
      />
    </div>

    <el-dialog
      v-model="editing"
      :title="editIndex >= 0 ? t('starterCards.editTitle') : t('starterCards.add')"
      width="min(820px, calc(100vw - 32px))"
      append-to-body
      :close-on-click-modal="!saving"
      :close-on-press-escape="!saving"
      :show-close="!saving"
      class="sc-edit-dialog"
      data-testid="starter-edit-dialog"
    >
      <el-form class="starter-edit-form" label-position="top" :disabled="saving || disabled || readOnly" @submit.prevent>
        <el-form-item class="starter-title-field" :label="t('starterCards.fTitle')" :error="formError && !form.title.trim() ? formError : ''">
          <el-input v-model="form.title" maxlength="40" data-testid="starter-form-title" :placeholder="t('starterCards.fTitlePh')" />
        </el-form-item>
        <el-form-item class="starter-label-field" :label="t('starterCards.fLabel')">
          <el-input v-model="form.label" maxlength="30" :placeholder="t('starterCards.fLabelPh')" />
        </el-form-item>
        <el-form-item v-if="form.kind === 'prompt'" class="starter-prompt-field" :label="t('starterCards.fPrompt')">
          <InlineComposer
            v-model="form.parts"
            class="starter-prompt-editor"
            :disabled="saving || disabled || readOnly"
            :submit-on-enter="false"
            data-testid="starter-form-prompt"
            :placeholder="t('starterCards.fPromptPh')"
            :aria-label="t('starterCards.fPrompt')"
            @activate-reference="activateReference"
          />
          <p v-if="form.parts.some(part => part.type !== 'text')" class="prompt-hint">{{ t("starterCards.referenceHint") }}</p>
        </el-form-item>
        <el-form-item class="starter-icon-field" :label="t('starterCards.fIcon')">
          <StarterIconPicker v-model="form.icon" module="starters" :label="t('starterCards.fIcon')" :disabled="saving || disabled || readOnly" />
        </el-form-item>
        <el-form-item v-if="panels?.length || form.kind === 'panel'" class="starter-kind-field" :label="t('starterCards.fKind')">
          <el-radio-group v-model="form.kind">
            <el-radio value="prompt">{{ t("starterCards.kindPrompt") }}</el-radio>
            <!-- No registered panels, no panel action: offering it would build
                 a card the server skips anyway. -->
            <el-radio value="panel" :disabled="!(panels ?? []).length">{{ t("starterCards.kindPanel") }}</el-radio>
          </el-radio-group>
        </el-form-item>
        <!-- Pick-only: the server skips cards naming unregistered panels, so a
             typable name would be a dead card the dialog helped build. The
             schema keeps `at` (deep links stay importable via JSON); the
             dialog just doesn't offer it. -->
        <el-form-item v-if="form.kind === 'panel'" class="starter-panel-field" :label="t('starterCards.fPanel')">
          <el-select
            v-model="form.panel"
            class="panel-select"
            filterable
            :placeholder="t('starterCards.fPanelPh')"
          >
            <el-option v-for="p in panels ?? []" :key="p.name" :value="p.name" :label="p.name" />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <p v-if="saveError" role="alert" class="save-error" data-testid="starter-save-error">{{ saveError }}</p>
        <el-button :disabled="saving" @click="cancelEdit">{{ t("common.cancel") }}</el-button>
        <el-button type="primary" :disabled="!!formError || saving || disabled || readOnly" :loading="saving" data-testid="starter-form-save" @click="submitForm">
          {{ t("common.save") }}
        </el-button>
      </template>
    </el-dialog>
    <OfficeReferenceDialog v-model="officePreview" /><ShortcutReferenceDialog v-model="shortcutPreview" />
  </div>
</template>

<style scoped lang="scss">
.starters {
  container-name: starter-cards;
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  align-items: center;
  min-width: 0;
  gap: 18px;
  padding: 0 0 4px;
}

/* Match the dialog's other fields: a select that stayed inline-width beside
   full-width inputs reads as the odd one out. */
.panel-select {
  width: 100%;
}

.heading {
  align-self: flex-start;
  margin: 0;
  font-size: var(--pg-font-aux);
  font-weight: 400;
  line-height: 1.6;
  letter-spacing: -0.2px;
  color: var(--el-text-color-secondary);
  text-align: left;
}

/* Nine cards per page at every width; the shared container sets the columns. */
.cards {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
  width: 100%;
}

.card-wrap {
  position: relative;
  min-width: 0;
}

.card {
  // Keep all five rows (icon, three title lines and label) the same size.
  // Short cards reserve the title space instead of changing the grid rhythm.
  display: grid;
  grid-template-rows: 18px 57px 16px;
  align-items: start;
  gap: 6px;
  box-sizing: border-box;
  height: 133px;
  min-height: 133px;
  width: 100%;
  padding: 14px;
  text-align: left;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  cursor: pointer;
  transition:
    border-color var(--pg-dur-fast) var(--pg-ease), background var(--pg-dur-fast) var(--pg-ease), box-shadow var(--pg-dur-fast) var(--pg-ease), transform var(--pg-dur-fast) var(--pg-ease);

  /* Lifts rather than only tinting: these are the only cards in the app that are
     entirely a click target, and the movement is what says so. */
  &:hover {
    border-color: var(--pg-accent-line);
    box-shadow: var(--el-box-shadow-light);
    transform: translateY(-1px);
  }

  &:active {
    transform: translateY(0);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

.card-icon-slot {
  display: flex;
  align-items: center;
  height: 18px;
  color: var(--pg-accent-text);
}

.card-title {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 3;
  line-clamp: 3;
  min-width: 0;
  max-height: 57px;
  overflow: hidden;
  overflow-wrap: anywhere;
  font-size: 0.8125rem;
  font-weight: 550;
  line-height: 1.1875rem;
  color: var(--el-text-color-primary);
}

.card-label {
  min-width: 0;
  overflow-wrap: anywhere;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--pg-font-note);
  line-height: 1rem;
  color: var(--el-text-color-secondary);
}

/* Keep edit and delete visible on every card, including without a pointer. */
.fab {
  position: absolute;
  top: -7px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border: 0;
  border-radius: 50%;
  background: var(--el-bg-color);
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  cursor: pointer;
  box-shadow: var(--el-box-shadow-lighter);
  padding: 0;

  &:hover {
    color: var(--el-bg-color);
  }
}

.fab.edit {
  left: -7px;

  &:hover {
    background: var(--pg-accent-text);
  }
}

.fab.del {
  right: -7px;

  &:hover {
    background: var(--pg-danger-text);
  }
}

.none {
  margin: 0;
  font-size: 0.75rem;
  color: var(--el-text-color-placeholder);
}

.pager {
  order: -1;
  position: sticky;
  top: 0;
  z-index: 2;
  margin-top: -8px;
  box-shadow: 0 2px 5px rgb(0 0 0 / 4%);
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  justify-content: center;
  flex: 0 0 auto;
  padding: 8px 0;
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color-overlay);
}

.page-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-secondary);
  font-size: 0.8125rem;
  cursor: pointer;
  padding: 0;
  transition:
    color var(--pg-transition),
    border-color var(--pg-transition);

  &:hover:not(:disabled) {
    color: var(--pg-accent-text);
    border-color: var(--el-color-primary);
  }

  &:disabled {
    opacity: 0.4;
    cursor: default;
  }
}

.page-of {
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
  font-variant-numeric: tabular-nums;
}

.toolbar {
  order: -2;
  display: flex;
  align-items: center;
  width: 100%;
  justify-content: flex-start;
  gap: 8px;
  flex-wrap: wrap;
}

.tool {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 34px;
  padding: 6px 12px;
  border: 1px dashed var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: 0.75rem;
  cursor: pointer;
  transition:
    color var(--pg-transition),
    border-color var(--pg-transition);

  &:hover:not(:disabled) {
    color: var(--pg-accent-text);
    border-color: var(--el-color-primary);
  }

  &:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }
}

[data-testid="starter-add"] {
  border-style: solid;
  border-color: var(--pg-accent-line);
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
}

@container starter-cards (max-width: 720px) {
  .cards { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}

@container starter-cards (max-width: 440px) {
  .cards { grid-template-columns: minmax(0, 1fr); }
}

.busy {
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
}

.starter-prompt-editor {
  padding: 14px 16px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-blank);

  :deep(.inline-composer-document) {
    min-height: 220px;
    max-height: min(42dvh, 400px);
    font-size: 0.875rem;
    line-height: 1.8;
  }

  &:focus-within { border-color: var(--el-color-primary); }
}
.prompt-hint, .save-error { margin: 6px 0 0; font-size: 0.75rem; line-height: 1.6; }
.prompt-hint { color: var(--el-text-color-secondary); }
.save-error { margin: 0 0 8px; text-align: left; overflow-wrap: anywhere; color: var(--pg-danger-text); }
</style>

<style lang="scss">
/* Unscoped: the dialog teleports to body (append-to-body). */
.sc-edit-dialog {
  margin-top: 4vh;
  margin-top: 4dvh;
  max-height: 92vh;
  max-height: 92dvh;
  display: flex;
  flex-direction: column;
  padding: 24px;
  border-radius: var(--pg-radius-bubble);

  .el-dialog__header { margin-right: 24px; padding-bottom: 20px; }
  .el-dialog__title { font-size: 1.1875rem; font-weight: 600; }
  .el-dialog__body { min-height: 0; overflow-y: auto; padding: 0 2px; }
  .el-dialog__footer {
    flex: 0 0 auto;
    margin-top: 8px;
    padding-top: 18px;
    border-top: 1px solid var(--el-border-color-lighter);
  }
  .starter-edit-form {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    column-gap: 20px;
    align-items: start;
  }
  .el-form-item { min-width: 0; margin-bottom: 20px; }
  .el-form-item__label { padding-bottom: 8px; font-weight: 550; }
  .starter-prompt-field, .starter-icon-field { grid-column: 1 / -1; }
  .el-radio-group {
    flex-wrap: wrap;
  }

  .icon-picker {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    width: 100%;
    /* Fifty tiles plus "no icon" would stretch the dialog past the viewport;
       the picker scrolls on its own instead. */
    max-height: 120px;
    overflow-y: auto;
    padding: 4px;
  }

  .icon-tile {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 34px;
    height: 34px;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: var(--pg-radius-control);
    background: var(--el-fill-color-blank);
    color: var(--el-text-color-secondary);
    cursor: pointer;
    padding: 0;
    transition:
      color var(--pg-transition),
      border-color var(--pg-transition),
      background var(--pg-transition);

    &:hover {
      color: var(--pg-accent-text);
      border-color: var(--el-color-primary-light-5);
    }

    &.on {
      color: var(--pg-accent-text);
      border-color: var(--el-color-primary);
      background: var(--el-color-primary-light-9);
    }
  }

  /* "No icon": a crossed circle, the shape every UI reads as "off". */
  .icon-slash {
    width: 16px;
    height: 16px;
    border: 1.6px solid currentColor;
    border-radius: 50%;
    position: relative;

    &::after {
      content: "";
      position: absolute;
      left: 50%;
      top: -2.5px;
      bottom: -2.5px;
      width: 1.6px;
      background: currentColor;
      transform: translateX(-50%) rotate(45deg);
    }
  }
}

@media (max-width: 560px) {
  .sc-edit-dialog {
    margin-top: 12px;
    max-height: calc(100dvh - 24px);
    padding: 18px;
    border-radius: var(--pg-radius-card);

    .starter-edit-form { grid-template-columns: minmax(0, 1fr); }
    .el-form-item { margin-bottom: 16px; }
    .starter-prompt-editor .inline-composer-document { min-height: 180px; }
    .icon-picker { max-height: 100px; }
  }
}
</style>
