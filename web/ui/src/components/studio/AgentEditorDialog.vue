<script setup lang="ts">
import { computed, nextTick, reactive, ref } from "vue";
import { useI18n } from "vue-i18n";
import { Close } from "@/components/icons/lineIcons";
import AgentAvatar from "@/components/AgentAvatar.vue";
import { PgButton, PgIconButton } from "@/components/base";
import { AGENT_FORM_LIMITS } from "@/agent/studioPresentation";
import StarterIconPicker from "./StarterIconPicker.vue";
import AgentColorPicker from "./AgentColorPicker.vue";
import AgentEditorTemplates from "./AgentEditorTemplates.vue";
import AgentEditorOption from "./AgentEditorOption.vue";
import AgentEditorModels from "./AgentEditorModels.vue";
import AgentEditorCapabilities from "./AgentEditorCapabilities.vue";
import AgentEditorMcp from "./AgentEditorMcp.vue";
import AgentEditorStarters from "./AgentEditorStarters.vue";
import { useAgentEditor, type AgentEditorEvents, type AgentEditorProps } from "./useAgentEditor";

/**
 * Creating and editing an Agent (ui-details 37): one dialog, 720 wide, that
 * fits on a screen without scrolling.
 *
 *   New Agent                                                    ×
 *   Start from a template  [Blank] [Writer] [Research] … More
 *   [✦] [Name, for example: Research assistant              ]
 *   What it does
 *   [                                                        ]
 *   You can leave this empty and come back to it any time.
 *   ┌ Model            demo-model                       Change ┐
 *   │ Skills and tools 3 skills, all base tools on      Change │
 *   │ MCP              No connections                   Change │
 *   └ Opening suggest. 3                                Change ┘
 *   Save as draft                       Cancel  [Create and start a session]
 *
 * Only the name is required. The four settings below it have defaults; each
 * opens in place, one at a time, and the dialog scrolls only then.
 *
 * A native <dialog> with showModal(): the focus trap, the inert page and Esc
 * are the browser's own; the unsaved-changes question is ours and catches
 * both Esc and the close button.
 */
const props = defineProps<AgentEditorProps>();
const emit = defineEmits<AgentEditorEvents>();
const { t } = useI18n();

const dlg = ref<HTMLDialogElement | null>(null);
const nameInput = ref<HTMLInputElement | null>(null);

// The form's state and rules live in useAgentEditor; this file and its
// sections are how it looks.
const ed = reactive(useAgentEditor(props, emit, { dlg, nameInput }));

type OptionKey = "models" | "skills" | "mcp" | "starters";
const opened = ref<OptionKey | null>(null);
const appearance = ref(false);
function toggle(key: OptionKey) {
  opened.value = opened.value === key ? null : key;
}

function openCreate(...args: Parameters<typeof ed.openCreate>) {
  opened.value = null;
  appearance.value = false;
  ed.openCreate(...args);
}
function openEdit(...args: Parameters<typeof ed.openEdit>) {
  // Opened to add a skill: show where it went.
  opened.value = args[2]?.length ? "skills" : null;
  appearance.value = false;
  ed.openEdit(...args);
}
defineExpose({ openCreate, openEdit, close: ed.close });

const title = computed(() => (ed.mode === "create" ? t("agentEditor.title.create") : t("agentEditor.title.edit", { name: ed.editingAgent?.name ?? "Agent" })));
const nameError = computed(() => ed.showErr("name"));

/* What each closed setting says about itself. */
const modelSummary = computed(() => {
  if (ed.showErr("model")) return ed.errors.model ?? "";
  if (!ed.form.model) return t("agentEditor.models.none");
  const others = ed.form.models.length - 1;
  const summary = others > 0 ? t("agentEditor.models.summaryMore", { model: ed.form.model, count: others }) : ed.form.model;
  return ed.form.fallbackModel ? t("agentEditor.models.summaryFallback", { summary, fallback: ed.form.fallbackModel }) : summary;
});
const skillsSummary = computed(() => {
  if (props.capabilitiesLoading) return t("agentEditor.skills.loading");
  if (props.capabilitiesError) return t("agentEditor.skills.failed", { message: props.capabilitiesError });
  const skills = ed.allSkillRows.filter(row => row.selected).length;
  const choosable = ed.toolGroups.groups.filter(group => !group.alwaysOn);
  const on = choosable.filter(group => group.state === "on").length;
  const tools = !choosable.length || on === choosable.length
    ? t("agentEditor.skills.toolsAll")
    : choosable.every(group => group.state === "off")
      ? t("agentEditor.skills.toolsReadOnly")
      : t("agentEditor.skills.toolsSome", { on: on + 1, total: choosable.length + 1 });
  return t("agentEditor.skills.summary", { skills, tools }, skills);
});
const mcpSummary = computed(() => {
  const count = ed.form.mcpServers.length;
  return count ? t("agentEditor.mcp.summary", { count }, count) : t("agentEditor.mcp.none");
});
const startersSummary = computed(() => {
  const count = ed.form.starters.filter(s => s.prompt.trim() || s.parts?.length).length;
  return count ? t("agentEditor.starters.summary", { count }, count) : t("agentEditor.starters.none");
});

