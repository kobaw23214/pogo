<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { ComposerSuggestion } from "@/agent/composerSuggestions";
import { highlightParts, slashMenuDescription } from "@/agent/slashMenu";
import CommandTokenIcon from "./CommandTokenIcon.vue";
import { ChatQuestion, ChevronRight, Document, Package, Plug, Skill as SkillIcon } from "@/components/icons/lineIcons";
import AgentMentionIcon from "./AgentMentionIcon.vue";
import MemberAgentLabel from "./MemberAgentLabel.vue";
import MemberAvatar from "./MemberAvatar.vue";

// What "/" and a room's "@" offer, on top of the composer and as wide as it
// (ui-details 23). A row is 40 high: the icon, the name, a sentence written
// for people right after it (cut short, never wrapped), and at the right how
// the thing is written — "/compact" — or where it comes from ("Built-in").
// The groups are commands, Skills, MCP and DSH plugins; a group with nothing in it is not
// shown. As you go on typing, what you typed is marked in each row's name.
const props = defineProps<{
  id: string;
  items: ComposerSuggestion[];
  selectedId: string | null;
  contextPercent?: number | null;
  /** What was typed after "/" or "@": marked in the rows. */
  query?: string;
}>();
const emit = defineEmits<{ pick: [id: string, methods?: boolean]; highlight: [id: string] }>();
const { t } = useI18n();
const menu = ref<HTMLElement>();
const groups = computed(() => [
  // A room's @ picker in three kinds, as "/" lists Skills and MCP apart: the
  // viewer's own Agent, other people's Agents, then the people themselves.
  { id: "mention-mine", label: t("rooms.mentionMyAgent"), items: props.items.filter(item => item.kind === "mention" && item.mentionKind !== "member" && item.mentionMine) },
  { id: "mention-agents", label: t("rooms.mentionAgents"), items: props.items.filter(item => item.kind === "mention" && item.mentionKind !== "member" && !item.mentionMine) },
  { id: "mention-members", label: t("rooms.mentionMembers"), items: props.items.filter(item => item.kind === "mention" && item.mentionKind === "member") },
  { id: "commands", label: t("agentView.commands.commandsGroup"), items: props.items.filter(item => item.kind === "command") },
  { id: "skills", label: t("agentView.commands.skillsGroup"), items: props.items.filter(item => item.kind === "skill" || item.kind === "skill-entry") },
  { id: "mcp", label: t("agentView.commands.mcpGroup"), items: props.items.filter(item => item.kind === "mcp" || item.kind === "mcp-entry") },
  { id: "plugins", label: t("pluginCenter.title"), items: props.items.filter(item => item.kind === "plugin" || item.kind === "plugin-entry") },
].filter(group => group.items.length));

const description = (item: ComposerSuggestion) => item.methodCount ? t("agentView.commands.pluginAuto") : slashMenuDescription(item, t);
const hasPackages = computed(() => props.items.some(item => item.methodCount));
/** The right end of a row: how a command is written, or where a Skill is from. */
const trailing = (item: ComposerSuggestion) => item.kind === "skill" && item.origin
  ? t(`agentView.commands.${item.origin === "builtin" ? "builtin" : "external"}`)
  : item.kind === "plugin" ? item.mcp?.plugin_id ?? "" : item.shortcut ?? "";
const marked = (text: string) => highlightParts(text, props.query ?? "");
/** Typing on after "/" leaves only what matches, without the group names. */
const filtering = computed(() => !!props.query?.trim());
const headingHidden = (groupId: string) => filtering.value && !groupId.startsWith("mention-");

