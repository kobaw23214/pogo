<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import type { DelegatedMessage } from "@/agent/assistantDelegated";
import type { Block } from "@/api/types";
import OrderedMessageContent from "../OrderedMessageContent.vue";
import { ChevronRight } from "@/components/icons/lineIcons";

// A message the assistant delivered into this session on the user's behalf
// (docs/assistant-mode-p0.md): signed, so it never reads as something the user
// typed, and shown without the notes written for the model. The references
// the user attached that came with it show under it, and a note says what
// could not come.
//
// A brief shows its goal in one sentence (ui-details 28); what counts as
// done, the background and the limits fold behind one line that names them.
// It used to be a four-row table that filled the top of the session.
const props = defineProps<{ message: DelegatedMessage; compact?: boolean; references?: Block[]; notes?: string[] }>();
const emit = defineEmits<{ openFile: [file: { path: string; name: string }] }>();
const { t, locale } = useI18n();
const kind = computed(() => props.message.followup ? t(`assistantMode.followup_${props.message.followup}`) : "");
const label = (key: string | null, heading: string) => key ? t(`assistantMode.brief_${key}`) : heading;
const goal = computed(() => props.message.sections.find(section => section.key === "objective") ?? null);
/** The one sentence: the goal, or the task's name when the brief states none. */
const lead = computed(() => goal.value?.body.trim() || props.message.title);
const rest = computed(() => props.message.sections.filter(section => section !== goal.value && section.body.trim()));
/** What is folded, by name: "Done when, context and constraints". */
const restLabel = computed(() => {
  const names = rest.value.map(section => label(section.key, section.heading));
  try { return new Intl.ListFormat(locale.value, { style: "long", type: "conjunction" }).format(names); } catch { return names.join(", "); }
});
const open = ref(false);
const restId = `ad-${useId()}`;
</script>

<template>
  <div class="assistant-delegated" :class="{ compact }" data-testid="assistant-delegated" :data-work-id="message.workId">
    <div class="ad-who">
      <span>{{ message.kind === "brief" ? t("assistantMode.briefBy") : t("assistantMode.delegatedBy") }}</span>
      <span v-if="kind" class="ad-kind">{{ kind }}</span>
    </div>
    <div v-if="lead" class="ad-lead">{{ lead }}</div>
    <div v-if="message.body" class="ad-body">{{ message.body }}</div>
    <template v-if="rest.length">
      <button type="button" class="ad-more pg-tap" :aria-expanded="open" :aria-controls="restId" data-testid="assistant-delegated-more" @click="open = !open">
        <ChevronRight class="ad-chevron" width="14" height="14" />
        <span>{{ restLabel }}</span>
      </button>
      <dl v-show="open" :id="restId" class="ad-sections">
        <template v-for="(section, i) in rest" :key="i">
          <dt>{{ label(section.key, section.heading) }}</dt>
          <dd>{{ section.body }}</dd>
        </template>
      </dl>
    </template>
    <div v-if="references?.length" class="ad-refs" data-testid="assistant-delegated-refs"><OrderedMessageContent :blocks="references" @open-file="emit('openFile', $event)" /></div>
    <p v-for="(note, i) in notes ?? []" :key="i" class="ad-note">{{ note }}</p>
  </div>
</template>

<style scoped>
.assistant-delegated { max-width: min(78%, 640px); padding: 10px 12px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); background: var(--el-fill-color-extra-light); color: var(--el-text-color-primary); font-size: var(--pg-font-ui); line-height: 1.375rem; text-align: left; }
.assistant-delegated.compact { max-width: none; margin: 14px 0 12px; }
.ad-who { display: flex; align-items: center; gap: 6px; margin-bottom: 2px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.125rem; }
.ad-kind { padding: 0 7px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-full); }
.ad-lead, .ad-body { white-space: pre-wrap; overflow-wrap: anywhere; }
.ad-lead + .ad-body { margin-top: 4px; }
.ad-more { display: inline-flex; align-items: center; gap: 4px; min-height: 24px; margin: 4px 0 0 -4px; padding: 0 4px; border: 0; background: none; color: var(--el-text-color-secondary); font: inherit; font-size: var(--pg-font-note); line-height: 1.125rem; text-align: left; cursor: pointer; transition: color var(--pg-dur-fast) var(--pg-ease); }
.ad-more:hover { color: var(--el-text-color-primary); }
.ad-more:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: 2px; }
.ad-chevron { flex: none; transition: transform var(--pg-dur-fast) var(--pg-ease); }
.ad-more[aria-expanded="true"] .ad-chevron { transform: rotate(90deg); }
.ad-sections { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 4px 12px; margin: 6px 0 0; font-size: var(--pg-font-aux); line-height: 1.25rem; }
.ad-sections dt { color: var(--el-text-color-secondary); white-space: nowrap; }
.ad-sections dd { margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; }
.ad-refs { margin-top: 8px; padding-top: 8px; border-top: 1px solid var(--el-border-color-lighter); white-space: pre-wrap; overflow-wrap: anywhere; }
.ad-note { margin: 6px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.125rem; }
@media (max-width: 480px) {
  .assistant-delegated { max-width: 100%; }
  .ad-sections { grid-template-columns: minmax(0, 1fr); gap: 0; }
  .ad-sections dd { margin-bottom: 4px; }
}
</style>
