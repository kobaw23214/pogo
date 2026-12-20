<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Plus, Refresh, Search, Sliders, ChevronRight, Edit, Delete, Layers } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import type { ManagedMemoryNoteInput, ManagedMemoryScope, MemoryNote, MemoryNoteType } from "@/api/types";
import { randomUUID } from "@/utils/uuid";
import ConfirmDialog from "./ConfirmDialog.vue";
import MarkdownView from "./MarkdownView.vue";
import MemoryConsolidation from "./MemoryConsolidation.vue";
import MemoryHistory from "./MemoryHistory.vue";
import StudioEntrySkeleton from "./studio/StudioEntrySkeleton.vue";

const props = defineProps<{ active: boolean; initialAgentId?: string }>();
const emit = defineEmits<{ "dirty-change": [dirty: boolean]; "auto-change": [enabled: boolean] }>();
const { t, locale } = useI18n();
const scopes = ref<ManagedMemoryScope[]>([]);
const scopeFilter = ref("");
const typeFilter = ref<"all" | MemoryNoteType>("all");
const search = ref("");
const selectedKey = ref("");
const loading = ref(false);
const loadError = ref("");
const catalogReady = ref(false);
// Awaiting a leave guard can precede the request. Keep the first frame in
// the loading layout until the catalog has supplied real values.
const initialLoading = computed(() => props.active && !catalogReady.value && !loadError.value);
const notice = ref<{ kind: "success" | "error"; text: string } | null>(null);
const editing = ref(false);
const creating = ref(false);
const draftScope = ref("");
const draftPath = ref("");
const draft = ref("");
const draftType = ref<MemoryNoteType>("project");
const draftDescription = ref("");
const originalDescription = ref("");
const originalContent = ref("");
const originalType = ref<MemoryNoteType>("project");
const originalModified = ref("");
const conflicted = ref(false);
const conflictRefreshed = ref(false);
const saving = ref(false);
const deleting = ref(false);
const autoSaving = ref(false);
const autoGenerate = ref(false);
// The automatic consolidation (MemoryConsolidation.vue shows its proposals).
const consolidateOn = ref(false);
const consolidateSaving = ref(false);
const autoEditable = ref(false);
const leaveConfirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
let loadGeneration = 0;
let lifetime = 0;
let alive = true;

const busy = computed(() => saving.value || deleting.value || autoSaving.value || consolidateSaving.value);
const dirty = computed(() => editing.value && (creating.value
  ? !!(draft.value.trim() || draftDescription.value.trim())
  : draft.value !== originalContent.value || draftType.value !== originalType.value || draftDescription.value !== originalDescription.value));
watch([dirty, busy], ([changed, pending]) => emit("dirty-change", changed || pending), { immediate: true });
type Entry = { key: string; scope: ManagedMemoryScope; note: MemoryNote };
function noteKey(scopeId: string, path: string) { return JSON.stringify([scopeId, path]); }
const entries = computed<Entry[]>(() => scopes.value.flatMap(scope => scope.notes.map(note => ({
  key: noteKey(scope.id, note.path), scope, note,
}))));
const selectedScope = computed(() => scopes.value.find(scope => scope.id === scopeFilter.value));
const filtered = computed(() => {
  const query = search.value.trim().toLocaleLowerCase(locale.value);
  return entries.value.filter(entry => (!scopeFilter.value || entry.scope.id === scopeFilter.value)
    && (typeFilter.value === "all" || entry.note.type === typeFilter.value)
    && (!query || `${title(entry.note)}\n${entry.note.description ?? ""}\n${entry.note.path}\n${entry.note.content}\n${scopeLabel(entry.scope)}`.toLocaleLowerCase(locale.value).includes(query)))
    .sort((a, b) => (Date.parse(b.note.modified) || 0) - (Date.parse(a.note.modified) || 0)
      || title(a.note).localeCompare(title(b.note), locale.value));
});
const selected = computed(() => entries.value.find(entry => entry.key === selectedKey.value) ?? null);
// Keep the reader on a visible result. Filtering must never discard an open draft.
watch([filtered, editing], ([items, inEditor]) => {
  if (!inEditor && !items.some(entry => entry.key === selectedKey.value)) {
    selectedKey.value = items[0]?.key ?? "";
  }
});
const editScope = computed(() => scopes.value.find(scope => scope.id === draftScope.value));
const latestStored = computed(() => editScope.value?.notes.find(note => note.path === draftPath.value) ?? null);
const writableScopes = computed(() => scopes.value.filter(scope => scope.writable));
const noteTypes: MemoryNoteType[] = ["user", "feedback", "project", "reference"];
function defaultSelection() {
  return (filtered.value.find(entry => entry.scope.id === scopeFilter.value) ?? filtered.value[0])?.key ?? "";
}

