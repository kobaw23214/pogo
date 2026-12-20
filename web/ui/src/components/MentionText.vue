<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { ElPopover } from "element-plus";
import { roomMentionSpans } from "@/agent/rooms";
import AgentMentionIcon from "./AgentMentionIcon.vue";
import MemberAgentLabel from "./MemberAgentLabel.vue";
import MemberAvatar from "./MemberAvatar.vue";

/**
 * A room message's words with its mentions drawn the way the composer drew
 * them: an @Agent as an accent pill whose "@" is the Agent spark, a member as
 * a quieter "@name" pill. The "@" stays in the text (hidden under the spark),
 * so selecting and copying a request gives back exactly what was sent.
 * Clicking an @Agent says whose it is.
 */
const props = defineProps<{
  text: string;
  agents: readonly string[];
  members: readonly string[];
  /** A member's own Agent, by its name: whose it is ("<name>的Agent" shows
   *  the member's face in place of the name). */
  owners?: Readonly<Record<string, string>>;
}>();
const segments = computed(() => {
  const out: Array<{ text: string; kind?: "agent" | "member" }> = [];
  let at = 0;
  for (const span of roomMentionSpans(props.text, props.agents, props.members)) {
    if (span.start > at) out.push({ text: props.text.slice(at, span.start) });
    out.push({ text: props.text.slice(span.start, span.end), kind: span.kind });
    at = span.end;
  }
  if (at < props.text.length) out.push({ text: props.text.slice(at) });
  return out;
});
const { t } = useI18n();
const ownerOf = (seg: { text: string }) => props.owners?.[seg.text.slice(1)];
// Enter or Space on a focused pill opens its card, as a click does.
function openCard(event: KeyboardEvent) {
  (event.currentTarget as HTMLElement | null)?.click();
}
</script>

<template>
  <template v-for="(seg, i) in segments" :key="i">
    <ElPopover v-if="seg.kind === 'agent'" trigger="click" placement="top" :width="260" :persistent="false">
      <template #reference>
        <span class="mention-pill agent" role="button" tabindex="0" aria-haspopup="dialog" data-testid="mention-agent" @keydown.enter.prevent="openCard" @keydown.space.prevent="openCard"><span class="mention-hidden">@</span><span class="mention-spark" aria-hidden="true"><AgentMentionIcon /></span><MemberAgentLabel v-if="ownerOf(seg)" :name="seg.text.slice(1)" :member="ownerOf(seg)!" /><template v-else>{{ seg.text.slice(1) }}</template></span>
      </template>
      <div class="mention-card" data-testid="mention-agent-card">
        <span v-if="ownerOf(seg)" class="mc-face" aria-hidden="true"><MemberAvatar :name="ownerOf(seg)!" /><span class="mc-spark"><AgentMentionIcon /></span></span>
        <span v-else class="mc-face shared" aria-hidden="true"><AgentMentionIcon /></span>
        <div class="mc-text">
          <div class="mc-name">{{ seg.text.slice(1) }}</div>
          <div class="mc-owner">{{ ownerOf(seg) ? t('rooms.pillOwner', { member: ownerOf(seg) }) : t('rooms.pillShared') }}</div>
          <div class="mc-ask">{{ t('rooms.pillAsk') }}</div>
        </div>
      </div>
    </ElPopover>
    <span v-else-if="seg.kind === 'member'" class="mention-pill member" data-testid="mention-member">{{ seg.text }}</span>
    <template v-else>{{ seg.text }}</template>
  </template>
</template>

<style scoped>
.mention-pill {
  border-radius: var(--pg-radius-tag);
  padding: 0 4px;
  margin: 0 1px;
  white-space: nowrap;
  font-weight: 500;
}
/* An @Agent: the Agent's spark on a tile of its own, then its name (a
   member's own Agent shows the member's face in place of the name), as the
   composer draws it. The pill's box holds the icons, all centred in it, and
   it sits on the middle of the line: the tint goes round the taller icons
   whatever the font's metrics. */
.mention-pill.agent {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  box-sizing: border-box;
  padding: 0 7px 0 3px;
  border-radius: var(--pg-radius-tag);
  font-size: var(--pg-font-ui);
  line-height: 1.375rem;
  vertical-align: middle;
  /* "middle" is half an x-height above the baseline; CJK words centre a
     little higher, so the pill's words would sit a pixel low. */
  top: -0.08em;
  cursor: pointer;
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
/* It opens a card, so it answers the pointer: the wash half a step deeper.
   A whole step takes the words under 4.5:1 on one skin
   (theme/mentionPillContrast.test.ts holds the half step on all fifteen). */
.mention-pill.agent:hover {
  background: color-mix(in srgb, var(--el-color-primary-light-8) 50%, var(--el-color-primary-light-9));
}
.mention-pill.member {
  background: var(--el-fill-color);
  color: var(--el-text-color-primary);
}
.mention-spark {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.3em;
  height: 1.3em;
  border-radius: 0.36em;
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
  box-shadow: 0 1px 2px color-mix(in srgb, var(--el-color-primary) 40%, transparent);
}
.mention-spark .agent-mention-icon {
  width: 0.78em;
  height: 0.78em;
}
/* The "@" stays in the text, unseen, so copying a request gives back exactly
   what was sent. */
.mention-hidden {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}
.mention-pill.agent:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 1px;
}
/* The card a click on an @Agent opens: whose Agent it is. */
.mention-card {
  display: flex;
  align-items: center;
  gap: 12px;
}
.mc-face {
  position: relative;
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 40px;
  height: 40px;
  border-radius: 50%;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  font-size: 1rem;
  font-weight: 600;
}
.mc-face :deep(img) {
  width: 100%;
  height: 100%;
  border-radius: 50%;
  object-fit: cover;
}
.mc-face.shared {
  border-radius: var(--pg-radius-card);
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
  font-size: 1.125rem;
}
/* The spark on the member's face: this is their Agent, not them. */
.mc-spark {
  position: absolute;
  right: -3px;
  bottom: -3px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border-radius: var(--pg-radius-tag);
  border: 2px solid var(--el-bg-color-overlay, var(--el-bg-color));
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
  font-size: var(--pg-font-note);
}
.mc-text {
  min-width: 0;
}
.mc-name {
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--el-text-color-primary);
}
.mc-owner {
  margin-top: 2px;
  font-size: 0.8125rem;
  color: var(--el-text-color-regular);
}
.mc-ask {
  margin-top: 2px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
</style>
