<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { getLocale } from '@/i18n';
import { skillAbout, skillDisplayName, skillSummary } from '@/agent/skillDisplay';
import { agentsUsingSkill, skillToolCount, skillToolLines } from '@/agent/skillTools';
import type { BuiltinToolEntry, ToolCatalogEntry } from '@/api/types';
const { t: tr } = useI18n();
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { Check } from '@/components/icons/lineIcons';
import { PgButton, PgSegmented } from '@/components/base';
import StudioEntrySkeleton from '@/components/studio/StudioEntrySkeleton.vue';
import StudioSearch from '@/components/studio/StudioSearch.vue';
import StudioToolbar from '@/components/studio/StudioToolbar.vue';
import SkillsPanel from '@/components/SkillsPanel.vue';
import SkillUploadDialog from './SkillUploadDialog.vue';
import SkillExecutionNotice from '@/components/SkillExecutionNotice.vue';
import SkillDocumentViewer from '@/components/SkillDocumentViewer.vue';
import SkillPackageBrowser from '@/components/SkillPackageBrowser.vue';
import SkillCard from './SkillCard.vue';
import SkillDetail from './SkillDetail.vue';
import type { SkillDocumentContent } from '@/api/types';
import { api } from '@/api/client';
import { formatSkillBytes as bytes, skillError as errorText } from './skillManagement';
import type { PlatformAgent, PlatformSkill, SkillLibraryCatalog } from '@/agent/platformTypes';
import { registerStudioNavigationGuard } from '@/agent/studioNavigation';

const props = withDefaults(defineProps<{ canManage: boolean; agents?: readonly PlatformAgent[] }>(), { agents: () => [] });
const emit = defineEmits<{
  create: [skillIDs: string[], name: string];
  /** Open an Agent's editor with this skill switched on. */
  addTo: [skillID: string, agent: PlatformAgent];
  /** Open an Agent's editor, from the list of Agents that use a skill. */
  openAgent: [agent: PlatformAgent];
  /** How many skills there are, once the catalog has loaded, for the page head. */
  summary: [text: string];
}>();
const catalog = ref<SkillLibraryCatalog | null>(null);
const loading = ref(false);
const error = ref('');
const query = ref('');
type SkillFilter = 'all' | 'builtin' | 'uploaded';
const filter = ref<SkillFilter>('all');
const filterOptions = computed<{ value: SkillFilter; label: string }[]>(() => [
  { value: 'all', label: tr('skillLibrary.filters.all') },
  { value: 'builtin', label: tr('skillLibrary.filters.builtin') },
  { value: 'uploaded', label: tr('skillLibrary.filters.uploaded') },
]);
/** The tool catalog, for what each skill's tools do; a failed fetch leaves the lists empty, not the page. */
const toolCatalog = ref<{ tools: ToolCatalogEntry[]; builtin: BuiltinToolEntry[] }>({ tools: [], builtin: [] });
const uploadOpen = ref(false);
const selected = ref<PlatformSkill | null>(null);
const detailOpen = ref(false);
const instructions = ref<SkillDocumentContent | null>(null);
const packageBrowser = ref<InstanceType<typeof SkillPackageBrowser> | null>(null);
const contentLoading = ref(false);
const contentError = ref('');

