<script setup lang="ts">
import { useI18n } from "vue-i18n";
const { t: tr } = useI18n();
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue';
import { Check, Close, Skill, Upload, WarningFilled } from '@/components/icons/lineIcons';
import { PgButton, PgIconButton } from '@/components/base';
import { previewSkillZip, type SkillZipPreview } from '@/agent/skillZipPreview';
import { api } from '@/api/client';
import { localizeHostError } from '@/api/hostErrorCopy';
import type { SkillUploadResult } from '@/api/types';
import type { SkillExecutionStatus } from '@/api/skillTypes';
import { canConfigureUploadedSkill, skillUploadState } from '@/agent/skillExecution';
import { knownHostReason } from '@/agent/hostStatusCopy';
import { registerStudioNavigationGuard } from '@/agent/studioNavigation';
import ConfirmDialog from '@/components/ConfirmDialog.vue';
import SkillExecutionNotice from '@/components/SkillExecutionNotice.vue';
import { formatSkillBytes as bytes, skillFileError as fileError, skillError as errorText } from './skillManagement';

const props = defineProps<{ maxBytes: number; execution?: SkillExecutionStatus | null }>();
const emit = defineEmits<{ close: []; installed: [result: SkillUploadResult]; create: [ids: string[], name: string] }>();
const input = ref<HTMLInputElement | null>(null);
const file = ref<File | null>(null);
const phase = ref<'idle' | 'review' | 'uploading' | 'installing' | 'confirm' | 'resolving' | 'done' | 'error' | 'cancelled'>('idle');
const error = ref('');
const rejectedReasons = ref<string[]>([]);
function showError(cause: unknown) {
  const failure = cause as { code?: string; details?: { issues?: { message: string }[] } };
  rejectedReasons.value = failure?.code === 'skill_unusable'
    ? failure.details?.issues?.map(issue => issue.message) ?? [] : [];
  error.value = errorText(cause);
}
const loaded = ref(0);
const total = ref(0);
const speed = ref(0);
const dragDepth = ref(0);
const result = ref<SkillUploadResult | null>(null);
const executionPending = computed(() => result.value !== null && skillUploadState(result.value) === 'pending');
// The parked decision from a confirm_replace answer: the server keeps the
// staged bytes, the token spends exactly once.
const pending = ref<SkillUploadResult | null>(null);
const busy = computed(() => phase.value === 'uploading' || phase.value === 'installing' || phase.value === 'resolving');
const percent = computed(() => total.value ? Math.min(100, Math.floor(100 * loaded.value / total.value)) : 0);
const controller = shallowRef<AbortController | null>(null);
let disposed = false;

/* Before anything is uploaded (ui-details 39): what the file says it is, read
 * in the browser, and whether it runs commands. Nothing is installed until
 * "Add skill"; the server still checks everything when it is. */
const preview = ref<SkillZipPreview | null>(null);
const previewError = ref('');
const reading = ref(false);
let previewGeneration = 0;
function review(candidate: File) {
  if (busy.value) return;
  file.value = candidate; result.value = null; pending.value = null;
  rejectedReasons.value = [];
  error.value = fileError(candidate, props.maxBytes);
  if (error.value) { phase.value = 'error'; return; }
  phase.value = 'review'; preview.value = null; previewError.value = ''; reading.value = true;
  const generation = ++previewGeneration;
  previewSkillZip(candidate).then(
    read => { if (!disposed && generation === previewGeneration) preview.value = read; },
    cause => { if (!disposed && generation === previewGeneration) previewError.value = cause instanceof Error ? cause.message : String(cause); },
  ).finally(() => { if (generation === previewGeneration) reading.value = false; });
}
function clearFile() {
  previewGeneration++;
  file.value = null; preview.value = null; previewError.value = ''; reading.value = false; error.value = ''; rejectedReasons.value = []; phase.value = 'idle';
}
function addReviewed() { if (file.value && phase.value === 'review') void upload(file.value); }
const toolsLine = computed(() => {
  const tools = preview.value?.tools ?? [];
  if (!tools.length) return tr('skillLibrary.upload.noTools');
  const count = (kind: string) => tools.filter(tool => tool.kind === kind).length;
  const parts = (['readOnly', 'changes', 'runsCode'] as const)
    .filter(kind => count(kind) > 0)
    .map(kind => tr(`skillLibrary.upload.${kind}`, { n: count(kind) }, count(kind)));
  return tr('skillLibrary.upload.tools', { count: tools.length, parts: parts.join(tr('skillLibrary.upload.separator')) }, tools.length);
});

