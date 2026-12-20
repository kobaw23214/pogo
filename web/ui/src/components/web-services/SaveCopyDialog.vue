<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { usePhoneLayout } from "@/agent/phoneLayout";
import type { WorkspaceCopy } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import { vTip } from "@/components/base/tip";
import { shortPath } from "./model";
import VersionLabelField from "./VersionLabelField.vue";
import { labelProblem, labelToSend, nextLabel, normalLabel, versionName } from "./versionLabel";

/**
 * Storing a working copy as the next version (ui-details 57): one line of what changed, which is the
 * version's name, and the files it holds. Its owner says whether to put it in use once it is stored
 * (only once it builds, passes its tests and starts); a collaborator is told the owner decides. A copy
 * that fell behind is stored once the newer version was merged in, and is not put in use from here.
 * What the version is called is filled in with the next one of the day, and may be written over.
 * On a phone it rises from the bottom, its buttons one under another, 取消 at the foot (ui-details 66).
 */
const props = defineProps<{ open: boolean; copy: WorkspaceCopy; resolve: boolean; busy: boolean }>();
const emit = defineEmits<{ close: []; save: [request: { note: string; activate: boolean; label: string }] }>();
const { t } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, count?: number) => count === undefined ? t(`webServicePanel.copy.${key}`, params) : t(`webServicePanel.copy.${key}`, params, count);
const uid = useId();
const phone = usePhoneLayout();
const note = ref(""), choice = ref<"activate" | "keep">("activate"), label = ref("");
const input = ref<{ focus(): void } | null>(null);
/** What the versions are called (versionLabel.ts): the newest, the one the copy was made from, and the next one unless it is called otherwise. */
const latest = computed(() => versionName(props.copy.latest_version_label, props.copy.latest_version));
const basedOn = computed(() => versionName(props.copy.based_on_label, props.copy.based_on));
const proposed = computed(() => props.copy.next_version_label || nextLabel(latest.value));
/** What it will be called, as the title and the button say it: what is written where it will do. */
const next = computed(() => labelProblem(label.value, latest.value) ? proposed.value : normalLabel(label.value));
const owner = computed(() => props.copy.can_activate && !props.resolve);
const shown = computed({ get: () => props.open, set: value => { if (!value && !props.busy) emit("close"); } });
watch(() => props.open, open => { if (open) { note.value = ""; choice.value = "activate"; label.value = proposed.value; } }, { immediate: true });
function save() {
  if (props.busy || labelProblem(label.value, latest.value)) return;
  emit("save", { note: note.value, activate: owner.value && choice.value === "activate", label: labelToSend(label.value, proposed.value) });
}
</script>

<template>
  <el-dialog v-model="shown" :title="say('saveTitle', { n: next })" width="min(440px, calc(100vw - 32px))" append-to-body class="pg-sheet" modal-class="pg-sheet-modal" :show-close="false" :close-on-click-modal="false" :close-on-press-escape="!busy" data-testid="workspace-save-dialog" @opened="input?.focus()">
    <form novalidate @submit.prevent="save">
      <label class="label" :for="`${uid}-note`">{{ say("note") }}</label>
      <el-input :id="`${uid}-note`" ref="input" v-model="note" maxlength="200" :placeholder="say('notePlaceholder')" :disabled="busy" data-testid="workspace-save-note" />
      <VersionLabelField v-model="label" :latest="latest" :disabled="busy" />
      <ul v-if="copy.changes?.length" class="files" :aria-label="say('changed', { n: copy.changed_count }, copy.changed_count)">
        <li v-for="change in copy.changes" :key="change.path">
          <span class="status" :class="`is-${change.status}`">{{ say(`status.${change.status}`) }}</span>
          <code v-tip="change.path">{{ shortPath(change.path) }}</code>
        </li>
        <li v-if="copy.changes_omitted" class="more">{{ say("filesMore", { n: copy.changes_omitted }, copy.changes_omitted) }}</li>
      </ul>
      <p v-if="resolve" class="hint">{{ say("resolveNote", { n: latest }) }}</p>
      <fieldset v-if="owner" class="choices">
        <legend class="visually-hidden">{{ say("saveTitle", { n: next }) }}</legend>
        <label class="choice">
          <input v-model="choice" type="radio" value="activate" :name="`${uid}-choice`" :disabled="busy" data-testid="workspace-save-activate" />
          <span><span class="choice-title">{{ say("activate") }}</span><span class="choice-note">{{ say("activateNote", { n: basedOn }) }}</span></span>
        </label>
        <label class="choice">
          <input v-model="choice" type="radio" value="keep" :name="`${uid}-choice`" :disabled="busy" data-testid="workspace-save-keep" />
          <span class="choice-title">{{ say("keep") }}</span>
        </label>
      </fieldset>
      <p v-else-if="!copy.can_activate" class="hint">{{ say("editorSave", { n: basedOn }) }}</p>
    </form>
    <template #footer>
      <PgButton v-if="!phone" :disabled="busy" @click="emit('close')">{{ say("cancel") }}</PgButton>
      <PgButton variant="solid" :loading="busy" :disabled="!!labelProblem(label, latest)" data-testid="workspace-save-yes" @click="save">{{ say("save", { n: next }) }}</PgButton>
      <PgButton v-if="phone" variant="text" :disabled="busy" data-testid="workspace-save-cancel" @click="emit('close')">{{ say("cancel") }}</PgButton>
    </template>
  </el-dialog>
</template>

<style scoped>
.label { display: block; margin: 0 0 6px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.files { margin: 10px 0 0; padding: 4px 10px; list-style: none; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-control); max-height: 11.5em; overflow: auto; }
.files li { display: flex; align-items: baseline; gap: 10px; min-width: 0; padding: 4px 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.files li + li { border-top: 1px solid var(--el-border-color-extra-light); }
.status { flex: none; min-width: 2.6em; color: var(--el-text-color-secondary); }
.status.is-added { color: var(--pg-success-text); }
.status.is-deleted { color: var(--pg-danger-text); }
.files code { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--pg-mono); color: var(--el-text-color-regular); }
.more { color: var(--el-text-color-secondary); }
.hint { margin: 10px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.choices { margin: 12px 0 0; padding: 0; border: 0; display: flex; flex-direction: column; gap: 8px; }
.choice { display: flex; align-items: flex-start; gap: 8px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); cursor: pointer; }
.choice input { flex: none; width: 16px; height: 16px; margin: 3px 0 0; accent-color: var(--pg-solid); }
.choice-title { display: block; color: var(--el-text-color-primary); }
.choice-note { display: block; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.visually-hidden { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; }
</style>
