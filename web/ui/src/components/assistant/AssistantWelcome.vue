<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { Chat, Layers, Shield, Sparkles } from "@/components/icons/lineIcons";

// The empty assistant conversation (docs/assistant-mode-p0.md): what this
// window is for, three requests to start from, and how the work comes back.
const props = defineProps<{ agentName: string }>();
const emit = defineEmits<{ suggest: [text: string] }>();
const { t } = useI18n();
const examples = computed(() => [t("assistantMode.example1"), t("assistantMode.example2"), t("assistantMode.example3")]);
const name = computed(() => props.agentName.trim() || t("assistantMode.modeAssistant"));
</script>

<template>
  <section class="assistant-welcome" :aria-label="t('assistantMode.welcomeTitle')" data-testid="assistant-welcome">
    <div class="aw-inner">
      <span class="aw-mark" aria-hidden="true"><Sparkles width="24" height="24" /></span>
      <div class="aw-copy">
        <h2>{{ t("assistantMode.welcomeTitle") }}</h2>
        <p>{{ t("assistantMode.welcomeBody", { name }) }}</p>
      </div>
      <div class="aw-examples">
        <button v-for="example in examples" :key="example" type="button" class="aw-example" @click="emit('suggest', example)">{{ example }}</button>
      </div>
      <div class="aw-how">
        <div class="aw-tile">
          <span class="aw-tile-icon work" aria-hidden="true"><Layers width="16" height="16" /></span>
          <strong>{{ t("assistantMode.howWorkTitle") }}</strong><span>{{ t("assistantMode.howWorkBody") }}</span>
        </div>
        <div class="aw-tile">
          <span class="aw-tile-icon need" aria-hidden="true"><Shield width="16" height="16" /></span>
          <strong>{{ t("assistantMode.howNeedTitle") }}</strong><span>{{ t("assistantMode.howNeedBody") }}</span>
        </div>
        <div class="aw-tile">
          <span class="aw-tile-icon" aria-hidden="true"><Chat width="16" height="16" /></span>
          <strong>{{ t("assistantMode.howSwitchTitle") }}</strong><span>{{ t("assistantMode.howSwitchBody") }}</span>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
/* Centred while it fits; when the window is too short it scrolls from its top
   instead of spilling over the bar above and the composer below (the inner
   block's auto margins do both). */
.assistant-welcome{display:flex;padding:24px;box-sizing:border-box;overflow-y:auto;overscroll-behavior:contain;pointer-events:none}
.aw-inner{display:flex;flex-direction:column;align-items:center;gap:18px;width:100%;max-width:640px;margin:auto;text-align:center;pointer-events:auto}
.aw-mark{display:inline-flex;align-items:center;justify-content:center;width:48px;height:48px;border-radius:50%;background:var(--el-color-primary-light-9);color:var(--pg-accent-text)}
.aw-copy{display:flex;flex-direction:column;gap:6px}
.aw-copy h2{margin:0;font-size:1.3125rem;font-weight:600;color:var(--el-text-color-primary)}
.aw-copy p{margin:0;font-size:0.875rem;line-height:1.6;color:var(--el-text-color-regular)}
.aw-examples{display:flex;flex-direction:column;gap:8px;width:100%}
.aw-example{min-height:42px;padding:9px 14px;border:1px solid var(--el-border-color-lighter);border-radius:var(--pg-radius-card);background:var(--el-fill-color-lighter);color:var(--el-text-color-primary);font:inherit;font-size:var(--pg-font-ui);text-align:left;cursor:pointer}
.aw-example:hover{border-color:var(--el-border-color)}
.aw-how{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px;width:100%;text-align:left}
.aw-tile{display:flex;flex-direction:column;gap:5px;padding:12px;border-radius:var(--pg-radius-card);background:var(--el-fill-color-lighter);font-size:0.75rem;line-height:1.5;color:var(--el-text-color-secondary)}
.aw-tile strong{font-size:0.8125rem;font-weight:600;color:var(--el-text-color-primary)}
.aw-tile-icon{display:inline-flex;color:var(--el-text-color-regular)}
.aw-tile-icon.work{color:var(--pg-accent-text)}
.aw-tile-icon.need{color:var(--pg-warning-text)}
.aw-example:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px}
/* A phone (ui-details 13): what the window is for and the three ways to start.
   The three notes on how it works need a third of the screen there, and the
   first of them is about a column a phone does not have. */
@media (max-width:720px){.assistant-welcome{padding:16px}.aw-inner{gap:14px}.aw-how{display:none}.aw-example{min-height:44px}}
</style>