async function upload(candidate: File) {
  if (busy.value) return;
  file.value = candidate; result.value = null; pending.value = null;
  rejectedReasons.value = [];
  error.value = fileError(candidate, props.maxBytes);
  if (error.value) { phase.value = 'error'; return; }
  phase.value = 'uploading'; loaded.value = 0; total.value = candidate.size; speed.value = 0;
  const started = performance.now();
  const current = new AbortController(); controller.value = current;
  try {
    const installed = await api.uploadSkill(candidate, {
      signal: current.signal,
      onProgress(bytes, size) {
        if (disposed) return;
        loaded.value = bytes; total.value = size;
        const seconds = (performance.now() - started) / 1000;
        if (seconds > .5) speed.value = bytes / seconds;
      },
      onUploaded() { if (!disposed) { loaded.value = total.value; phase.value = 'installing'; } },
    });
    if (disposed) return;
    if (installed.status === 'confirm_replace' && installed.confirm_token && installed.existing?.length) {
      // Same package, other version: nothing is installed yet — the decision
      // below decides whether the staged bytes become the new version.
      pending.value = installed; phase.value = 'confirm';
      return;
    }
    finishInstall(installed);
  } catch (e) {
    if (disposed) return;
    const uncertain = (phase.value as typeof phase.value | 'installing') === 'installing';
    phase.value = e instanceof DOMException && e.name === 'AbortError' ? 'cancelled' : 'error';
    if (phase.value === 'cancelled') error.value = tr('studioManagement.text267');
    else showError(e);
    if (uncertain && !(e as { status?: number }).status) error.value += tr('studioManagement.text268');
  } finally { if (controller.value === current) controller.value = null; }
}

function finishInstall(installed: SkillUploadResult) {
  if (!installed.name && installed.status !== 'kept_old') throw new Error(tr('studioManagement.text269'));
  result.value = installed; phase.value = 'done';
  if (installed.status !== 'kept_old') {
    emit('installed', installed);
    window.dispatchEvent(new CustomEvent('pogo-skills-changed'));
  }
}

async function resolve(action: 'replace' | 'keep-old') {
  const token = pending.value?.confirm_token;
  if (!token || busy.value) return;
  phase.value = 'resolving'; error.value = ''; rejectedReasons.value = [];
  try {
    finishInstall(await api.resolveSkillUpload(token, action));
  } catch (e) {
    if (!disposed) { phase.value = 'error'; showError(e); }
  }
}

function fmtDate(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}
function pick() { if (!busy.value) input.value?.click(); }
function picked(event: Event) {
  const target = event.target as HTMLInputElement; const candidate = target.files?.[0]; target.value = '';
  if (candidate) review(candidate);
}
function drag(event: DragEvent, delta: number) {
  if (!event.dataTransfer?.types.includes('Files')) return;
  event.preventDefault(); if (!busy.value) dragDepth.value = Math.max(0, dragDepth.value + delta);
}
function dropped(event: DragEvent) {
  event.preventDefault(); dragDepth.value = 0;
  if (busy.value) return;
  if (event.dataTransfer?.files.length !== 1) { error.value = tr('studioManagement.text270'); return; }
  review(event.dataTransfer.files[0]!);
}
const leaveConfirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
function confirmInterrupt(): boolean | Promise<boolean> {
  if (!busy.value) return true;
  // installing/resolving are already server-side; leaving cannot undo them.
  const serverSide = phase.value === 'installing' || phase.value === 'resolving';
  return leaveConfirm.value?.ask({
    title: tr('studioManagement.text271'),
    body: serverSide ? tr('studioManagement.text272') : tr('studioManagement.text273'),
    confirmText: tr('studioManagement.text274'),
    cancelText: tr('studioManagement.text275'),
    danger: true,
  }) ?? false;
}
async function close() { if (await confirmInterrupt()) emit('close'); }
const unregister = registerStudioNavigationGuard(async () => {
  if (!(await confirmInterrupt())) return false;
  controller.value?.abort();
  emit('close');
  return true;
});
function beforeUnload(event: BeforeUnloadEvent) { if (busy.value) { event.preventDefault(); event.returnValue = ''; } }
window.addEventListener('beforeunload', beforeUnload);
onBeforeUnmount(() => { disposed = true; controller.value?.abort(); unregister(); window.removeEventListener('beforeunload', beforeUnload); });
</script>