const action = ref<'delete' | null>(null);
const actionTarget = ref<PlatformSkill | null>(null);
const actionBusy = ref(false);
const actionError = ref('');
// Set when the first delete attempt came back with who is still referencing
// the skill: the dialog then offers the force path (dynamic unload).
const forceAvailable = ref(false);
const notice = ref('');
let generation = 0;
let contentGeneration = 0;
let disposed = false;
// Usable first; then built in before uploaded; then by the name people read.
const skills = computed(() => [...(catalog.value?.skills ?? [])].sort((a, b) => Number(unavailable(a)) - Number(unavailable(b)) || Number(!a.builtin) - Number(!b.builtin) || skillDisplayName(a).localeCompare(skillDisplayName(b), getLocale())));
function unavailable(skill: PlatformSkill) { return skill.state === 'revoked' || skill.state === 'unavailable'; }
const filtered = computed(() => skills.value.filter(skill => {
  if (filter.value === 'uploaded' && skill.builtin || filter.value === 'builtin' && !skill.builtin) return false;
  return `${skill.name} ${skillDisplayName(skill)} ${skillSummary(skill)} ${skillAbout(skill)}`.toLowerCase().includes(query.value.trim().toLowerCase());
}));
const canCreate = (skill: PlatformSkill) => !unavailable(skill);
const usedBy = (skill: PlatformSkill) => agentsUsingSkill(skill, props.agents);
/** The Agents a skill could still be added to; undefined when it cannot be added at all. */
function candidates(skill: PlatformSkill): PlatformAgent[] | undefined {
  // A skill every Agent has is not something to add.
  if (!canCreate(skill) || skill.builtin_required) return undefined;
  const using = new Set(usedBy(skill).map(agent => agent.id));
  return props.agents.filter(agent => !using.has(agent.id));
}
const selectedTools = computed(() => selected.value ? skillToolLines(selected.value, { ...toolCatalog.value, runtime: catalog.value?.tools ?? [] }) : []);

async function reload() {
  if (!props.canManage || actionBusy.value) return;
  const request = ++generation; loading.value = true; error.value = '';
  try {
    // The tool catalog only words the tools in a skill's detail: without it
    // the page still lists every skill.
    const [next, tools] = await Promise.all([api.skillLibrary(), Promise.resolve().then(() => api.tools()).catch(() => null)]);
    if (disposed || request !== generation) return;
    catalog.value = next;
    if (tools) toolCatalog.value = { tools: tools.tools ?? [], builtin: tools.builtin ?? [] };
    if (selected.value) {
      const nextSelected = next.skills.find(s => s.id === selected.value?.id) ?? null;
      if (!nextSelected && detailOpen.value && !(await confirmDetailLeave())) return;
      if (disposed || request !== generation) return;
      selected.value = nextSelected;
      if (!selected.value) detailOpen.value = false;
    }
  } catch (e) { if (!disposed && request === generation) error.value = errorText(e); }
  finally { if (!disposed && request === generation) loading.value = false; }
}
async function show(skill: PlatformSkill) {
  if (detailOpen.value && !(await confirmDetailLeave())) return;
  selected.value = skill; detailOpen.value = true;
  instructions.value = null; contentError.value = ''; contentLoading.value = true;
  const request = ++contentGeneration;
  try {
    const content = await api.managedSkillContent(skill.id);
    if (disposed || request !== contentGeneration) return;
    instructions.value = content;
  } catch (e) { if (!disposed && request === contentGeneration) contentError.value = errorText(e); }
  finally { if (!disposed && request === contentGeneration) contentLoading.value = false; }
}
async function create(skill: PlatformSkill) { if (detailOpen.value && !(await confirmDetailLeave())) return; detailOpen.value = false; emit('create', [skill.id], skillDisplayName(skill)); }
async function addTo(skill: PlatformSkill, agent: PlatformAgent) { if (detailOpen.value && !(await confirmDetailLeave())) return; detailOpen.value = false; emit('addTo', skill.id, agent); }
async function openAgent(agent: PlatformAgent) { if (detailOpen.value && !(await confirmDetailLeave())) return; detailOpen.value = false; emit('openAgent', agent); }
function createUploaded(ids: string[], name: string) { uploadOpen.value = false; emit('create', ids, name); }
async function askAction(kind: 'delete', skill: PlatformSkill) { if (detailOpen.value && !(await confirmDetailLeave())) return; actionTarget.value = skill; action.value = kind; actionError.value = ''; forceAvailable.value = false; }
async function performAction(force = false) {
  const target = actionTarget.value; const kind = action.value;
  if (!target || !kind || actionBusy.value) return;
  actionBusy.value = true; actionError.value = '';
  try {
    const result = await api.deleteSkill(target.id, force);
    if (!result.deleted) throw new Error(tr('studioManagement.text200'));
    notice.value = result.cleanup_pending ? tr('studioManagement.text201', { value0: target.name }) : tr('studioManagement.text202', { value0: target.name });
    detailOpen.value = false; selected.value = null;
    action.value = null;
    window.dispatchEvent(new CustomEvent('pogo-skills-changed'));
  } catch (e) {
    if (disposed) return;
    actionError.value = errorText(e);
    // A 409 names the referencing agents/sessions: offer the force path
    // (keep them, they just lose the Skill) instead of a dead end.
    if (kind === 'delete' && !force && (e as { status?: number }).status === 409) forceAvailable.value = true;
  } finally { actionBusy.value = false; if (!disposed) void reload(); }
}
function changed() { void reload(); }
async function confirmDetailLeave() { return !actionBusy.value && await (packageBrowser.value?.confirmLeave() ?? true); }
async function closeDetail(done: () => void) { if (await confirmDetailLeave()) done(); }
function documentSaved(document: SkillDocumentContent) {
  instructions.value = document;
  notice.value = tr('studioManagement.text204', { value0: selected.value ? skillDisplayName(selected.value) : 'Skill' });
  // Refresh descriptions and all scoped completion catalogs after the server
  // has atomically accepted this document revision. A draft never emits this.
  window.dispatchEvent(new CustomEvent('pogo-skills-changed'));
}
const removeGuard = registerStudioNavigationGuard(confirmDetailLeave);
watch(() => props.canManage, allowed => { if (allowed) void reload(); }, { immediate: true });
onMounted(() => window.addEventListener('pogo-skills-changed', changed));
onBeforeUnmount(() => { disposed = true; generation++; contentGeneration++; removeGuard(); window.removeEventListener('pogo-skills-changed', changed); });
// The page head owns the title, the count and the primary button
// (ui-details 36, 39): the count is all that follows the title. This
// component reports it, and opens the upload when that button is pressed.
watch([() => skills.value.length, catalog], () => {
  const count = skills.value.length;
  emit('summary', catalog.value ? tr('skillLibrary.count', { count }, count) : '');
}, { immediate: true });
function openUpload() { if (props.canManage && catalog.value) uploadOpen.value = true; }
defineExpose({ reload, openUpload });
</script>