watch(() => [props.selectedId, props.items], async () => {
  await nextTick();
  menu.value?.querySelector<HTMLElement>('[aria-selected="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" });
}, { immediate: true, flush: "post" });
</script>

<template>
  <div :id="id" ref="menu" class="slash-command-menu" role="listbox" :aria-label="t('agentView.commands.menuLabel')" @mousedown.prevent @wheel.stop>
    <div class="menu-scroll">
      <div v-for="group in groups" :key="group.id" class="suggestion-group" :class="{ bare: headingHidden(group.id) }" role="group" :aria-labelledby="`${id}-${group.id}-heading`">
        <div :id="`${id}-${group.id}-heading`" class="group-heading" :class="{ 'visually-hidden': headingHidden(group.id) }">{{ group.label }}</div>
        <div v-for="item in group.items" :key="item.id" class="suggestion-option" :class="{ selected: selectedId === item.id }" role="presentation" @mouseenter="emit('highlight', item.id)">
          <button :id="`${id}-${item.id}`" type="button" class="suggestion-row" :class="{ selected: selectedId === item.id }" role="option" :aria-selected="selectedId === item.id" :aria-keyshortcuts="item.methodCount ? 'ArrowRight' : undefined" :aria-labelledby="`${id}-${item.id}-label`" :aria-describedby="description(item) ? `${id}-${item.id}-description` : undefined" tabindex="-1" :data-kind="item.kind" @click="emit('pick', item.id)">
            <span class="suggestion-icon" :class="{ mention: item.kind === 'mention', 'mention-agent': item.kind === 'mention' && item.mentionKind !== 'member' }" aria-hidden="true">
              <MemberAvatar v-if="item.kind === 'mention' && item.mentionKind === 'member'" :name="item.label" />
              <AgentMentionIcon v-else-if="item.kind === 'mention'" />
              <!-- /btw has the side question's own mark and /report a document's; the ring is how full the context is, which is /compact's. -->
              <ChatQuestion v-else-if="item.id === 'command-btw'" />
              <Document v-else-if="item.id === 'command-report'" />
              <CommandTokenIcon v-else-if="item.kind === 'command'" kind="command" :context-percent="contextPercent" />
              <Plug v-else-if="item.kind === 'mcp' || item.kind === 'mcp-entry'" />
              <Package v-else-if="item.kind === 'plugin' || item.kind === 'plugin-entry'" />
              <SkillIcon v-else />
            </span>
            <span class="suggestion-copy">
              <span :id="`${id}-${item.id}-label`" class="suggestion-label" :class="{ filtering }"><MemberAgentLabel v-if="item.mentionMember" :name="item.label" :member="item.mentionMember" /><template v-else><template v-for="(part, i) in marked(item.label)" :key="i"><b v-if="part.match" class="hit">{{ part.text }}</b><template v-else>{{ part.text }}</template></template></template></span>
              <span v-if="description(item)" :id="`${id}-${item.id}-description`" class="suggestion-description">{{ description(item) }}</span>
            </span>
            <span v-if="trailing(item) && item.kind === 'skill'" class="suggestion-trailing">{{ trailing(item) }}</span>
            <span v-else-if="!item.methodCount && trailing(item)" class="suggestion-trailing code"><template v-for="(part, i) in marked(trailing(item))" :key="i"><b v-if="part.match" class="hit">{{ part.text }}</b><template v-else>{{ part.text }}</template></template></span>
          </button>
          <button v-if="item.methodCount" type="button" class="plugin-methods" tabindex="-1" :aria-label="t('agentView.commands.pluginOpen', { name: item.label })" @click="emit('pick', item.id, true)">
            {{ t('agentView.commands.pluginMethods', { count: item.methodCount }) }}<ChevronRight aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>
    <div class="keyboard-hint" role="presentation">{{ t(hasPackages ? 'agentView.commands.pluginKeys' : 'agentView.commands.keyboardHint') }}</div>
  </div>
</template>

<style scoped>
/* A menu (ui-details 22, 23): radius 12, 6 of padding, the popover shadow. */
.slash-command-menu {
  display: flex;
  flex-direction: column;
  width: 100%;
  min-width: 0;
  max-height: min(360px, 45dvh, var(--composer-menu-height, 360px));
  box-sizing: border-box;
  padding: 6px;
  overflow: hidden;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  color: var(--el-text-color-primary);
  box-shadow: var(--el-box-shadow);
}
.menu-scroll { min-height: 0; overflow-y: auto; overscroll-behavior: contain; scrollbar-width: thin; }
.suggestion-group + .suggestion-group:not(.bare) { margin-top: 6px; }
/* Still read out by a screen reader, so a row says which group it is in. */
.group-heading.visually-hidden { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
.group-heading { padding: 6px 10px 4px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-weight: 600; line-height: 1.125rem; }
.suggestion-option { display: flex; align-items: center; border-radius: var(--pg-radius-control); }
.plugin-methods {
  display: inline-flex; align-items: center; gap: 4px; flex-shrink: 0;
  min-height: 32px; margin-right: 4px; padding: 0 8px; border: 0; border-radius: var(--pg-radius-control);
  background: transparent; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-aux); cursor: pointer;
}
.plugin-methods:hover, .plugin-methods:focus-visible { background: var(--el-fill-color); }
.plugin-methods svg { width: 14px; height: 14px; }
.suggestion-row {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-width: 0;
  min-height: 40px;
  box-sizing: border-box;
  padding: 0 10px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
/* The pointer and the arrows move the same highlight. Focus stays in the
   composer, so this shade is the only mark of the chosen row: it is mixed from
   the menu's own surface, since on a dark skin the fills sit below it. */
.suggestion-option.selected { background: color-mix(in srgb, var(--el-text-color-primary) 6%, var(--el-bg-color-overlay)); }
.suggestion-row:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.suggestion-icon { display: flex; align-items: center; justify-content: center; flex: 0 0 20px; width: 20px; height: 20px; color: var(--el-text-color-regular); }
.suggestion-icon svg { display: block; width: 16px; height: 16px; }
.suggestion-icon.mention { flex-basis: 22px; width: 22px; height: 22px; overflow: hidden; border-radius: 50%; background: var(--el-fill-color); font-size: var(--pg-font-note); font-weight: 600; }
/* A member's face is round; an Agent's is the accent spark the @Agent pill carries. */
.suggestion-icon.mention-agent { border-radius: var(--pg-radius-tag); background: color-mix(in srgb, var(--el-color-primary) 14%, transparent); color: var(--pg-accent-text); font-size: 0.8125rem; }
.suggestion-icon.mention-agent svg { width: 13px; height: 13px; }
.suggestion-copy { display: flex; flex: 1; align-items: baseline; gap: 8px; min-width: 0; }
.suggestion-label, .suggestion-description { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.suggestion-label { flex-shrink: 0; max-width: 50%; font-size: var(--pg-font-ui); font-weight: 600; line-height: 1.375rem; }
/* While filtering, what was typed is what stands out. */
.suggestion-label.filtering { font-weight: 400; }
.suggestion-label .hit { font-weight: 700; }
.suggestion-description { flex: 1; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: 1.25rem; font-variant-numeric: tabular-nums; }
.suggestion-trailing { flex-shrink: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.125rem; white-space: nowrap; }
.suggestion-trailing.code { font-family: var(--pg-mono); max-width: 40%; overflow: hidden; text-overflow: ellipsis; }
/* On the selected row's fill the secondary grey drops under 4.5:1 on a dark skin (4.4 on Graphite). */
.suggestion-option.selected .suggestion-description,
.suggestion-option.selected .suggestion-trailing { color: var(--el-text-color-regular); }
.suggestion-trailing .hit { color: var(--el-text-color-primary); font-weight: 700; }
.keyboard-hint { flex-shrink: 0; margin: 6px 4px 0; padding: 8px 6px 2px; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.125rem; }
@media (max-width: 480px) {
  .suggestion-row { min-height: 52px; padding: 6px 8px; }
  .suggestion-copy { flex-direction: column; align-items: stretch; gap: 0; }
  .suggestion-label { max-width: none; }
}
</style>