<template>
  <el-dialog :model-value="true" :title="tr('skillLibrary.upload.title')" width="min(384px, 94vw)" class="skill-upload-dialog" append-to-body :close-on-click-modal="false" :before-close="close">
    <SkillExecutionNotice v-if="!result" :execution="execution" />
    <input ref="input" type="file" accept=".zip,application/zip" hidden @change="picked" />
    <div v-if="phase === 'review' && file" class="review">
      <div class="file-row">
        <el-icon class="file-icon" aria-hidden="true"><Skill /></el-icon>
        <span class="file-text"><strong>{{ file.name }}</strong><span class="hint">{{ bytes(file.size) }}</span></span>
        <PgIconButton :size="28" class="file-clear" :label="tr('skillLibrary.upload.clear')" @click="clearFile"><el-icon><Close /></el-icon></PgIconButton>
      </div>
      <p class="review-label">{{ tr('skillLibrary.upload.readFrom') }}</p>
      <p v-if="reading" class="hint" role="status">{{ tr('skillLibrary.upload.reading') }}</p>
      <div v-else-if="preview" class="review-card">
        <strong>{{ preview.name }}<span v-if="preview.version" class="hint"> · v{{ preview.version }}</span></strong>
        <p v-if="preview.description">{{ preview.description }}</p>
        <p class="hint">{{ toolsLine }}</p>
      </div>
      <p v-else-if="previewError" class="review-note" role="note">{{ tr('skillLibrary.upload.unreadable', { reason: previewError }) }}</p>
      <p v-if="preview?.runsCode" class="review-warning" role="note"><el-icon aria-hidden="true"><WarningFilled /></el-icon>{{ tr('skillLibrary.upload.warning') }}</p>
    </div>
    <div v-else class="dropzone" :class="{ over: dragDepth > 0, busy, complete: phase === 'done' && !executionPending }" @dragenter="drag($event, 1)" @dragleave="drag($event, -1)" @dragover.prevent @drop="dropped">
      <span class="upload-icon"><el-icon><Check v-if="phase === 'done'" /><Upload v-else /></el-icon></span>
      <strong>{{ file?.name ?? tr('studioManagement.text277') }}</strong>
      <span class="hint">{{ file ? bytes(file.size) : maxBytes > 0 ? tr('studioManagement.text278', { value0: bytes(maxBytes) }) : tr('studioManagement.text279') }}</span>
      <PgButton v-if="!busy" @click="pick">{{ file ? tr('studioManagement.text280') : tr('studioManagement.text220') }}</PgButton>
      <div v-if="busy" class="transfer" role="status" aria-live="polite">
        <div class="transfer-label"><span>{{ phase === 'installing' ? tr('studioManagement.text281') : phase === 'resolving' ? tr('studioManagement.text282') : tr('studioManagement.text283', { value0: percent }) }}</span><span>{{ phase === 'uploading' ? `${bytes(loaded)} / ${bytes(total)}` : '' }}</span></div>
        <div class="progress" role="progressbar" :aria-label="tr('studioManagement.text284')" :aria-valuenow="percent" aria-valuemin="0" aria-valuemax="100"><span :style="{ width: `${percent}%` }" /></div>
        <div class="transfer-label"><span>{{ phase === 'uploading' ? `${bytes(speed)}/s` : tr('studioManagement.text285') }}</span><button v-if="phase === 'uploading'" type="button" class="text-button" @click="controller?.abort()">{{ tr('studioManagement.text286') }}</button></div>
      </div>
    </div>
    <div v-if="rejectedReasons.length" class="error" role="alert">
      <p>{{ tr('skillLibrary.upload.rejected') }}</p>
      <ul><li v-for="(reason, index) in rejectedReasons" :key="index">{{ localizeHostError(reason) }}</li></ul>
    </div>
    <p v-else-if="error" class="error" role="alert">{{ error }}</p>
    <div v-if="phase === 'confirm' && pending" class="confirm-box" role="alertdialog" :aria-label="tr('studioManagement.text287')">
      <strong>{{ tr('studioManagement.text288') }}</strong>
      <p>{{ tr('studioSentences.incomingSkillVersion', { name: pending.incoming?.name || pending.incoming?.id || '', version: pending.incoming?.version ?? '' }) }}</p>
      <ul><li v-for="v in pending.existing" :key="v.skill_id">v{{ v.version }}<span v-if="v.installed_at"> {{ tr('studioManagement.text291') }} {{ fmtDate(v.installed_at) }}</span><span v-if="v.revoked"> {{ tr('studioManagement.text292') }}</span></li></ul>
      <p class="hint">{{ tr('studioManagement.text293') }}</p>
    </div>
    <div v-if="result" class="installed" :class="{ pending: executionPending }" role="status">
      <template v-if="result.status === 'kept_old'">
        <strong>{{ tr('studioManagement.text294') }}</strong><p>{{ tr('studioManagement.text295') }}</p>
      </template>
      <template v-else>
        <strong>{{ tr('studioSentences.installedSkill', { name: result.name }) }}<span v-if="result.version"> · v{{ result.version }}</span><span v-if="executionPending"> {{ tr('studioManagement.text296') }}</span></strong>
        <p v-if="executionPending">{{ tr('studioManagement.text297') }}</p>
        <p v-else-if="result.ready === true">{{ tr('studioManagement.text298') }}</p>
        <p v-else>{{ tr('studioManagement.text299') }}</p>
        <SkillExecutionNotice :execution="result.execution" :issues="result.issues" />
      </template>
      <ul v-if="result.warnings?.length"><li v-for="warning in result.warnings" :key="warning">{{ knownHostReason(warning) }}</li></ul>
    </div>
    <details class="format-help"><summary>{{ tr('studioManagement.text300') }}</summary><p>{{ tr('studioManagement.text301') }} <code>SKILL.md</code> {{ tr('studioManagement.text302') }} <code>pogo-skill.json</code> {{ tr('studioManagement.text303') }}</p><p>{{ tr('studioManagement.text304') }}</p></details>
    <template #footer>
      <div class="dialog-actions">
        <template v-if="phase === 'confirm'">
          <PgButton :disabled="busy" @click="resolve('keep-old')">{{ tr('studioManagement.text305') }}</PgButton>
          <PgButton variant="solid" :disabled="busy" @click="resolve('replace')">{{ tr('studioManagement.text306') }}</PgButton>
        </template>
        <template v-else-if="phase === 'review'">
          <PgButton @click="close">{{ tr('common.cancel') }}</PgButton>
          <PgButton variant="solid" :disabled="reading" @click="addReviewed">{{ tr('skillLibrary.upload.add') }}</PgButton>
        </template>
        <template v-else>
          <PgButton @click="close">{{ result ? tr('studioManagement.text307') : tr('studioManagement.text054') }}</PgButton>
          <PgButton v-if="result && canConfigureUploadedSkill(result)" variant="solid" @click="emit('create', result.skill_ids!, result.name)">{{ executionPending ? tr('studioManagement.text308') : tr('studioManagement.text232') }}</PgButton>
        </template>
      </div>
    </template>
  </el-dialog>
  <ConfirmDialog ref="leaveConfirm" />