<template>
  <SkillsPanel v-if="!canManage" embedded read-only />
  <div v-else class="skill-library">
    <StudioToolbar flush class="library-toolbar">
      <StudioSearch v-model="query" :placeholder="tr('studioShell.searchSkills')" :label="tr('studioManagement.text211')" />
      <PgSegmented v-model="filter" :options="filterOptions" :label="tr('skillLibrary.filters.label')" />
    </StudioToolbar>
    <div class="library-body">
    <SkillExecutionNotice :execution="catalog?.execution" />
    <p v-if="notice" class="notice" role="status"><el-icon><Check /></el-icon>{{ notice }}</p>
    <p v-if="error" class="error" role="alert">{{ error }} <button type="button" class="text-button" @click="reload">{{ tr('studioManagement.text104') }}</button></p>
    <div v-if="loading && !catalog" role="status" :aria-label="tr('studioManagement.text215')" aria-busy="true"><StudioEntrySkeleton area="cards" /></div>
    <div v-else-if="!error && !filtered.length" class="empty"><strong>{{ skills.length ? tr('studioManagement.text216') : tr('studioManagement.text217') }}</strong><p>{{ skills.length ? tr('studioManagement.text218') : tr('studioManagement.text219') }}</p><PgButton v-if="!skills.length" class="empty-action" @click="uploadOpen = true">{{ tr('studioManagement.text220') }}</PgButton></div>
    <div v-else class="skill-grid">
      <SkillCard
        v-for="skill in filtered"
        :key="skill.id"
        :skill="skill"
        :tool-count="skillToolCount(skill)"
        :used-by="usedBy(skill).length"
        :candidates="candidates(skill)"
        @open="show(skill)"
        @create="create(skill)"
        @add-to="addTo(skill, $event)"
      />
    </div>
    </div>
    <el-drawer v-model="detailOpen" :title="tr('skillLibrary.detail.title')" size="100%" append-to-body :before-close="closeDetail">
      <div v-if="selected" class="detail" :class="{ 'package-detail': !selected.builtin }">
        <SkillDetail
          :skill="selected"
          :tools="selectedTools"
          :used-by="usedBy(selected)"
          :candidates="candidates(selected)"
          :can-remove="!!selected.removable"
          @create="create(selected)"
          @add-to="addTo(selected, $event)"
          @open-agent="openAgent"
          @remove="askAction('delete', selected)"
        >
          <template #notice>
            <SkillExecutionNotice :execution="selected.runtime_count ? catalog?.execution : undefined" :issues="selected.issues" />
          </template>
        </SkillDetail>
        <section class="detail-section">
          <h3>{{ tr('skillLibrary.detail.fullText') }}<span v-if="selected.package_size_bytes" class="detail-size"> · {{ bytes(selected.package_size_bytes) }}</span></h3>
          <div v-if="contentLoading" class="skill-detail-loading" :class="{ 'package-loading': !selected.builtin }" role="status" :aria-label="tr('studioManagement.text244')" aria-busy="true">
            <div v-if="!selected.builtin" class="package-loading-sidebar"><StudioEntrySkeleton area="sessions" /></div>
            <div class="package-loading-document"><StudioEntrySkeleton area="document" /></div>
          </div>
          <p v-else-if="contentError" class="error" role="alert">{{ contentError }} <button type="button" class="text-button" @click="show(selected)">{{ tr('studioManagement.text104') }}</button></p>
          <template v-else-if="instructions"><SkillDocumentViewer v-if="selected.builtin" :key="selected.id" :scope-key="selected.id" :root-document="instructions" :load-document="path => api.managedSkillContent(selected!.id, path)" managed /><SkillPackageBrowser v-else :key="selected.id" ref="packageBrowser" :scope-key="selected.id" :root-document="instructions" :load-document="path => api.managedSkillContent(selected!.id, path)" :load-files="path => api.managedSkillFiles(selected!.id, path)" :save-document="input => api.saveManagedSkillContent(selected!.id, input.content, input.expected_revision)" @saved="documentSaved" @reloaded="instructions = $event" /></template>
        </section>
      </div>
    </el-drawer>
    <SkillUploadDialog v-if="uploadOpen" :max-bytes="catalog?.max_upload_bytes ?? 0" :execution="catalog?.execution" @close="uploadOpen = false" @create="createUploaded" />
    <el-dialog :model-value="!!action" :title="tr('studioManagement.text234')" width="min(520px, 94vw)" append-to-body :close-on-click-modal="!actionBusy" :close-on-press-escape="!actionBusy" :show-close="!actionBusy" @close="action = null">
      <p>{{ tr('studioSentences.removeSkill', { name: actionTarget?.name ?? '', version: actionTarget?.package ? ` v${actionTarget.package.version}` : '' }) }}</p>
      <p class="intro">{{ tr('studioManagement.text247') }}</p>
      <p v-if="actionError" class="error" role="alert">{{ actionError }}</p>
      <p v-if="action === 'delete' && forceAvailable" class="intro">{{ tr('studioManagement.text249') }}</p>
      <template #footer>
        <div class="dialog-actions">
          <button class="button" type="button" :disabled="actionBusy" @click="action = null">{{ tr('studioManagement.text067') }}</button>
          <button v-if="action === 'delete' && forceAvailable" class="button danger" type="button" :disabled="actionBusy" @click="performAction(true)">{{ actionBusy ? tr('studioManagement.text250') : tr('studioManagement.text251') }}</button>
          <button class="button danger" type="button" :disabled="actionBusy" @click="performAction(false)">{{ actionBusy ? tr('studioManagement.text250') : tr('studioManagement.text252') }}</button>
        </div>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