/* The footer. Creating: a draft, or create and go. Editing: save; a draft
 * Agent's main button publishes it. */
const draftOffered = computed(() => ed.mode === "create" || ed.editingIsDraft || !ed.canPublish);
const primaryLabel = computed(() =>
  ed.mode === "create" ? t("agentEditor.footer.create") : ed.editingIsDraft ? t("agentEditor.footer.publish") : t("agentEditor.footer.save"),
);
const footNote = computed(() => (props.saving ? t("agentEditor.footer.saving") : !ed.capabilitiesReady ? t("agentEditor.footer.waiting") : ""));
// A form that is not filled in yet keeps its buttons: pressing one says what
// is missing. Anything else that blocks a save (the catalog still loading, a
// skill check in flight) disables them, and the note beside them says why.
const blocked = computed(() => ed.isValid && !ed.canSubmit);
const primaryBlocked = computed(() => ed.isValid && !ed.canPublish);

function showProblem() {
  if (ed.errors.name) void nextTick(() => nameInput.value?.focus());
  else if (ed.errors.model) opened.value = "models";
}
function primary() {
  if (ed.mode === "create") ed.submitCreate(true);
  else ed.submitEdit(ed.editingIsDraft ? "ready" : undefined);
  showProblem();
}
function saveDraft() {
  if (ed.mode === "create") ed.submitCreate(false);
  else ed.submitEdit("draft");
  showProblem();
}
</script>

