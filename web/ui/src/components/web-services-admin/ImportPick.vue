<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import { copyPlainText } from "@/agent/copyText";
import { usePhoneLayout } from "@/agent/phoneLayout";
import { PgButton, PgIconButton, toast } from "@/components/base";
import { Close, Copy, Upload } from "@/components/icons/lineIcons";
import { IconChevronDown, IconChevronRight } from "../settings/icons";
import { sayBytes } from "./amounts";

/** What an import refuses, and the one thing to do about it there. */
export interface PickProblem {
  text: string;
  /** "choose": another file; "fill": to filling in; "clean": to cleaning;
   *  "retry": once more; "review": to the import that waits. */
  action?: "choose" | "fill" | "clean" | "retry" | "review";
}

/**
 * The first step of an import (ui-details 63 ①): only the file. What it can be
 * is said under it, and how a local repository is packed opens under that.
 * While it goes up, how much has; while it is checked, what is done; when it
 * is refused, why, in red, with the file kept and one thing to do. A phone has
 * no dropping: a button in place of the zone.
 */
const props = defineProps<{
  file: File | null;
  /** "sending": going up, `part` of it; "checking": up, and being read. */
  phase: "" | "sending" | "checking";
  part: number;
  problem: PickProblem | null;
  /** Local repositories besides exports, which are packed as the steps say. */
  local: boolean;
  /** One step and no checking (an older proxy): only exports. */
  old?: boolean;
}>();
const emit = defineEmits<{ pick: [file: File]; act: [action: NonNullable<PickProblem["action"]>] }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.cache.importing.${key}`, params);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const uid = useId();
const phone = usePhoneLayout();

/** How each local repository is packed: commands, which are written so in every language. */
const PACKING = [
  { form: "maven-repository", command: "tar -czf m2.tar.gz -C ~/.m2 repository" },
  { form: "go-download-cache", command: 'tar -czf go.tar.gz -C "$(go env GOMODCACHE)" cache/download' },
  { form: "python-packages", command: "tar -czf py.tar.gz pkgs" },
] as const;
const howTo = ref(false);
const over = ref(false);
const input = ref<HTMLInputElement | null>(null);
const accept = computed(() => (props.local ? ".tar,.tar.gz,.tgz,application/x-tar,application/gzip" : ".tar,application/x-tar"));
const going = computed(() => !!props.phase);

function choose() {
  if (!going.value) input.value?.click();
}
function onPicked(event: Event) {
  const target = event.target as HTMLInputElement;
  const chosen = target.files?.[0];
  target.value = "";
  if (chosen && !going.value) emit("pick", chosen);
}
function onDrop(event: DragEvent) {
  over.value = false;
  const chosen = event.dataTransfer?.files?.[0];
  if (chosen && !going.value) emit("pick", chosen);
}
async function copy(command: string) {
  toast((await copyPlainText(command)) ? t("common.copied") : say("copyFailed"), { tone: "success" });
}
const formName = (form: string) => t(`webServiceSettings.cache.reviewing.local.form.${form}`);
const actionWords = (action: NonNullable<PickProblem["action"]>) => say(`act.${action}`);
defineExpose({ choose });
</script>

<template>
  <div class="pick" data-testid="ws-admin-cache-import-pick-step">
    <div v-if="phase && file" class="going" data-testid="ws-admin-cache-import-going">
      <div class="going__line">
        <span class="going__name">{{ file.name }}</span>
        <span v-if="phase === 'sending'" class="going__amount">{{ say("sent", { part: size(file.size * part), whole: size(file.size) }) }}</span>
      </div>
      <div v-if="phase === 'sending'" class="bar" role="progressbar" :aria-valuenow="Math.round(part * 100)" aria-valuemin="0" aria-valuemax="100" :aria-label="say('sendingOf', { name: file.name })"><span :style="{ width: `${Math.round(part * 100)}%` }" /></div>
      <div v-else class="bar is-moving" role="progressbar" :aria-label="say('checking')"><span /></div>
      <p class="hint" role="status">{{ say(phase === "sending" ? "sendingNote" : "checkingNote") }}</p>
    </div>
    <template v-else>
      <PgButton v-if="phone && !file" block class="pick__phone" data-testid="ws-admin-cache-import-pick" @click="choose">{{ say("choose") }}</PgButton>
      <div v-else class="zone" :class="{ 'is-over': over, 'is-problem': problem }" @dragenter.prevent="over = true" @dragover.prevent="over = true" @dragleave="over = false" @drop.prevent="onDrop">
        <Upload class="zone__icon" aria-hidden="true" />
        <template v-if="file">
          <span class="zone__name">{{ file.name }}</span>
          <span class="zone__line">{{ size(file.size) }}<PgButton size="sm" data-testid="ws-admin-cache-import-pick" @click="choose">{{ say("chooseOther") }}</PgButton></span>
        </template>
        <template v-else>
          <span class="zone__title">{{ say("drop") }}</span>
          <span class="zone__line">{{ say("or") }}<PgButton size="sm" data-testid="ws-admin-cache-import-pick" @click="choose">{{ say("choose") }}</PgButton></span>
        </template>
      </div>
      <div v-if="problem" class="problem" data-testid="ws-admin-cache-import-problem">
        <p class="problem__text" role="alert"><Close class="problem__mark" aria-hidden="true" /><span>{{ problem.text }}</span></p>
        <PgButton v-if="problem.action" size="sm" class="problem__act" :data-testid="`ws-admin-cache-import-act-${problem.action}`" @click="emit('act', problem.action)">{{ actionWords(problem.action) }}</PgButton>
      </div>
      <p class="hint">{{ say(old ? "hint" : "hintAll") }}</p>
      <template v-if="local && !old">
        <button type="button" class="how" :aria-expanded="howTo" :aria-controls="`${uid}-how`" data-testid="ws-admin-cache-import-how" @click="howTo = !howTo">
          <component :is="howTo ? IconChevronDown : IconChevronRight" class="how__chevron" />{{ say("howTo") }}
        </button>
        <div v-if="howTo" :id="`${uid}-how`" class="packing" data-testid="ws-admin-cache-import-packing">
          <div v-for="row in PACKING" :key="row.form" class="packing__row">
            <span class="packing__name">{{ formName(row.form) }}</span>
            <code class="packing__command">{{ row.command }}</code>
            <PgIconButton :size="28" :icon-size="14" :label="say('copyOf', { what: formName(row.form) })" class="packing__copy" @click="copy(row.command)"><Copy /></PgIconButton>
          </div>
          <p class="packing__note">{{ say("pythonNote") }}</p>
          <p class="packing__note">{{ say("npmNote") }}</p>
        </div>
      </template>
    </template>
    <input ref="input" type="file" :accept="accept" hidden data-testid="ws-admin-cache-import-file" @change="onPicked" />
  </div>
</template>

<style scoped>
.zone {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 22px 16px;
  border: 1px dashed var(--el-border-color-darker);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-extra-light);
  text-align: center;
  transition: border-color var(--pg-dur-fast) var(--pg-ease), background var(--pg-dur-fast) var(--pg-ease);
}

.zone.is-over {
  border-color: var(--el-color-primary);
  background: var(--pg-accent-wash);
}

.zone__icon {
  width: 18px;
  height: 18px;
  color: var(--el-text-color-secondary);
}

.zone__title,
.zone__name {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
  overflow-wrap: anywhere;
}

.zone__line {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.problem {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  margin-top: 10px;
}

.problem__text {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin: 0;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}

.problem__mark {
  flex: none;
  width: 12px;
  height: 12px;
  margin-top: 4px;
  padding: 1px;
  border: 1px solid currentColor;
  border-radius: 50%;
}

.problem__act {
  margin-left: 18px;
}

.hint {
  margin: 10px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.how {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-top: 10px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  cursor: pointer;
}

.how__chevron {
  width: 14px;
  height: 14px;
  color: var(--el-text-color-secondary);
}

.packing {
  margin-top: 8px;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.packing__row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: center;
  gap: 0 8px;
  padding: 4px 0;
}

.packing__name {
  grid-column: 1 / -1;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

.packing__command {
  min-width: 0;
  color: var(--el-text-color-primary);
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  line-height: var(--pg-line-code);
  overflow-wrap: anywhere;
  user-select: all;
}

.packing__note {
  margin: 6px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.going__line {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 8px;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.going__name {
  min-width: 0;
  color: var(--el-text-color-primary);
  font-weight: 600;
  overflow-wrap: anywhere;
}

.going__amount {
  flex: none;
  color: var(--el-text-color-secondary);
  font-variant-numeric: tabular-nums;
}

.bar {
  position: relative;
  height: 4px;
  overflow: hidden;
  border-radius: 2px;
  background: var(--el-fill-color);
}

.bar span {
  position: absolute;
  inset: 0 auto 0 0;
  height: 4px;
  border-radius: 2px;
  background: var(--pg-solid);
}

/* Being read, for as long as it takes: the whole bar breathes, as what is
   loading does (ui-details 31–33 allow no loop of its own). */
.bar.is-moving span {
  width: 100%;
  background: var(--el-fill-color-darker);
  animation: var(--pg-skeleton);
}

@media (prefers-reduced-motion: reduce) {
  .bar.is-moving span {
    animation: none;
  }
}
</style>