</template>

<style scoped>
.upload-intro,.hint,.format-help{color:var(--el-text-color-secondary);line-height:1.8}.upload-intro{margin:0 0 20px}.dropzone{display:flex;flex-direction:column;align-items:center;gap:12px;padding:34px 24px;border:1px dashed var(--el-border-color);border-radius:var(--pg-radius-card);background:var(--el-fill-color-lighter);text-align:center}.dropzone.over{border-color:var(--el-color-primary);background:var(--el-color-primary-light-9)}.dropzone.complete{border-color:var(--el-color-success)}.dropzone strong{overflow-wrap:anywhere;font-size:0.9375rem;font-weight:550}.upload-icon{width:46px;height:46px;display:grid;place-items:center;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-card);font-size:1.5rem;color:var(--pg-accent-text)}.button{padding:9px 15px;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-tag);background:var(--el-bg-color);color:var(--el-text-color-primary);font:inherit;cursor:pointer}.primary{color:var(--pg-on-solid);background:var(--pg-solid);border-color:transparent}.primary:disabled{opacity:.5;cursor:default}.transfer{width:100%;font-size:0.75rem}.transfer-label{display:flex;align-items:center;justify-content:space-between;gap:12px;margin:10px 0;color:var(--el-text-color-secondary)}.progress{height:5px;border-radius:var(--pg-radius-tag);background:var(--el-fill-color-darker);overflow:hidden}.progress>span{display:block;height:100%;background:var(--el-color-primary);transition:width var(--pg-dur-fast) var(--pg-ease)}.text-button{border:0;background:none;font:inherit;color:var(--pg-accent-text);cursor:pointer}.error{color:var(--pg-danger-text);line-height:1.7;overflow-wrap:anywhere}.confirm-box{margin-top:16px;padding:16px;background:var(--el-color-warning-light-9);border-radius:var(--pg-radius-control);line-height:1.8}.confirm-box strong{display:block}.confirm-box ul{margin:8px 0;padding-left:20px}.installed{margin-top:16px;padding:16px;background:var(--el-color-success-light-9);border-radius:var(--pg-radius-control);line-height:1.7}.installed p{margin:6px 0 0}.format-help{margin-top:20px;font-size:0.75rem}.format-help summary{cursor:pointer}.format-help code{color:var(--el-text-color-regular)}
/* The dialog teleports to body, so footer layout must live on slot content
 * (which keeps this component's scope attribute), not on :deep selectors. */