/* The page head and its one solid button are the Studio frame's
   (StudioPageHead); what is left here is the toolbar, which stays put, the
   cards under it, and a skill's detail. */
.skill-library { color: var(--el-text-color-primary); font-size: var(--pg-font-aux); }
.library-toolbar { position: sticky; top: 0; z-index: 2; }
.library-body { padding: 20px 24px 40px; }
.skill-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(296px, 1fr)); gap: 16px; }
.skill-library :deep(.entry-cards) { padding: 0; grid-template-columns: repeat(auto-fill, minmax(296px, 1fr)); gap: 16px; }
.empty { padding: 65px 12px; color: var(--el-text-color-secondary); text-align: center; }
.empty strong { color: var(--el-text-color-primary); font-size: var(--pg-font-title); font-weight: 500; }
.empty .empty-action { margin: 20px auto 0; }
.error { color: var(--pg-danger-text); line-height: 1.8; overflow-wrap: anywhere; }
.notice { display: flex; align-items: center; gap: 8px; color: var(--pg-success-text); line-height: 1.7; }
.text-button { padding: 2px 0; border: 0; background: none; color: var(--pg-accent-text); font: inherit; cursor: pointer; }
.intro { color: var(--el-text-color-secondary); line-height: 1.8; }

.detail { max-width: 760px; margin: 0 auto; line-height: 1.8; }
.package-detail { max-width: none; }
.package-detail > :deep(.sd) { max-width: none; }
.detail-section { margin-top: 28px; }
.detail-section h3 { margin: 0 0 12px; font-size: var(--pg-font-ui); font-weight: 600; }
.detail-size { color: var(--el-text-color-secondary); font-weight: 400; }
.skill-detail-loading { min-height: 350px; }
.package-loading { display: grid; grid-template-columns: 260px minmax(0, 1fr); height: calc(100dvh - 245px); overflow: hidden; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); }
.package-loading-sidebar { padding: 12px; border-right: 1px solid var(--el-border-color-lighter); background: var(--el-fill-color-lighter); }
.package-loading-document { min-width: 0; padding: 16px; }
.package-detail :deep(.skill-package-browser) { height: calc(100dvh - 160px); min-height: 350px; }
.package-detail :deep(.package-tree) { max-height: none; min-height: 0; }
.package-detail :deep(.package-preview .document-content) { flex: 1; max-height: none; min-height: 0; }
.package-detail :deep(.package-preview .skill-document-viewer) { display: flex; flex-direction: column; }
.package-detail :deep(.package-sidebar) { overflow: hidden; }