function title(note: MemoryNote): string {
  const lines = note.content.split(/\r?\n/).map(line => line.trim()).filter(Boolean);
  const heading = lines.find(line => /^#{1,6}\s+\S/.test(line));
  const text = (heading ?? lines[0] ?? note.path.replace(/\.md$/, "")).replace(/^#{1,6}\s+/, "").replace(/[*_`]/g, "");
  return text.length > 100 ? `${text.slice(0, 100)}…` : text;
}
function cardTitle(note: MemoryNote): string {
  return /^\s*#{1,6}\s+\S/.test(note.content) ? title(note) : note.description || title(note);
}
function scopeLabel(scope: ManagedMemoryScope): string {
  if (scope.scope === "user") return t("memoryPanel.personalScope");
  if (scope.scope === "project") return scope.label || t("memoryPanel.projectScope");
  return scope.label || t("memoryPanel.agentScope");
}
function modified(note: MemoryNote): string {
  const value = new Date(note.modified);
  if (!Number.isFinite(value.getTime()) || value.getFullYear() <= 1) return t("memoryPanel.unknownTime");
  return new Intl.DateTimeFormat(locale.value, { year: "numeric", month: "short", day: "numeric" }).format(value);
}
function stopEditing() {
  editing.value = false;
  creating.value = false;
  draft.value = "";
  draftDescription.value = "";
  draftPath.value = "";
  originalModified.value = "";
  conflicted.value = false;
  conflictRefreshed.value = false;
}
function isVersionConflict(error: unknown): boolean {
  return !!error && typeof error === "object" && "status" in error && error.status === 409;
}
async function confirmLeave(): Promise<boolean> {
  if (busy.value) return false;
  if (dirty.value) {
    const discard = await leaveConfirm.value?.ask({
      title: t("memoryPanel.discardTitle"), body: t("memoryPanel.discardBody"),
      confirmText: t("memoryPanel.discard"), cancelText: t("memoryPanel.keepEditing"), danger: true,
    });
    if (!discard) return false;
  }
  stopEditing();
  return true;
}
defineExpose({ confirmLeave });

async function load() {
  if (busy.value || !props.active) return;
  const request = ++loadGeneration;
  const epoch = lifetime;
  loading.value = true;
  loadError.value = "";
  try {
    const result = await api.managedMemoryCatalog();
    // A catalog read started before a save must not replace the scope object
    // that the pending write will update, or restore a just-deleted memory.
    if (!alive || request !== loadGeneration || epoch !== lifetime || !props.active || busy.value) return;
    scopes.value = result.scopes;
    autoGenerate.value = result.auto_generate;
    autoEditable.value = result.auto_generate_editable;
    consolidateOn.value = result.consolidate === true;
    catalogReady.value = true;
    if (conflicted.value && editing.value) conflictRefreshed.value = true;
    if (scopeFilter.value && !result.scopes.some(scope => scope.id === scopeFilter.value)) scopeFilter.value = "";
    if (!editing.value && !entries.value.some(entry => entry.key === selectedKey.value)) selectedKey.value = defaultSelection();
  } catch (error) {
    if (alive && request === loadGeneration && epoch === lifetime) loadError.value = error instanceof Error ? error.message : String(error);
  } finally {
    if (alive && request === loadGeneration && epoch === lifetime) loading.value = false;
  }
}
async function select(entry: Entry) {
  if (entry.key === selectedKey.value && !creating.value) return;
  if (!(await confirmLeave())) return;
  selectedKey.value = entry.key;
  notice.value = null;
}
async function changeScope(value: string) {
  if (!(await confirmLeave())) return;
  scopeFilter.value = value;
  selectedKey.value = defaultSelection();
  notice.value = null;
}
async function onScopeChange(event: Event) {
  const select = event.target as HTMLSelectElement;
  await changeScope(select.value);
  // A cancelled asynchronous guard must restore the native select too: its
  // displayed value has already changed before Vue sees a new reactive value.
  select.value = scopeFilter.value;
}
async function createNote() {
  if (!(await confirmLeave())) return;
  const scope = writableScopes.value.find(item => item.id === scopeFilter.value)
    ?? writableScopes.value.find(item => item.agent_id === props.initialAgentId)
    ?? writableScopes.value.find(item => item.scope === "user") ?? writableScopes.value[0];
  if (!scope) return;
  draftScope.value = scope.id;
  draftPath.value = `memory-${randomUUID().replace(/-/g, "").slice(0, 24)}.md`;
  draftType.value = scope.scope === "user" ? "user" : "project";
  draft.value = "";
  draftDescription.value = "";
  originalDescription.value = "";
  creating.value = true;
  editing.value = true;
  notice.value = null;
}
function editNote() {
  const entry = selected.value;
  if (!entry?.scope.writable || busy.value) return;
  draftScope.value = entry.scope.id;
  draftPath.value = entry.note.path;
  draft.value = entry.note.content;
  draftType.value = entry.note.type;
  draftDescription.value = entry.note.description ?? "";
  originalDescription.value = entry.note.description ?? "";
  originalContent.value = entry.note.content;
  originalType.value = entry.note.type;
  originalModified.value = entry.note.modified;
  conflicted.value = false;
  conflictRefreshed.value = false;
  creating.value = false;
  editing.value = true;
  notice.value = null;
}
async function save() {
  const scope = editScope.value;
  if (busy.value || !editing.value || !scope?.writable || conflicted.value) return;
  if (!draft.value.trim()) {
    notice.value = { kind: "error", text: t("memoryPanel.contentRequired") };
    return;
  }
  saving.value = true;
  loadGeneration++;
  loading.value = false;
  notice.value = null;
  const epoch = lifetime;
  // The summary goes only when it changed: an empty one sent clears it.
  const description = draftDescription.value.trim();
  const input: ManagedMemoryNoteInput = { path: draftPath.value, type: draftType.value, content: draft.value,
    ...(description !== originalDescription.value.trim() ? { description } : {}),
    ...(creating.value ? { create_only: true } : { expected_modified: originalModified.value }),
  };
  let refreshConflict = false;
  try {
    const result = await api.saveManagedMemoryNote(scope.id, input);
    if (!alive || epoch !== lifetime) return;
    const index = scope.notes.findIndex(note => note.path === result.path);
    if (index >= 0) scope.notes[index] = result;
    else scope.notes.push(result);
    scopeFilter.value = scope.id;
    typeFilter.value = "all";
    search.value = "";
    selectedKey.value = noteKey(scope.id, result.path);
    stopEditing();
    notice.value = { kind: "success", text: t("memoryPanel.saved") };
  } catch (error) {
    if (alive && epoch === lifetime) {
      const conflict = isVersionConflict(error);
      const budgetExceeded = (error as { status?: number; details?: { error?: string } })?.status === 413
        && (error as { details?: { error?: string } }).details?.error === "memory_budget_exceeded";
      notice.value = { kind: "error", text: conflict ? t("memoryPanel.conflictHint") : budgetExceeded ? t("memoryPanel.budgetExceeded") : error instanceof Error ? error.message : String(error) };
      if (conflict) {
        conflicted.value = true;
        conflictRefreshed.value = false;
        refreshConflict = true;
      }
    }
  } finally {
    if (alive) {
      saving.value = false;
      if ((epoch !== lifetime || refreshConflict) && props.active) await load();
    }
  }
}
function continueWithLatest() {
  const current = latestStored.value;
  if (busy.value || !conflicted.value || !conflictRefreshed.value || creating.value || !current) return;
  // Explicitly acknowledge the reviewed version without changing or writing
  // the user's draft. A later save still checks this exact token on the host.
  originalModified.value = current.modified;
  originalContent.value = current.content;
  originalType.value = current.type;
  originalDescription.value = current.description ?? "";
  conflicted.value = false;
  conflictRefreshed.value = false;
  notice.value = null;
}
async function saveDraftAsNew() {
  if (busy.value || !conflicted.value || !conflictRefreshed.value || !editScope.value?.writable
    || (!creating.value && latestStored.value)) return;
  draftPath.value = `memory-${randomUUID().replace(/-/g, "").slice(0, 24)}.md`;
  originalModified.value = "";
  creating.value = true;
  conflicted.value = false;
  conflictRefreshed.value = false;
  await save();
}
async function forget() {
  const entry = selected.value;
  if (!entry?.scope.writable || busy.value) return;
  const epoch = lifetime;
  const expectedModified = entry.note.modified;
  const confirmed = await leaveConfirm.value?.ask({
    title: t("memoryPanel.forgetTitle"), body: t("memoryPanel.forgetBody"),
    confirmText: t("memoryPanel.forgetAction"), cancelText: t("memoryPanel.cancel"), danger: true,
  });
  if (!confirmed || busy.value || epoch !== lifetime || selected.value?.key !== entry.key) return;
  deleting.value = true;
  loadGeneration++;
  loading.value = false;
  notice.value = null;
  let refreshConflict = false;
  try {
    await api.deleteManagedMemoryNote(entry.scope.id, entry.note.path, expectedModified);
    if (!alive || epoch !== lifetime) return;
    entry.scope.notes = entry.scope.notes.filter(note => note.path !== entry.note.path);
    stopEditing();
    selectedKey.value = defaultSelection();
    notice.value = { kind: "success", text: t("memoryPanel.forgot") };
  } catch (error) {
    if (alive && epoch === lifetime) {
      refreshConflict = isVersionConflict(error);
      notice.value = { kind: "error", text: refreshConflict ? t("memoryPanel.conflictHint") : error instanceof Error ? error.message : String(error) };
    }
  } finally {
    if (alive) {
      deleting.value = false;
      if ((epoch !== lifetime || refreshConflict) && props.active) await load();
    }
  }
}
async function setAuto(value: boolean | string | number) {
  if (busy.value || !autoEditable.value) return;
  autoSaving.value = true;
  loadGeneration++;
  loading.value = false;
  notice.value = null;
  const epoch = lifetime;
  try {
    const result = await api.setMemoryAuto(value === true);
    if (alive) {
      emit("auto-change", result.memory_auto);
      if (epoch === lifetime) autoGenerate.value = result.memory_auto;
    }
  } catch (error) {
    if (alive && epoch === lifetime) notice.value = { kind: "error", text: error instanceof Error ? error.message : String(error) };
  } finally {
    if (alive) {
      autoSaving.value = false;
      if (epoch !== lifetime && props.active) void load();
    }
  }
}
async function setConsolidate(value: boolean | string | number) {
  if (busy.value || !autoEditable.value) return;
  consolidateSaving.value = true;
  notice.value = null;
  try {
    const result = await api.setMemoryConsolidate(value === true);
    if (alive) consolidateOn.value = result.memory_consolidate;
  } catch (error) {
    if (alive) notice.value = { kind: "error", text: error instanceof Error ? error.message : String(error) };
  } finally {
    if (alive) consolidateSaving.value = false;
  }
}
watch([() => props.active, () => props.initialAgentId], async ([active, agentId], old) => {
  lifetime++;
  loadGeneration++;
  loading.value = false;
  if (!active) return;
  if (old?.[1] !== agentId) {
    if (!(await confirmLeave())) return;
    selectedKey.value = "";
    scopeFilter.value = "";
  }
  await load();
  if (props.active && props.initialAgentId === agentId && agentId && !dirty.value) {
    const scope = scopes.value.find(item => item.agent_id === agentId);
    if (scope) {
      scopeFilter.value = scope.id;
      selectedKey.value = defaultSelection();
    }
  }
}, { immediate: true });
onBeforeUnmount(() => { alive = false; lifetime++; loadGeneration++; emit("dirty-change", false); });
</script>

<template>
  <section class="memory-manager" data-testid="memory-manager" :aria-busy="initialLoading">
    <div class="memory-toolbar">
      <label class="scope-picker">
        <select :aria-label="t('memoryPanel.selectScope')" :value="scopeFilter" :disabled="busy || !catalogReady" @change="onScopeChange">
          <option value="">{{ t("memoryPanel.allScopes") }}</option>
          <option v-for="scope in scopes" :key="scope.id" :value="scope.id">{{ scopeLabel(scope) }}</option>
        </select>
      </label>
      <label class="search-box"><el-icon><Search /></el-icon><input v-model="search" type="search" :placeholder="t('memoryPanel.searchHint')" :aria-label="t('memoryPanel.search')" :disabled="busy" /></label>
      <select v-model="typeFilter" :disabled="busy" :aria-label="t('memoryPanel.allTypes')">
        <option value="all">{{ t("memoryPanel.allTypes") }}</option>
        <option v-for="kind in noteTypes" :key="kind" :value="kind">{{ t(`memoryPanel.types.${kind}`) }}</option>
      </select>
      <button type="button" class="icon-button" v-tip="t('memoryPanel.refresh')" :aria-label="t('memoryPanel.refresh')" :disabled="loading || busy" @click="load"><el-icon><Refresh /></el-icon></button>
      <button type="button" class="solid-button" :disabled="busy || loading || !writableScopes.length" @click="createNote"><el-icon><Plus /></el-icon>{{ t("memoryPanel.newNote") }}</button>
    </div>
    <div class="management-options">
      <details class="options">
        <summary><Sliders />{{ t("memoryView.automation") }}<ChevronRight /></summary>
        <div class="auto-grid">
          <div class="auto-row">
            <div>
              <strong>{{ t("memoryView.distill") }}</strong>
              <p>{{ t("memoryPanel.autoHint") }}</p>
              <p v-if="catalogReady && !autoEditable" class="muted">{{ t("memoryPanel.autoAdminOnly") }}</p>
            </div>
            <StudioEntrySkeleton v-if="initialLoading" class="auto-placeholder" area="agent" />
            <el-switch v-else-if="catalogReady" :model-value="autoGenerate" :disabled="!autoEditable || busy || loading" :loading="autoSaving" :aria-label="t('memoryView.distill')" @change="setAuto" />
          </div>
          <div v-if="catalogReady" class="auto-row" data-testid="memory-consolidate-row">
            <div>
              <strong>{{ t("memoryPanel.consolidateTitle") }}</strong>
              <p>{{ t("memoryPanel.consolidateHint") }}</p>
            </div>
            <el-switch :model-value="consolidateOn" :disabled="!autoEditable || busy || loading" :loading="consolidateSaving" :aria-label="t('memoryPanel.consolidateTitle')" @change="setConsolidate" />
          </div>
        </div>
      </details>
      <details v-if="catalogReady && selectedScope?.scope === 'agent'" class="options review">
        <summary>{{ t("memoryView.review") }}<ChevronRight /></summary>
        <MemoryConsolidation :scope-id="selectedScope.id" :writable="selectedScope.writable" @applied="load" />
      </details>
      <p v-else class="muted">{{ t("memoryView.scopeHint") }}</p>
    </div>
    <div v-if="notice" class="notice" :class="notice.kind" role="status">{{ notice.text }}</div>
    <div v-if="loadError" class="load-error" role="alert">{{ t("memoryPanel.loadFailed") }} · {{ loadError }} <button type="button" @click="load">{{ t("memoryPanel.retry") }}</button></div>
    <div v-if="initialLoading" class="memory-content" role="status" :aria-label="t('skillsPanel.loading')">
      <div class="memory-list"><StudioEntrySkeleton area="sessions" /></div>
      <div class="memory-detail"><StudioEntrySkeleton area="document" /></div>
    </div>
    <div v-else-if="catalogReady" class="memory-content">
      <div v-if="!filtered.length && !editing" class="empty detail-empty"><Layers />{{ t(entries.length ? "memoryPanel.noResults" : "memoryPanel.noMemories") }}</div>
      <div v-else class="memory-list" :aria-label="t('memoryPanel.title')">
        <p class="count">{{ t("memoryPanel.rememberedCount", { count: filtered.length }) }}</p>
        <p v-if="!filtered.length" class="empty">{{ t(entries.length ? "memoryPanel.noResults" : "memoryPanel.noMemories") }}</p>
        <button v-for="entry in filtered" :key="entry.key" type="button" class="memory-card" :class="{ selected: selectedKey === entry.key && !creating }" :disabled="busy" :aria-pressed="selectedKey === entry.key && !creating" @click="select(entry)">
          <strong>{{ cardTitle(entry.note) }}</strong>
          <span class="card-meta"><span>{{ scopeLabel(entry.scope) }}</span><time>{{ modified(entry.note) }}</time></span>
        </button>
      </div>
      <div v-if="editing" class="memory-detail editor">
        <div class="detail-head"><h4>{{ t(creating ? "memoryPanel.newNote" : "memoryPanel.editAction") }}</h4><span v-if="dirty" class="dirty">{{ t("memoryPanel.unsaved") }}</span></div>
        <label v-if="creating" class="field"><span>{{ t("memoryPanel.selectScope") }}</span>
          <select v-model="draftScope" :disabled="busy"><option v-for="scope in writableScopes" :key="scope.id" :value="scope.id">{{ scopeLabel(scope) }}</option></select>
        </label>
        <p v-else-if="editScope" class="scope-badge">{{ scopeLabel(editScope) }}</p>
        <label class="field"><span>{{ t("memoryPanel.typeLabel") }}</span><select v-model="draftType" :disabled="busy"><option v-for="kind in noteTypes" :key="kind" :value="kind">{{ t(`memoryPanel.types.${kind}`) }}</option></select></label>
        <div v-if="conflicted" class="conflict-review">
          <div v-if="conflictRefreshed && latestStored" class="latest-version">
            <strong>{{ t("memoryPanel.latestSaved") }}</strong>
            <MarkdownView :source="latestStored.content" passive />
          </div>
          <p v-if="!conflictRefreshed && loading" class="muted" role="status">{{ t("skillsPanel.loading") }}</p>
          <div class="conflict-actions">
            <button type="button" class="plain-button" :disabled="busy || loading" @click="load">{{ t("memoryPanel.refresh") }}</button>
            <button v-if="conflictRefreshed && latestStored && !creating" type="button" class="plain-button" :disabled="busy || loading" @click="continueWithLatest">{{ t("memoryPanel.continueWithLatest") }}</button>
            <button v-if="conflictRefreshed && (!latestStored || creating)" type="button" class="plain-button" :disabled="busy || loading || !editScope?.writable" @click="saveDraftAsNew">{{ t("memoryPanel.saveDraftAsNew") }}</button>
          </div>
        </div>
        <label class="field"><span>{{ t("memoryPanel.descriptionLabel") }}</span><input v-model="draftDescription" type="text" maxlength="160" :placeholder="t('memoryPanel.descriptionHint')" :disabled="busy" /></label>
        <label class="field content-field"><span>{{ t("memoryPanel.contentLabel") }}</span><textarea v-model="draft" :placeholder="t('memoryPanel.contentHint')" :disabled="busy" /></label>
        <div class="detail-actions"><button type="button" class="plain-button" :disabled="busy" @click="confirmLeave">{{ t("memoryPanel.cancel") }}</button><button type="button" class="solid-button" :disabled="busy || conflicted || !draft.trim() || (!creating && !dirty)" @click="save">{{ t(saving ? "memoryPanel.saving" : "memoryPanel.save") }}</button></div>
      </div>
      <article v-else-if="selected" :key="selected.key" class="memory-detail">
        <div class="reader-bar">
          <span class="scope-badge">{{ scopeLabel(selected.scope) }}</span>
          <span>{{ t(`memoryPanel.types.${selected.note.type}`) }}</span>
          <time>{{ modified(selected.note) }}</time>
          <div v-if="selected.scope.writable" class="reader-actions">
            <button type="button" class="plain-button" :disabled="busy" @click="editNote"><Edit />{{ t("memoryPanel.editAction") }}</button>
            <button type="button" class="danger-button" :aria-label="t(deleting ? 'memoryPanel.deleting' : 'memoryPanel.forgetAction')" v-tip="t('memoryPanel.forgetAction')" :disabled="busy" @click="forget"><Delete /></button>
          </div>
          <span v-else>{{ t("memoryPanel.readOnly") }}</span>
        </div>
        <p v-if="selected.note.description && selected.note.description !== title(selected.note)" class="note-description">{{ selected.note.description }}</p>
        <MarkdownView :source="selected.note.content" passive />
        <MemoryHistory :key="selected.key + selected.note.modified" :scope-id="selected.scope.id" :path="selected.note.path" :writable="selected.scope.writable" @restored="load" />
        <details class="storage-details">
          <summary>{{ t("memoryPanel.details") }}</summary>
          <p>{{ t(selected.note.origin === "auto-distill" ? "memoryPanel.originAuto" : selected.note.origin === "assistant" ? "memoryPanel.originAssistant" : selected.note.origin === "consolidated" ? "memoryPanel.originConsolidated" : selected.note.origin === "session" ? "memoryPanel.originSession" : "memoryPanel.originManual") }}</p>
          <dl>
            <dt>{{ t("memoryPanel.source") }}</dt>
            <dd><code v-if="selected.note.source_session">{{ selected.note.source_session }}</code><span v-else>{{ t("memoryPanel.sourceUnavailable") }}</span></dd>
            <dt>{{ t("memoryPanel.fileLabel") }}</dt><dd><code>{{ selected.note.path }}</code></dd>
            <dt>{{ t("memoryPanel.directory") }}</dt><dd><code>{{ selected.scope.directory }}</code></dd>
          </dl>
        </details>
      </article>
      <p v-else-if="filtered.length" class="empty detail-empty">{{ t("memoryPanel.chooseMemory") }}</p>
    </div>
    <ConfirmDialog ref="leaveConfirm" />
  </section>
</template>

<style scoped lang="scss">
.memory-manager {
  container-type: inline-size;
  display: flex; flex-direction: column; gap: 15px; min-width: 0; min-height: 420px;
  font-size: var(--pg-font-aux); color: var(--el-text-color-primary);
  --line: var(--el-border-color-lighter);
  --subtle: var(--el-text-color-secondary);
}
.memory-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.scope-picker { min-width: 150px; max-width: 30%; select { width: 100%; } }
select, input, textarea {
  box-sizing: border-box; min-width: 0; max-width: 100%; border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: var(--el-text-color-primary);
  font: inherit; font-size: var(--pg-font-aux);
}
select, .field input { min-height: 34px; padding: 5px 9px; }
.search-box {
  display: flex; align-items: center; gap: 6px; flex: 1; min-width: 148px; height: 34px;
  border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); padding: 0 9px;
  color: var(--subtle);
  &:focus-within { border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
  input { width: 100%; height: 100%; padding: 0; border: 0; outline: 0; background: transparent; }
}
button { font: inherit; cursor: pointer; }
button:focus-visible, summary:focus-visible { outline: 2px solid var(--pg-accent-text); outline-offset: 2px; }
button:disabled, select:disabled, input:disabled, textarea:disabled { opacity: .5; cursor: default; }
button svg, summary svg { width: 15px; height: 15px; flex: none; }
.solid-button, .plain-button, .danger-button, .icon-button {
  display: inline-flex; align-items: center; justify-content: center; gap: 6px; min-height: 34px;
  padding: 6px 12px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control);
  background: var(--el-bg-color); color: var(--el-text-color-primary);
}
.solid-button { background: var(--pg-solid); border-color: var(--pg-solid); color: var(--pg-on-solid); }
.icon-button, .danger-button { width: 34px; padding: 6px; }
.danger-button {
  border-color: transparent; color: var(--subtle);
  &:hover { color: var(--pg-danger-text); background: var(--el-color-danger-light-9); }
}
.plain-button:hover, .icon-button:hover { background: var(--el-fill-color-light); }
.management-options {
  display: flex; align-items: center; flex-wrap: wrap; gap: 10px 20px;
  > p { margin: 0; }
}
.options {
  summary {
    display: flex; align-items: center; gap: 6px; width: fit-content;
    cursor: pointer; color: var(--el-text-color-regular); list-style: none;
    &::-webkit-details-marker { display: none; }
    &:hover { color: var(--pg-accent-text); }
  }
  &[open] {
    flex-basis: 100%;
    summary { margin-bottom: 10px; }
    summary svg:last-child { transform: rotate(90deg); }
  }
}
.auto-grid {
  display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 18px;
  padding: 16px; border: 1px solid var(--line); border-radius: var(--pg-radius-card);
}
.auto-placeholder { flex: none; width: 40px; height: 20px; margin-block: 6px; border-radius: var(--pg-radius-full); }
.auto-row {
  display: flex; align-items: flex-start; justify-content: space-between; gap: 16px;
  p { margin: 5px 0 0; font-size: var(--pg-font-note); line-height: 1.7; color: var(--subtle); }
  .el-switch { flex-shrink: 0; }
}
.memory-content {
  display: grid; grid-template-columns: minmax(240px,29%) minmax(0,1fr);
  border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-card); overflow: hidden;
  min-height: 360px;
}
.memory-list, .memory-detail { min-width: 0; max-height: clamp(430px, 64dvh, 760px); overflow-y: auto; }
.memory-list { padding: 10px; background: var(--el-bg-color-page); border-right: 1px solid var(--line); }
.count { margin: 0; padding: 5px 10px 10px; font-size: var(--pg-font-note); color: var(--subtle); }
.memory-card {
  display: flex; flex-direction: column; gap: 7px; width: 100%; padding: 12px 10px;
  margin-bottom: 4px; text-align: start; overflow-wrap: anywhere;
  border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--el-text-color-primary);
  strong {
    line-height: 1.6; font-weight: 550; display: -webkit-box;
    -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden;
  }
  &:hover { background: var(--el-fill-color-light); }
  &.selected { background: var(--el-color-primary-light-9); strong { color: var(--pg-accent-text); } }
}
.card-meta {
  display: flex; align-items: baseline; justify-content: space-between; gap: 8px; color: var(--subtle);
  font-size: var(--pg-font-note);
  span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  time { flex: none; }
}
.memory-detail { padding: 18px 24px; overflow-wrap: anywhere; }
.reader-bar {
  display: flex; align-items: center; flex-wrap: wrap; gap: 8px 12px; padding-bottom: 14px; margin-bottom: 18px;
  color: var(--subtle); font-size: var(--pg-font-note); border-bottom: 1px solid var(--line);
}
.reader-actions { display: flex; margin-inline-start: auto; gap: 6px; }
.scope-badge {
  align-self: flex-start; margin: 0; padding: 4px 8px; border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: var(--pg-font-note);
}
.reader-bar .scope-badge { align-self: center; }
.note-description { margin: 0 0 12px; font-size: var(--pg-font-aux); line-height: 1.6; color: var(--subtle); }
.storage-details {
  margin-top: 16px; padding-top: 12px; border-top: 1px solid var(--line); font-size: var(--pg-font-note);
  color: var(--subtle);
  summary { cursor: pointer; }
  dl { display: grid; grid-template-columns: auto minmax(0,1fr); gap: 8px; margin: 14px 0 0; }
  dd { margin: 0; }
  code { font-size: var(--pg-font-note); }
}
.editor { display: flex; flex-direction: column; gap: 12px; }
.detail-head { display: flex; align-items: center; gap: 8px; h4 { margin: 0; font-size: var(--pg-font-ui); } }
.detail-actions { display: flex; align-items: center; justify-content: flex-end; gap: 8px; }
.field { display: flex; flex-direction: column; gap: 6px; font-size: var(--pg-font-note); color: var(--subtle); }
.content-field { flex: 1; min-height: 230px; }
.content-field textarea { width: 100%; min-height: 200px; flex: 1; resize: vertical; padding: 12px; line-height: 1.8; }
.dirty { color: var(--pg-warning-text); font-size: var(--pg-font-note); }
.empty { padding: 22px 10px; color: var(--subtle); line-height: 1.8; }
.detail-empty {
  grid-column: 1/-1; margin: auto; text-align: center;
  svg { display: block; margin: 0 auto 10px; width: 26px; height: 26px; }
}
.notice, .load-error { padding: 10px 12px; border-radius: var(--pg-radius-control); line-height: 1.6; }
.notice.success { background: var(--el-color-success-light-9); color: var(--pg-success-text); }
.notice.error, .load-error { background: var(--el-color-danger-light-9); color: var(--pg-danger-text); }
.load-error button { border: 0; background: transparent; color: inherit; text-decoration: underline; }
.muted { color: var(--subtle); font-size: var(--pg-font-note); line-height: 1.7; }
.conflict-review {
  padding: 12px; border: 1px solid var(--el-color-warning-light-5);
  border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9);
}
.latest-version { max-height: 230px; overflow-y: auto; }
.conflict-actions {
  display: flex; flex-wrap: wrap; gap: 8px; margin-top: 10px;
  button { max-width: 100%; text-align: start; line-height: 1.5; white-space: normal; }
}
@container (max-width: 700px) {
  .memory-content, .auto-grid { grid-template-columns: minmax(0,1fr); }
  .memory-list { border-right: 0; border-bottom: 1px solid var(--line); max-height: 205px; }
  .memory-detail { padding: 16px; max-height: none; }
  .scope-picker { flex: 1; max-width: none; }
  .search-box { order: 1; flex-basis: 100%; }
  .memory-toolbar > .solid-button { margin-inline-start: auto; }
  .reader-bar { gap: 6px; }
}
@container (max-width: 480px) {
  .scope-picker { min-width: 0; flex-basis: 50%; }
  .memory-toolbar > select { flex: 1; }
  .search-box { order: 0; }
  .memory-toolbar > .solid-button { flex: 1; }
}
</style>
