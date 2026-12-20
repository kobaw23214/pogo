<script setup lang="ts">
import { useI18n } from "vue-i18n";
import type { AssistantView } from "@/agent/assistantMode";
import { Chat, Sparkles } from "@/components/icons/lineIcons";

// The top bar's mode switch (docs/assistant-mode-p0.md): assistant mode is the
// default way into an Agent; session mode is the classic conversation list.
// Null until the page has opened on one of them: neither is marked then.
const props = defineProps<{ mode: AssistantView | null; waiting: number; active: boolean; busy?: boolean }>();
const emit = defineEmits<{ select: [mode: AssistantView] }>();
const { t } = useI18n();
// While the page switches, the options say they are off (aria-disabled) and
// pick() ignores them, but they are not disabled: a disabled button loses
// focus, and someone who switched from the keyboard was left on the page body.
function pick(mode: AssistantView) {
  if (!props.busy && mode !== props.mode) emit("select", mode);
}
</script>

<template>
  <div class="mode-switch" role="group" :aria-label="t('assistantMode.modeLabel')" data-testid="assistant-mode-switch" :data-mode="mode ?? undefined">
    <button type="button" class="ms-option" :class="{ on: mode === 'assistant' }" :aria-pressed="mode === 'assistant'" :aria-disabled="busy || undefined" data-mode="assistant" @click="pick('assistant')">
      <Sparkles width="14" height="14" />
      <span class="ms-name" :data-name="t('assistantMode.modeAssistant')">{{ t("assistantMode.modeAssistant") }}</span>
      <span v-if="waiting" class="ms-badge" :aria-label="t('assistantMode.pending', { count: waiting })" data-testid="assistant-mode-waiting">{{ waiting > 99 ? "99+" : waiting }}</span>
      <span v-else-if="active" class="ms-live" role="img" :aria-label="t('assistantMode.working')" />
    </button>
    <button type="button" class="ms-option" :class="{ on: mode === 'session' }" :aria-pressed="mode === 'session'" :aria-disabled="busy || undefined" data-mode="session" @click="pick('session')">
      <Chat width="14" height="14" />
      <span class="ms-name" :data-name="t('assistantMode.modeSession')">{{ t("assistantMode.modeSession") }}</span>
    </button>
  </div>
</template>

<style scoped>
/* Two equal halves with one highlight that slides to the current mode, in step
   with the conversation sliding below (agent/modeSlideMotion.ts). It is not
   there before there is one, so that it does not slide to where it begins. */
.mode-switch{position:relative;display:inline-grid;grid-template-columns:1fr 1fr;flex:none;align-items:center;gap:2px;padding:2px;border:1px solid var(--el-border-color-lighter);border-radius:var(--pg-radius-control);background:var(--el-fill-color-light)}
.mode-switch[data-mode]::before{content:"";position:absolute;top:2px;bottom:2px;left:2px;width:calc((100% - 6px) / 2);border-radius:var(--pg-radius-control);background:var(--el-bg-color);box-shadow:var(--el-box-shadow-lighter);transition:transform var(--pg-dur-slow) var(--pg-ease)}
.mode-switch[data-mode="session"]::before{transform:translateX(calc(100% + 2px))}
@media (prefers-reduced-motion:reduce){.mode-switch[data-mode]::before{transition:none}}
.ms-option{position:relative;z-index:1;display:inline-flex;align-items:center;justify-content:center;gap:5px;height:26px;padding:0 10px;border:0;border-radius:var(--pg-radius-control);background:transparent;color:var(--el-text-color-secondary);font:inherit;font-size:0.75rem;cursor:pointer}
.ms-option:hover:not([aria-disabled="true"]):not(.on){color:var(--el-text-color-primary)}
.ms-option.on{color:var(--el-text-color-primary);font-weight:600}
/* As wide as the name is when it is marked: nothing in the bar moves with that. */
.ms-name::after{content:attr(data-name);display:block;height:0;overflow:hidden;visibility:hidden;font-weight:600}
.ms-option[aria-disabled="true"]{cursor:default}
.ms-option:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px}
.ms-badge{min-width:16px;height:16px;padding:0 4px;box-sizing:border-box;border-radius:var(--pg-radius-control);background:var(--el-color-warning);color:var(--el-bg-color);font-size:var(--pg-font-note);font-weight:700;line-height:1rem;text-align:center}
.ms-live{width:6px;height:6px;border-radius:50%;background:var(--el-color-primary)}
</style>