.dialog-actions{display:flex;justify-content:flex-end;align-items:center;gap:8px;flex-wrap:wrap}
.installed.pending{background:var(--el-color-warning-light-9)}
/* Board 39, the look before adding: the file as one 52 row, what was read from it as a quiet card, the warning, two buttons. */
.file-row{display:flex;align-items:center;gap:10px;height:52px;padding:0 8px 0 12px;border:1px solid var(--el-border-color-light);border-radius:var(--pg-radius-control)}
.file-icon{flex:none;font-size:1.125rem;color:var(--el-text-color-primary)}
.file-clear .el-icon{font-size:0.875rem}
.file-text{display:flex;flex:1;flex-direction:column;min-width:0}.file-text strong{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--el-text-color-primary);font-size:var(--pg-font-aux);line-height:var(--pg-line-aux);font-weight:500}.file-text .hint{font-size:var(--pg-font-note);line-height:var(--pg-line-note)}
.review-label{margin:12px 0 6px;color:var(--el-text-color-secondary);font-size:var(--pg-font-note);line-height:var(--pg-line-note)}
.review-card{padding:12px;border:1px solid var(--el-border-color-lighter);border-radius:var(--pg-radius-control);background:color-mix(in srgb,var(--el-bg-color),var(--el-fill-color-lighter))}.review-card strong{display:block;color:var(--el-text-color-primary);font-size:var(--pg-font-ui);line-height:var(--pg-line-ui);font-weight:600}.review-card p{margin:4px 0 0;color:var(--el-text-color-regular);font-size:var(--pg-font-aux);line-height:var(--pg-line-aux)}.review-card p.hint{margin-top:8px;color:var(--el-text-color-secondary)}
.review-note{margin:0;color:var(--el-text-color-secondary);line-height:1.7}
.review-warning{display:flex;align-items:flex-start;gap:8px;margin:12px 0 0;padding:10px 12px;border-radius:var(--pg-radius-control);background:var(--el-color-warning-light-9);color:var(--pg-warning-text);font-size:var(--pg-font-aux);line-height:var(--pg-line-aux)}.review-warning .el-icon{flex:none;margin-top:2px;font-size:1rem}
</style>

<style>
/* Board 39: 20 of padding all round, in every phase of this dialog. */
.skill-upload-dialog.el-dialog { --el-dialog-padding-primary: 20px; }
</style>
