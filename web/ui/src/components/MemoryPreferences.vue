<script setup lang="ts">
// 记忆与偏好 (docs/memory-consolidation.md, "第二步"). Memory is the Agent's
// own: a person gets one switch, the preferences they stated, and a way to
// read and clear what an Agent kept. A second switch, off by default, lets
// their Agents read each other's memory, read only (web/memory_fence.go). Notes come from the same owner-scoped
// catalog as the notes manager (MemoryManager), which opens separately
// for administrators.
import { computed, onBeforeUnmount, ref, shallowRef, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { MemoryNote, MemoryOverview, MemoryOverviewPref, MemoryOverviewScope } from "@/api/types";
import { formatDay, formatMoment, formatRelativeTime } from "@/agent/timeText";
import { vTip } from "@/components/base/tip";
import { ChevronRight, Layers, Connection, Sliders, Search, Close, Delete, ChevronLeft, Edit, Info, User, Folder } from "@/components/icons/lineIcons";
import type { PlatformAgent } from "@/agent/platformTypes";
import { agentColour, agentColourVar } from "@/theme/agentColors";
import AgentAvatar from "./AgentAvatar.vue";
import ConfirmDialog from "./ConfirmDialog.vue";
import MemoryManager from "./MemoryManager.vue";
import StudioEntrySkeleton from "./studio/StudioEntrySkeleton.vue";

const props = defineProps<{ active: boolean; initialAgentId?: string; agents?: PlatformAgent[] }>();
const emit = defineEmits<{ "dirty-change": [dirty: boolean]; "auto-change": [enabled: boolean] }>();
const { t, locale } = useI18n();

const overview = ref<MemoryOverview | null>(null);
const loadError = ref("");
const pending = ref("");
const notice = ref<{ kind: "success" | "error"; text: string } | null>(null);
const inspecting = ref(false);
const inspectorAgentId = ref<string>();
const help = ref<"switch" | "sharing" | null>(null);
const inspectorDirty = ref(false);
const inspector = ref<{ confirmLeave(): Promise<boolean> } | null>(null);
const confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
const detailsId = useId();
const tab = ref<"library" | "preferences">("library");
const query = ref("");
const term = computed(() => query.value.trim().toLocaleLowerCase(locale.value));
const searchNotes = shallowRef<Map<string, MemoryNote[]> | null>(null);
const agentById = computed(() => new Map(props.agents?.map(a => [a.id, a])));
function avatar(scope: MemoryOverviewScope) {
  return scope.agent_id ? agentById.value.get(scope.agent_id) : undefined;
}
function tone(scope: MemoryOverviewScope) {
  return avatar(scope) ? agentColourVar(agentColour(avatar(scope)?.color)) : "var(--pg-agent-slate)";
}
const expandedScopeId = ref("");
const detailNotes = ref<MemoryNote[]>([]);
const detailLoading = ref(false);
const detailError = ref("");
const expandedNotes = ref(new Set<string>());
let detailGeneration = 0;
let generation = 0;
let alive = true;

watch(inspectorDirty, dirty => emit("dirty-change", dirty), { immediate: true });

const loading = computed(() => props.active && !overview.value && !loadError.value);
const memoryOn = computed(() => overview.value ? !overview.value.paused : true);
const readGlobal = computed(() => !!overview.value?.read_global);
function scopeName(scope: MemoryOverviewScope): string {
  if (scope.scope === "agent") return scope.label || t("memoryPanel.agentScope");
  if (scope.scope === "project") return scope.label || t("memoryPanel.projectScope");
  return t("memoryPanel.sharedScope");
}
function byFocus(a: MemoryOverviewScope, b: MemoryOverviewScope): number {
  const focus = (s: MemoryOverviewScope) => s.scope === "agent" && !!props.initialAgentId && s.agent_id === props.initialAgentId ? 0 : 1;
  const kind = (s: MemoryOverviewScope) => s.scope === "agent" ? 0 : 1;
  return focus(a) - focus(b) || kind(a) - kind(b) || scopeName(a).localeCompare(scopeName(b), locale.value);
}
const prefScopes = computed(() => (overview.value?.scopes ?? []).filter(s => s.scope === "agent" && s.prefs.length).sort(byFocus));
// Keep the opened row after clearing it so its empty state stays readable.
// The Agent the page was opened for is listed even with nothing kept.
const memoryScopes = computed(() => (overview.value?.scopes ?? [])
  .filter(s => s.notes > 0 || s.id === expandedScopeId.value || (s.scope === "agent" && !!props.initialAgentId && s.agent_id === props.initialAgentId))
  .sort(byFocus));
const noteCount = computed(() => memoryScopes.value.reduce((n, s) => n + s.notes, 0));
const maxCount = computed(() => Math.max(1, ...memoryScopes.value.map(s => s.notes)));
const prefCount = computed(() => prefScopes.value.reduce((n, s) => n + s.prefs.length, 0));
function matches(...values: (string | undefined)[]) {
  return values.some(v => v?.toLocaleLowerCase(locale.value).includes(term.value));
}
const shownPrefs = computed(() => prefScopes.value.map(scope => ({
  scope, prefs: scope.prefs.filter(p => matches(scopeName(scope), p.title, p.text, p.quote)),
})).filter(group => group.prefs.length));
function withoutPreferences(scope: MemoryOverviewScope, notes: MemoryNote[]) {
  const prefs = new Set(scope.prefs.map(pref => `pref-${pref.id}.md`));
  return notes.filter(n => !prefs.has(n.path));
}
const results = computed(() => {
  const groups = new Map<string, MemoryNote[]>();
  if (term.value && searchNotes.value) {
    for (const scope of memoryScopes.value) {
      const notes = searchNotes.value.get(scope.id) ?? [];
      const found = matches(scopeName(scope)) ? notes :
        notes.filter(n => matches(n.description, n.content, n.path, t("memoryPanel.types." + n.type)));
      if (found.length || matches(scopeName(scope))) groups.set(scope.id, found);
    }
  }
  return groups;
});
const shownScopes = computed(() => term.value
  ? memoryScopes.value.filter(s => results.value.has(s.id))
  : memoryScopes.value);
function listedNotes(scope: MemoryOverviewScope) {
  return results.value.get(scope.id) ?? detailNotes.value;
}
function changeTab(next: "library" | "preferences") {
  if (tab.value === next) return;
  tab.value = next;
  query.value = "";
  resetDetails();
  expandedScopeId.value = "";
  searchNotes.value = null;
}
function focused(scope: MemoryOverviewScope): boolean {
  return scope.scope === "agent" && !!props.initialAgentId && scope.agent_id === props.initialAgentId;
}
function day(value?: string): string {
  const date = value ? new Date(value) : null;
  if (!date || !Number.isFinite(date.getTime()) || date.getFullYear() <= 1) return "";
  return formatDay(date.getTime(), Date.now(), locale.value);
}
function memorySummary(scope: MemoryOverviewScope): string {
  if (!scope.notes) return t("memoryPanel.memoryNone");
  const date = day(scope.modified);
  return date ? t("memoryPanel.memoryCount", { count: scope.notes, date }) : t("memoryPanel.memoryCountOnly", { count: scope.notes });
}
function rowLabel(scope: MemoryOverviewScope): string {
  const summary = term.value ? t("memoryView.matches", { n: listedNotes(scope).length }) : memorySummary(scope);
  return t("memoryPanel.memoryRowLabel", { name: scopeDisplayName(scope), summary });
}
function scopeDisplayName(scope: MemoryOverviewScope): string {
  return scopeName(scope);
}
function regionId(scope: MemoryOverviewScope): string { return `${detailsId}-${scope.id}`; }
function noteTime(note: MemoryNote): string {
  const date = new Date(note.modified);
  return Number.isFinite(date.getTime()) && date.getFullYear() > 1
    ? t("memoryPanel.noteUpdated", { date: formatRelativeTime(date.getTime(), Date.now(), locale.value) })
    : t("memoryPanel.unknownTime");
}
function resetDetails() {
  detailGeneration++;
  detailNotes.value = [];
  detailLoading.value = false;
  detailError.value = "";
  expandedNotes.value = new Set();
}
// Fetch the authenticated catalog only on demand. Search shares a snapshot
// across keystrokes and drops it on exit, a write or a page change.
async function readNotes(scope?: MemoryOverviewScope) {
  if (!props.active || (scope && expandedScopeId.value !== scope.id)) return;
  const request = ++detailGeneration;
  detailLoading.value = true;
  detailError.value = "";
  try {
    const catalog = await api.managedMemoryCatalog();
    if (!alive || request !== detailGeneration) return;
    const groups = new Map(catalog.scopes.map(item => [item.id, item.notes]));
    if (scope) {
      detailNotes.value = withoutPreferences(scope, groups.get(scope.id) ?? []);
    } else {
      searchNotes.value = new Map(memoryScopes.value.map(item =>
        [item.id, withoutPreferences(item, groups.get(item.id) ?? [])]));
    }
  } catch (error) {
    if (alive && request === detailGeneration) detailError.value = errorText(error);
  } finally {
    if (alive && request === detailGeneration) detailLoading.value = false;
  }
}

watch(term, (text, old) => {
  if (tab.value !== "library") return;
  expandedScopeId.value = "";
  expandedNotes.value = new Set();
  if (!text || !old) {
    resetDetails();
    searchNotes.value = null;
    if (text) void readNotes();
  }
});
function toggleScope(scope: MemoryOverviewScope) {
  const opening = expandedScopeId.value !== scope.id;
  resetDetails();
  expandedScopeId.value = opening ? scope.id : "";
  if (opening && !term.value) void readNotes(scope);
}
function toggleNote(path: string) {
  if (expandedNotes.value.has(path)) expandedNotes.value.delete(path);
  else expandedNotes.value.add(path);
}
function longNote(note: MemoryNote): boolean {
  return note.content.trimEnd().split(/\r?\n/).length > 6 || note.content.length > 400;
}
function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

async function load() {
  if (!props.active) return;
  resetDetails();
  expandedScopeId.value = "";
  query.value = "";
  searchNotes.value = null;
  const request = ++generation;
  loadError.value = "";
  try {
    const result = await api.memoryOverview();
    if (alive && request === generation) overview.value = result;
  } catch (error) {
    if (alive && request === generation) loadError.value = errorText(error);
  }
}

async function setOn(value: boolean | string | number) {
  if (!overview.value || pending.value) return;
  pending.value = "switch";
  notice.value = null;
  try {
    const result = await api.setMemoryPaused(value !== true);
    if (alive && overview.value) overview.value.paused = result.paused;
  } catch (error) {
    if (alive) notice.value = { kind: "error", text: errorText(error) };
  } finally {
    if (alive) pending.value = "";
  }
}

async function setGlobal(value: boolean | string | number) {
  if (!overview.value || pending.value) return;
  pending.value = "global";
  notice.value = null;
  try {
    const result = await api.setMemoryReadGlobal(value === true);
    if (alive && overview.value) overview.value.read_global = result.read_global;
  } catch (error) {
    if (alive) notice.value = { kind: "error", text: errorText(error) };
  } finally {
    if (alive) pending.value = "";
  }
}

async function deletePref(scope: MemoryOverviewScope, pref: MemoryOverviewPref) {
  if (pending.value) return;
  const ok = await confirm.value?.ask({
    title: t("memoryPanel.prefDeleteTitle"), body: t("memoryPanel.prefDeleteBody", { title: pref.title }),
    confirmText: t("memoryPanel.prefDelete"), cancelText: t("memoryPanel.cancel"), danger: true,
  });
  if (!ok || pending.value) return;
  pending.value = `pref:${scope.id}:${pref.id}`;
  notice.value = null;
  try {
    await api.deleteMemoryPreference(scope.id, pref.id);
    if (!alive) return;
    scope.prefs = scope.prefs.filter(p => p.id !== pref.id);
    notice.value = { kind: "success", text: t("memoryPanel.prefDeleted") };
  } catch (error) {
    if (alive) notice.value = { kind: "error", text: errorText(error) };
  } finally {
    if (alive) pending.value = "";
  }
}

async function clear(scope: MemoryOverviewScope) {
  if (pending.value || !scope.notes) return;
  const ok = await confirm.value?.ask({
    title: t("memoryPanel.clearTitle", { name: scopeDisplayName(scope) }), body: t("memoryPanel.clearBody", { count: scope.notes }),
    confirmText: t("memoryPanel.clearAction"), cancelText: t("memoryPanel.cancel"), danger: true,
  });
  if (!ok || pending.value) return;
  pending.value = `clear:${scope.id}`;
  notice.value = null;
  try {
    await api.clearMemory(scope.id);
    if (!alive) return;
    scope.notes = 0;
    scope.modified = "";
    if (expandedScopeId.value === scope.id) resetDetails();
    if (term.value) query.value = "";
    notice.value = { kind: "success", text: t("memoryPanel.cleared", { name: scopeDisplayName(scope) }) };
  } catch (error) {
    if (!alive) return;
    const busy = !!error && typeof error === "object" && "status" in error && error.status === 409;
    notice.value = { kind: "error", text: busy ? t("memoryPanel.clearBusy") : errorText(error) };
  } finally {
    if (alive) pending.value = "";
  }
}

async function toggleInspect() {
  if (inspecting.value) {
    if (!(await confirmLeave())) return;
    inspecting.value = false;
    // What was changed there shows here too.
    void load();
    return;
  }
  if (!overview.value?.inspect || pending.value) return;
  inspectorAgentId.value = memoryScopes.value.find(s => s.id === expandedScopeId.value)?.agent_id || props.initialAgentId;
  help.value = null;
  query.value = "";
  notice.value = null;
  resetDetails();
  searchNotes.value = null;
  inspecting.value = true;
}

async function confirmLeave(): Promise<boolean> {
  if (!inspecting.value || !inspector.value) return true;
  return inspector.value.confirmLeave();
}
defineExpose({ confirmLeave });

watch(() => props.active, active => {
  generation++;
  help.value = null;
  query.value = "";
  searchNotes.value = null;
  resetDetails();
  expandedScopeId.value = "";
  if (active) void load();
}, { immediate: true });
onBeforeUnmount(() => { alive = false; generation++; detailGeneration++; emit("dirty-change", false); });
</script>

<template>
  <section class="memory-preferences" data-testid="memory-preferences" :aria-busy="loading">
    <div v-if="!inspecting" class="controls">
      <div class="switch-row" data-testid="memory-switch-row">
        <span class="symbol"><Layers /></span>
        <div class="switch-text">
          <strong>{{ t("memoryView.switch") }}</strong>
          <button type="button" class="info" :aria-label="t('memoryView.switch') + ' · ' + t('memoryView.details')"
            :aria-expanded="help === 'switch'" @click="help = help === 'switch' ? null : 'switch'"><Info /></button>
          <p v-if="memoryOn">{{ t("memoryView.switchOn") }}</p>
          <p v-else class="paused" data-testid="memory-paused">{{ t("memoryView.switchOff") }}</p>
        </div>
        <StudioEntrySkeleton v-if="loading" class="switch-placeholder" area="agent" />
        <el-switch v-else :model-value="memoryOn" :disabled="!overview || !!pending" :loading="pending === 'switch'" :aria-label="t('memoryView.switch')" @change="setOn" />
      </div>
      <div class="switch-row" data-testid="memory-global-row">
        <span class="symbol"><Connection /></span>
        <div class="switch-text">
          <strong>{{ t("memoryView.sharing") }}</strong>
          <button type="button" class="info" :aria-label="t('memoryView.sharing') + ' · ' + t('memoryView.details')"
            :aria-expanded="help === 'sharing'" @click="help = help === 'sharing' ? null : 'sharing'"><Info /></button>
          <p>{{ t(readGlobal ? "memoryView.sharedHint" : "memoryView.privateHint") }}</p>
        </div>
        <StudioEntrySkeleton v-if="loading" class="switch-placeholder" area="agent" />
        <el-switch v-else :model-value="readGlobal" :disabled="!overview || !!pending" :loading="pending === 'global'" :aria-label="t('memoryView.sharing')" data-testid="memory-global-switch" @change="setGlobal" />
      </div>
      <p v-if="help" class="help">{{ t(help === "switch" ? "memoryPanel.switchHint" : "memoryPanel.globalHint") }}</p>
      <p class="exception"><Info />{{ t("memoryView.exception") }}</p>
    </div>

    <div v-if="notice" class="notice" :class="notice.kind" role="status">{{ notice.text }}</div>
    <div v-if="loadError" class="load-error" role="alert">
      {{ t("memoryPanel.loadFailed") }} · {{ loadError }}
      <button type="button" @click="load">{{ t("memoryPanel.retry") }}</button>
    </div>
    <StudioEntrySkeleton v-if="loading" area="form" />
    <template v-if="overview">
      <div class="toolbar" :class="{ managing: inspecting }">
        <div v-if="!inspecting" class="views" role="group" :aria-label="t('memoryPanel.preferencesTitle')">
          <button type="button" data-testid="memory-library-tab" :aria-pressed="tab === 'library'" @click="changeTab('library')">
            {{ t("memoryView.library") }}<span>{{ noteCount }}</span>
          </button>
          <button type="button" data-testid="memory-pref-tab" :aria-pressed="tab === 'preferences'" @click="changeTab('preferences')">
            {{ t("memoryView.preferences") }}<span>{{ prefCount }}</span>
          </button>
        </div>
        <label v-if="!inspecting" class="search-box">
          <Search />
          <input data-testid="memory-search" type="text" :value="query" :disabled="!!pending"
            :placeholder="t(tab === 'library' ? 'memoryView.search' : 'memoryView.prefSearch')"
            :aria-label="t(tab === 'library' ? 'memoryView.search' : 'memoryView.prefSearch')"
            @input="query = ($event.target as HTMLInputElement).value" @keydown.esc.stop="query = ''" />
          <button v-if="query" type="button" :aria-label="t('memoryView.clearSearch')" @click="query = ''"><Close /></button>
        </label>
        <button v-if="overview.inspect" type="button" data-testid="memory-inspect" class="inspect-toggle"
          :disabled="!!pending" :aria-expanded="inspecting" @click="toggleInspect">
          <ChevronLeft v-if="inspecting" /><Edit v-else />
          {{ t(inspecting ? "memoryView.back" : "memoryView.manage") }}
        </button>
        <span v-if="inspecting" class="manager-hint">{{ t("memoryView.managerHint") }}</span>
      </div>
      <MemoryManager
        v-if="inspecting && overview.inspect"
        ref="inspector"
        :active="active && inspecting"
        :initial-agent-id="inspectorAgentId"
        @dirty-change="inspectorDirty = $event"
        @auto-change="emit('auto-change', $event)"
      />
      <section v-else-if="tab === 'preferences'" class="block prefs" data-testid="memory-prefs">
        <p class="hint">{{ t("memoryView.prefHint") }}</p>
        <p v-if="!shownPrefs.length" class="empty"><Sliders />{{ t(term ? "memoryView.noMatch" : "memoryPanel.prefsEmpty") }}</p>
        <div v-for="{ scope, prefs } in shownPrefs" :key="scope.id" class="pref-group" :class="{ focused: focused(scope) }">
          <h3 class="group-name">
            <AgentAvatar v-if="avatar(scope)" :icon="avatar(scope)!.icon" :color="avatar(scope)!.color" :size="26" :glyph="15" />
            <User v-else />
            {{ scopeName(scope) }}
          </h3>
          <div v-for="pref in prefs" :key="pref.id" class="pref" data-testid="memory-pref">
            <div class="pref-body">
              <strong>{{ pref.title }}</strong>
              <p>{{ pref.text }}</p>
              <details v-if="pref.quote" class="pref-source">
                <summary>{{ t("memoryView.prefSource") }}</summary>
                <blockquote>{{ pref.quote }}</blockquote>
              </details>
            </div>
            <time :datetime="pref.saved_at">{{ day(pref.saved_at) }}</time>
            <button class="remove" type="button" :disabled="!!pending" :aria-label="t('memoryView.deletePref', { name: pref.title })"
              v-tip="t('memoryPanel.prefDelete')" @click="deletePref(scope, pref)"><Delete /></button>
          </div>
        </div>
      </section>
      <section v-else class="block" data-testid="memory-scopes">
        <StudioEntrySkeleton v-if="term && detailLoading" area="document" />
        <div v-else-if="term && detailError" class="load-error" role="alert">{{ t("memoryPanel.loadFailed") }} · {{ detailError }} <button type="button" @click="readNotes()">{{ t("memoryPanel.retry") }}</button></div>
        <p v-else-if="!shownScopes.length" class="empty"><Layers />{{ t(term ? "memoryView.noMatch" : "memoryView.empty") }}</p>
        <div v-else class="scope-list">
          <div class="list-head" aria-hidden="true">
            <span>{{ t("memoryView.scope") }}</span><span>{{ t("memoryView.total") }}</span><span>{{ t("memoryView.updated") }}</span>
          </div>
          <div v-for="scope in shownScopes" :key="scope.id" class="memory-scope" :class="{ focused: focused(scope) }"
            :style="{ '--scope-tone': tone(scope) }" data-testid="memory-scope-row">
            <div class="memory-row">
              <button :id="`${regionId(scope)}-toggle`" type="button" class="memory-toggle"
                :aria-label="rowLabel(scope)" :aria-expanded="expandedScopeId === scope.id"
                :aria-controls="regionId(scope)" @click="toggleScope(scope)">
                <span class="memory-title">
                  <ChevronRight class="memory-chevron" :class="{ open: expandedScopeId === scope.id }" aria-hidden="true" />
                  <AgentAvatar v-if="avatar(scope)" :icon="avatar(scope)!.icon" :color="avatar(scope)!.color" :size="34" :glyph="18" :radius="9" />
                  <span v-else class="fallback"><Folder v-if="scope.scope === 'project'" /><User v-else /></span>
                  <strong>{{ scopeName(scope) }}</strong>
                </span>
                <span class="quantity">
                  <span v-if="term">{{ t("memoryView.matches", { n: listedNotes(scope).length }) }}</span>
                  <template v-else>
                    <span class="bar"><i :style="{ width: (scope.notes / maxCount * 100) + '%' }" /></span>
                    <span>{{ scope.notes }}</span>
                  </template>
                </span>
                <span class="memory-meta">{{ day(scope.modified) || "—" }}</span>
              </button>
              <button v-if="!term" type="button" class="remove" :disabled="!!pending || !scope.notes"
                :aria-label="t('memoryView.clearScope', { name: scopeName(scope) })"
                v-tip="t('memoryView.clearScope', { name: scopeName(scope) })"
                @click.stop="clear(scope)">
                <Delete /><span class="sr-only">{{ t(pending === `clear:${scope.id}` ? "memoryPanel.clearing" : "memoryPanel.clearAction") }}</span>
              </button>
            </div>
            <div v-show="expandedScopeId === scope.id" :id="regionId(scope)" class="memory-details" role="region"
              :aria-labelledby="`${regionId(scope)}-toggle`" :aria-busy="expandedScopeId === scope.id && detailLoading">
              <template v-if="expandedScopeId === scope.id">
                <StudioEntrySkeleton v-if="detailLoading" area="document" />
                <div v-else-if="detailError" class="load-error" role="alert">{{ t("memoryPanel.loadFailed") }} · {{ detailError }} <button type="button" @click="readNotes(scope)">{{ t("memoryPanel.retry") }}</button></div>
                <p v-else-if="!listedNotes(scope).length" class="empty">{{ t("memoryPanel.notesEmpty") }}</p>
                <ul v-else class="note-list">
                  <li v-for="(note, index) in listedNotes(scope)" :key="note.path" class="note">
                    <h3 :class="{ filename: note.description }">{{ note.path }}</h3>
                    <p v-if="note.description" class="note-description">{{ note.description }}</p>
                    <time v-tip="formatMoment(Date.parse(note.modified), locale)" :datetime="note.modified">{{ noteTime(note) }}</time>
                    <div :id="`${regionId(scope)}-note-${index}`" class="note-content" :class="{ truncated: longNote(note) && !expandedNotes.has(note.path) }">{{ note.content }}</div>
                    <button v-if="longNote(note)" type="button" class="note-toggle" :aria-expanded="expandedNotes.has(note.path)"
                      :aria-controls="`${regionId(scope)}-note-${index}`" @click="toggleNote(note.path)">{{ t(expandedNotes.has(note.path) ? "memoryPanel.collapseNote" : "memoryPanel.expandNote") }}</button>
                  </li>
                </ul>
              </template>
            </div>
          </div>
        </div>
      </section>
    </template>
    <ConfirmDialog ref="confirm" />
  </section>
</template>

<style scoped lang="scss">
.memory-preferences {
  --rule: var(--el-border-color-light);
  --subtle: var(--el-text-color-secondary);
  --line: var(--el-border-color-lighter);
  container-type: inline-size;
  width: 100%;
  max-width: 1040px;
  flex: none;
  display: grid;
  gap: 18px;
  grid-template-columns: minmax(0,1fr);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  color: var(--el-text-color-primary);
}
p, h3, blockquote { margin: 0; }
button {
  cursor: pointer; font: inherit; text-align: start; padding: 0; color: inherit;
  border: 0; background: transparent; border-radius: var(--pg-radius-control);
  &:disabled { opacity: .5; cursor: default; }
}
button:focus-visible, summary:focus-visible { outline: 2px solid var(--pg-accent-text); outline-offset: 2px; }
svg { width: 16px; height: 16px; flex: none; }
.controls { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 10px 16px; }
.switch-row {
  display: flex; align-items: center; gap: 14px; padding: 18px 20px;
  border: 1px solid var(--rule); border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}
.symbol, .fallback {
  display: grid; place-items: center; flex: none; height: 38px; width: 38px;
  color: var(--pg-agent-indigo); border-radius: var(--pg-radius-control);
  background: color-mix(in srgb, currentColor 10%, transparent);
  svg { width: 21px; height: 21px; }
}
.switch-row + .switch-row .symbol { color: var(--pg-agent-teal); }
.switch-text {
  flex: 1; overflow-wrap: anywhere;
  strong { font-size: var(--pg-font-ui); font-weight: 600; }
  p { font-size: var(--pg-font-aux); color: var(--subtle); margin-top: 3px; }
  p.paused { color: var(--pg-warning-text); }
}
.info {
  display: inline-flex; align-items: center; color: var(--subtle); vertical-align: middle;
  margin-inline-start: 5px; padding: 2px;
  svg { width: 14px; height: 14px; }
}
.info:hover, .info[aria-expanded="true"] { color: var(--pg-accent-text); }
.help {
  grid-column: 1/-1; background: var(--el-fill-color-lighter); padding: 12px 16px;
  border-radius: var(--pg-radius-control); font-size: var(--pg-font-aux); line-height: 1.7;
}
.exception { grid-column: 1 / -1; display: flex; align-items: center; gap: 6px; font-size: var(--pg-font-note); color: var(--subtle); }
.exception svg { width: 14px; height: 14px; }
.switch-placeholder { flex: none; width: 40px; height: 20px; border-radius: var(--pg-radius-full); }
.toolbar, .views, .views button, .inspect-toggle, .search-box, .manager-hint { display: flex; align-items: center; }
.toolbar { gap: 12px; border-bottom: 1px solid var(--rule); min-height: 56px; }
.toolbar.managing { padding-bottom: 12px; min-height: 0; }
.views { gap: 22px; margin-inline-end: auto; align-self: stretch; }
.views button {
  border-radius: 0; gap: 8px; color: var(--subtle); align-self: stretch; position: relative;
  font-weight: 500; white-space: nowrap;
  span {
    display: inline-grid; min-width: 21px; place-items: center; padding: 0 6px;
    color: var(--el-text-color-regular); background: var(--el-fill-color);
    font-size: var(--pg-font-note); line-height: 1.25rem; border-radius: var(--pg-radius-full);
  }
  &[aria-pressed="true"], &:hover { color: var(--el-text-color-primary); }
  &[aria-pressed="true"] { font-weight: 600; }
  &[aria-pressed="true"]::after {
    content: ""; position: absolute; inset: auto 0 -1px; height: 2px;
    background: var(--pg-accent-text); border-radius: var(--pg-radius-full);
  }
  &[aria-pressed="true"] span { background: var(--pg-accent-wash); color: var(--pg-accent-text); }
}
.search-box, .inspect-toggle {
  font-size: var(--pg-font-aux); min-height: 34px; padding: 0 11px; gap: 8px;
  background: var(--el-bg-color); border-radius: var(--pg-radius-control); border: 1px solid var(--el-border-color);
}
.search-box {
  width: min(36%, 296px); color: var(--subtle);
  input { flex: 1; min-width: 0; border: 0; padding: 0; outline: none; background: transparent; font: inherit; color: var(--el-text-color-primary); }
  input::placeholder { color: var(--subtle); }
  &:focus-within { box-shadow: var(--pg-ring); border-color: var(--el-border-color-hover); }
  button { display: grid; place-items: center; }
}
.inspect-toggle { flex: none; }
.inspect-toggle:hover, .search-box button:hover { background: var(--el-fill-color-light); }
.manager-hint, .hint, time, .memory-meta { font-size: var(--pg-font-aux); color: var(--subtle); }
.scope-list, .pref-group { border-radius: var(--pg-radius-card); border: 1px solid var(--rule); background: var(--el-bg-color); }
.scope-list { --end: 58px; --cols: minmax(0,1fr) minmax(128px,21%) minmax(105px,18%); }
.list-head, .memory-toggle { display: grid; grid-template-columns: var(--cols); padding-inline: 18px 0; align-items: center; gap: 12px; }
.list-head {
  padding-inline-end: var(--end); min-height: 40px; background: var(--el-fill-color-lighter); color: var(--subtle);
  font-size: var(--pg-font-note); font-weight: 500; border-radius: var(--pg-radius-card) var(--pg-radius-card) 0 0;
  span:first-child { padding-inline-start: 26px; }
}
.memory-scope { border-top: 1px solid var(--line); }
.memory-row { display: grid; grid-template-columns: minmax(0,1fr) var(--end); align-items: center; }
.memory-scope:last-child .memory-row { border-radius: 0 0 var(--pg-radius-card) var(--pg-radius-card); }
.memory-row:hover, .memory-row:focus-within { background: var(--el-fill-color-lighter); }
.memory-toggle { min-height: 66px; }
.memory-toggle:focus-visible { outline-offset: -3px; }
.memory-toggle[aria-expanded="true"] .memory-title strong, .focused .memory-title strong { color: var(--pg-accent-text); }
.memory-title, .quantity { display: flex; align-items: center; gap: 10px; min-width: 0; overflow-wrap: anywhere; }
.memory-title strong { font-weight: 550; }
.memory-chevron { color: var(--subtle); transition: rotate var(--pg-dur-fast) var(--pg-ease); }
.memory-chevron.open { rotate: 90deg; }
.fallback { width: 34px; height: 34px; color: var(--scope-tone); }
.fallback svg { width: 18px; height: 18px; }
.quantity { font-size: var(--pg-font-aux); font-variant-numeric: tabular-nums; color: var(--el-text-color-regular); }
.bar {
  display: block; width: min(48%, 76px); height: 5px; background: var(--el-fill-color);
  border-radius: var(--pg-radius-full); overflow: hidden;
  i { display: block; height: 100%; background: var(--scope-tone); border-radius: inherit; }
}
.remove {
  justify-self: center; display: grid; place-items: center; width: 32px; height: 32px;
  color: var(--subtle); opacity: .75;
  &:not(:disabled):hover, &:focus-visible { opacity: 1; color: var(--pg-danger-text); background: var(--el-color-danger-light-9); }
}
.sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
.memory-details { padding: 0 24px 12px 88px; }
.note-list { list-style: none; padding: 0; margin: 0; }
.note {
  border-top: 1px solid var(--line); padding: 16px 0; display: grid; gap: 6px 16px;
  grid-template-columns: minmax(0,1fr) auto; align-items: baseline; overflow-wrap: anywhere;
  h3, .note-description { color: var(--el-text-color-primary); font-size: var(--pg-font-ui); grid-area: 1/1; font-weight: 550; }
  .filename { grid-area: 3 / 1 / 4 / -1; color: var(--subtle); font: var(--pg-font-note)/var(--pg-line-note) var(--pg-mono); }
  time { grid-area: 1 / 2; font-size: var(--pg-font-note); }
}
.note-content { grid-column: 1 / -1; white-space: pre-wrap; font-size: var(--pg-font-aux); color: var(--el-text-color-regular); line-height: 1.75; }
.note-content.truncated { display: -webkit-box; -webkit-line-clamp: 6; -webkit-box-orient: vertical; overflow: hidden; }
.note-toggle { justify-self: start; color: var(--pg-accent-text); font-size: var(--pg-font-aux); }
.prefs { display: grid; gap: 16px; grid-template-columns: minmax(0,1fr); }
.group-name, .pref { display: flex; gap: 12px; padding: 14px 18px; align-items: center; }
.group-name { font-size: var(--pg-font-ui); font-weight: 600; }
.pref { border-top: 1px solid var(--line); align-items: flex-start; padding-inline-start: 56px; }
.pref time { margin-top: 5px; flex: none; }
.pref-body { min-width: 0; flex: 1; overflow-wrap: anywhere; padding-top: 3px; }
.pref-body strong { font-weight: 550; }
.pref-body p { margin-top: 4px; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); }
.pref-source { margin-top: 6px; color: var(--subtle); font-size: var(--pg-font-note); }
.pref-source summary { cursor: pointer; width: fit-content; }
.pref-source blockquote { padding-inline-start: 10px; margin: 8px 0; border-inline-start: 2px solid var(--el-border-color); white-space: pre-wrap; }
.notice, .load-error { padding: 10px 12px; border-radius: var(--pg-radius-control); font-size: var(--pg-font-aux); }
.notice.success { color: var(--pg-success-text); background: var(--el-color-success-light-9); }
.notice.error, .load-error { color: var(--pg-danger-text); background: var(--el-color-danger-light-9); }
.load-error button { text-decoration: underline; }
.empty { display: grid; justify-items: center; text-align: center; gap: 14px; padding: 54px 20px; font-size: var(--pg-font-aux); color: var(--subtle); border-radius: var(--pg-radius-card); background: var(--el-fill-color-lighter); }
.empty svg { width: 30px; height: 30px; }
@container (max-width: 772px) {
  .controls { grid-template-columns: 1fr; gap: 8px; }
  .switch-row { gap: 10px; padding: 14px; }
  .toolbar { flex-wrap: wrap; padding-bottom: 10px; }
  .views { min-height: 42px; }
  .search-box { order: 3; width: 100%; }
  .memory-details { padding-inline: 24px; }
  .scope-list { --cols: minmax(0,1fr) minmax(90px, 22%) minmax(95px, 19%); --end: 44px; }
}
@container (max-width: 530px) {
  .symbol { width: 32px; height: 32px; }
  .manager-hint, .bar, .list-head { display: none; }
  .list-head + .memory-scope { border: none; }
  .memory-toggle { grid-template-columns: minmax(0, 1fr) auto; padding: 12px; gap: 3px 6px; }
  .memory-meta { grid-area: 2 / 1; padding-inline-start: 64px; }
  .memory-title { gap: 7px; }
  .quantity { grid-row: 1 / 3; grid-column: 2; max-width: 36vw; }
  .memory-details, .pref, .group-name { padding-inline: 14px; }
  .note { grid-template-columns: minmax(0,1fr); }
  .note time { grid-area: 2 / 1; }
  .note .filename { grid-row: auto; order: 1; }
  .pref { gap: 6px; }
  .pref time { display: none; }
  .views { gap: 14px; }
  .inspect-toggle { gap: 5px; padding: 0 8px; max-width: 100%; }
}
</style>