/* The action dialog teleports to body, so its footer row lives in a wrapper
 * of this component's own. */
.dialog-actions { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 10px; }
.button { display: flex; flex: 0 0 auto; align-items: center; justify-content: center; gap: 10px; padding: 9px 13px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-tag); background: var(--el-bg-color); color: inherit; font: inherit; cursor: pointer; }
.button.danger { color: var(--pg-danger-text); }
button:disabled { opacity: 0.45; cursor: not-allowed; }

@media (max-width: 1000px) { .package-loading { grid-template-columns: 220px minmax(0, 1fr); } }
@media (max-width: 680px) {
  .package-loading { grid-template-columns: 1fr; grid-template-rows: 140px minmax(0, 1fr); height: calc(100dvh - 280px); min-height: 320px; }
  .package-loading-sidebar { overflow: hidden; border-right: 0; border-bottom: 1px solid var(--el-border-color-lighter); }
  .package-detail :deep(.skill-package-browser) { height: calc(100dvh - 200px); min-height: 320px; }
  .package-detail :deep(.package-tree) { max-height: 180px; }
  .package-detail :deep(.package-preview) { min-height: 0; overflow: hidden; }
}
@media (max-width: 600px) {
  .library-body { padding: 16px 16px 32px; }
  .skill-grid { grid-template-columns: 1fr; }
}
</style>