<template>
  <dialog
    ref="dlg"
    class="editor"
    :class="{ closing: ed.closing }"
    aria-labelledby="editor-title"
    @cancel="ed.onCancel"
    @close="ed.onClosed"
  >
    <div class="ed-shell">
      <header class="ed-head">
        <h2 id="editor-title" class="ed-title">{{ title }}</h2>
        <PgIconButton :size="28" :label="t('common.close')" :disabled="saving" @click="ed.requestClose">
          <el-icon><Close /></el-icon>
        </PgIconButton>
      </header>

      <div v-if="error" class="ed-banner bad" role="alert">
        <span class="ed-banner-text">{{ error }}</span>
        <PgIconButton :size="28" :label="t('agentEditor.dismissError')" @click="emit('dismissError')">
          <el-icon><Close /></el-icon>
        </PgIconButton>
      </div>
      <div v-if="ed.confirmDiscard" class="ed-banner" role="alertdialog" :aria-label="t('agentEditor.discard.question')">
        <span class="ed-banner-text">{{ t("agentEditor.discard.question") }}</span>
        <PgButton size="sm" variant="text" @click="ed.confirmDiscard = false">{{ t("agentEditor.discard.keep") }}</PgButton>
        <PgButton size="sm" danger @click="ed.close">{{ t("agentEditor.discard.confirm") }}</PgButton>
      </div>

      <!-- A fieldset does not scroll as a flex child; the div around it does. -->
      <div class="ed-body">
      <fieldset class="ed-fields" :disabled="saving" :inert="saving" :aria-busy="saving">
        <AgentEditorTemplates
          v-if="ed.mode === 'create' && (templates.length || !templatesReadOnly)"
          class="ed-templates"
          :templates="templates"
          :selected="ed.templateId"
          :read-only="templatesReadOnly"
          :saving="saving"
          :can-save="!ed.errors.instructions"
          :draft-name="ed.form.name"
          @apply="ed.applyTemplate"
          @create="ed.saveTemplate"
          @remove="ed.removeTemplate"
        />

        <div class="ed-name">
          <button
            type="button"
            class="ed-avatar"
            :aria-label="t('agentEditor.appearance.button')"
            :aria-expanded="appearance"
            aria-controls="agent-appearance"
            @click="appearance = !appearance"
          >
            <AgentAvatar :icon="ed.form.icon" :color="ed.form.color" :size="36" :radius="8" :glyph="18" />
          </button>
          <input
            id="agent-name"
            ref="nameInput"
            v-model="ed.form.name"
            class="ed-input"
            type="text"
            :maxlength="AGENT_FORM_LIMITS.name"
            :placeholder="t('agentEditor.name.placeholder')"
            :aria-label="t('agentEditor.name.label')"
            aria-required="true"
            :aria-invalid="!!nameError"
            :aria-describedby="nameError ? 'agent-name-error' : undefined"
          />
        </div>
        <p v-if="nameError" id="agent-name-error" class="ed-line bad" role="alert">{{ nameError }}</p>

        <div v-show="appearance" id="agent-appearance" class="ed-appearance" role="group" :aria-label="t('agentEditor.appearance.button')">
          <span class="ed-appearance-part">
            <span class="ed-appearance-label">{{ t("agentEditor.appearance.icon") }}</span>
            <StarterIconPicker v-model="ed.form.icon" module="agents" :color="ed.form.color" :allow-none="false" :label="t('agentEditor.appearance.icon')" />
          </span>
          <span class="ed-appearance-part">
            <span id="agent-color-label" class="ed-appearance-label">{{ t("agentEditor.appearance.color") }}</span>
            <AgentColorPicker v-model="ed.form.color" labelledby="agent-color-label" />
          </span>
        </div>

        <label class="ed-label" for="agent-role">{{ t("agentEditor.role.label") }}</label>
        <textarea
          id="agent-role"
          v-model="ed.form.instructions"
          class="ed-input ed-textarea"
          rows="3"
          :placeholder="t('agentEditor.role.placeholder')"
          :aria-invalid="!!ed.errors.instructions"
          aria-describedby="agent-role-line"
        />
        <p id="agent-role-line" class="ed-line" :class="{ bad: !!ed.errors.instructions }" :role="ed.errors.instructions ? 'alert' : undefined">
          <span>{{ ed.errors.instructions || t("agentEditor.role.hint") }}</span>
          <span v-if="ed.roleLength > AGENT_FORM_LIMITS.instructions * 0.8" class="ed-count">{{ ed.roleLength }}/{{ AGENT_FORM_LIMITS.instructions }}</span>
        </p>

        <div class="ed-options" role="group" :aria-label="t('agentEditor.options.label')">
          <AgentEditorOption
            :title="t('agentEditor.models.title')"
            :value="modelSummary"
            :tone="ed.showErr('model') ? 'bad' : undefined"
            :open="opened === 'models'"
            :action="opened === 'models' ? t('agentEditor.options.collapse') : t('agentEditor.options.edit')"
            @toggle="toggle('models')"
          >
            <AgentEditorModels
              :rows="ed.modelRows"
              :default-model="ed.form.model"
              :fallback-model="ed.form.fallbackModel"
              :saving="saving"
              @toggle="ed.toggleModel"
              @update:default-model="ed.form.model = $event"
              @update:fallback-model="ed.form.fallbackModel = $event"
            />
          </AgentEditorOption>
          <AgentEditorOption
            :title="t('agentEditor.skills.title')"
            :value="skillsSummary"
            :tone="capabilitiesError ? 'bad' : capabilitiesLoading ? 'muted' : undefined"
            :open="opened === 'skills'"
            :action="opened === 'skills' ? t('agentEditor.options.collapse') : t('agentEditor.options.edit')"
            @toggle="toggle('skills')"
          >
            <AgentEditorCapabilities :editor="ed" :active="opened === 'skills'" :loading="capabilitiesLoading" :error="capabilitiesError" @retry="emit('retryCapabilities')" />
          </AgentEditorOption>
          <AgentEditorOption
            :title="t('agentEditor.mcp.title')"
            :value="mcpSummary"
            :open="opened === 'mcp'"
            :action="opened === 'mcp' ? t('agentEditor.options.collapse') : t('agentEditor.options.edit')"
            @toggle="toggle('mcp')"
          >
            <AgentEditorMcp :editor="ed" :loading="capabilitiesLoading" />
          </AgentEditorOption>
          <AgentEditorOption
            :title="t('agentEditor.starters.title')"
            :value="startersSummary"
            :open="opened === 'starters'"
            :action="opened === 'starters' ? t('agentEditor.options.collapse') : t('agentEditor.options.edit')"
            @toggle="toggle('starters')"
          >
            <AgentEditorStarters :editor="ed" />
          </AgentEditorOption>
        </div>
      </fieldset>
      </div>

      <footer class="ed-foot">
        <PgButton v-if="draftOffered" variant="text" :disabled="saving || blocked" @click="saveDraft">{{ t("agentEditor.footer.draft") }}</PgButton>
        <span class="ed-foot-note" role="status">{{ footNote }}</span>
        <PgButton :disabled="saving" @click="ed.requestClose">{{ t("common.cancel") }}</PgButton>
        <PgButton variant="solid" :loading="saving" :disabled="primaryBlocked" @click="primary">{{ primaryLabel }}</PgButton>
      </footer>
    </div>
  </dialog>
</template>

<style scoped>
.editor {
  width: min(720px, calc(100vw - 32px));
  max-width: none;
  max-height: calc(100dvh - 48px);
  padding: 0;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color);
  box-shadow: var(--el-box-shadow-light);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}
.editor::backdrop { background: var(--el-mask-color); }
/* Board 33: the mask fades in and the window grows from 98% where it stands,
   180ms; it leaves by fading, one step faster. The same two keyframes every
   other dialog uses (styles/_element.scss). */
.editor[open] { animation: pg-dialog-in var(--pg-dur-mid) var(--pg-ease); }
.editor[open]::backdrop { animation: pg-fade-in var(--pg-dur-mid) var(--pg-ease); }
.editor.closing { opacity: 0; transition: opacity var(--pg-dur-fast) var(--pg-ease); }

.ed-shell { display: flex; flex-direction: column; max-height: calc(100dvh - 50px); }

/* Board 37, top to bottom: 24 of padding, the title's 28, then 16 to the first field. */
.ed-head { flex: none; display: flex; align-items: center; justify-content: space-between; gap: 16px; padding: 24px 24px 0; }
.ed-title { margin: 0; font-size: var(--pg-font-title); line-height: var(--pg-line-title); font-weight: 600; }

.ed-banner {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 16px 24px 0;
  padding: 6px 8px 6px 12px;
  border: 1px solid var(--el-color-warning-light-7);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.ed-banner.bad { border-color: var(--el-color-danger-light-7); background: var(--el-color-danger-light-9); color: var(--pg-danger-text); }
.ed-banner-text { flex: 1; min-width: 0; }

/* The one region that scrolls, and only once a setting is open. */
.ed-body { flex: 1; min-height: 0; padding: 16px 24px 4px; overflow-y: auto; overscroll-behavior: contain; }
.ed-fields { min-inline-size: 0; margin: 0; padding: 0; border: 0; }
.ed-templates { margin-bottom: 20px; }

.ed-name { display: flex; gap: 10px; }
.ed-avatar {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  padding: 0;
  /* The tile is the button (board 37): 36 with an 18 glyph, no frame around it. */
  border: 0;
  border-radius: var(--pg-radius-control);
  background: none;
  cursor: pointer;
  transition: box-shadow var(--pg-dur-fast) var(--pg-ease);
}
.ed-avatar:hover, .ed-avatar[aria-expanded="true"] { box-shadow: 0 0 0 1px var(--el-text-color-secondary); transition-duration: 0s; }

.ed-input {
  flex: 1;
  min-width: 0;
  height: 36px;
  padding: 0 12px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.ed-input:hover { border-color: var(--el-text-color-secondary); }
.ed-input:focus { border-color: var(--el-text-color-primary); outline: 0; }
.ed-input::placeholder { color: var(--el-text-color-placeholder); }
.ed-input[aria-invalid="true"] { border-color: var(--el-color-danger); }
.ed-textarea { display: block; width: 100%; height: auto; min-height: 96px; padding: 10px 12px; resize: vertical; }

.ed-label { display: block; margin: 16px 0 6px; font-weight: 500; }
.ed-line { display: flex; justify-content: space-between; gap: 12px; margin: 6px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.ed-line.bad { color: var(--pg-danger-text); }
.ed-count { flex: none; font-variant-numeric: tabular-nums; }

/* The icon and the colour side by side; the colours drop to a line of their own when the dialog is narrower than both. */
.ed-appearance { display: flex; flex-wrap: wrap; gap: 16px 24px; margin-top: 10px; padding: 12px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); }
.ed-appearance-part { display: flex; align-items: center; gap: 10px; }
.ed-appearance-label { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); white-space: nowrap; }

.ed-options { margin: 20px 0 6px; overflow: hidden; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); }

.ed-foot { flex: none; display: flex; align-items: center; gap: 8px; padding: 16px 24px 24px; }
.ed-foot-note { flex: 1; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-align: right; }

@media (max-width: 560px) {
  .editor { width: 100vw; max-height: 100dvh; height: 100dvh; border: 0; border-radius: 0; }
  .ed-shell { height: 100%; max-height: none; }
  .ed-head { padding: 16px 16px 0; }
  .ed-body { padding: 16px 16px 4px; }
  .ed-banner { margin: 12px 16px 0; }
  .ed-foot { flex-wrap: wrap; padding: 12px 16px 16px; }
  .ed-foot-note { flex-basis: 100%; order: -1; text-align: left; }
}
@media (prefers-reduced-motion: reduce) {
  .editor[open] { animation: none; }
}
</style>
