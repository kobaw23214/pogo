<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { skillDisplayName, skillOrigin, skillSummary } from "@/agent/skillDisplay";
import type { PlatformAgent, PlatformSkill } from "@/agent/platformTypes";
import SkillAddMenu from "./SkillAddMenu.vue";
import SkillIcon from "./SkillIcon.vue";

/**
 * One skill on the skills page (ui-details 39), 312 × 152:
 *
 *   [▢] Office documents                        Built in
 *   Read, edit and save Word and Excel, handle PDF
 *   attachments.
 *   7 tools · used by 2 Agents              Add to an Agent
 *
 * The whole card opens the skill's detail. "Add to an Agent" shows on hover
 * and on keyboard focus; on a touch screen it is always there.
 */
const props = defineProps<{
  skill: PlatformSkill;
  toolCount: number;
  /** The Agents that use it. */
  usedBy: number;
  /** The Agents it could still be added to; absent when it cannot be added. */
  candidates?: readonly PlatformAgent[];
}>();
const emit = defineEmits<{ open: []; create: []; addTo: [agent: PlatformAgent] }>();
const { t } = useI18n();

const name = computed(() => skillDisplayName(props.skill));
const unavailable = computed(() => props.skill.state === "revoked" || props.skill.state === "unavailable");
const facts = computed(() => {
  if (unavailable.value) return [t("skillLibrary.facts.unavailable")];
  const tools = props.toolCount ? t("skillLibrary.facts.tools", { count: props.toolCount }, props.toolCount) : t("skillLibrary.facts.noTools");
  const agents = props.usedBy ? t("skillLibrary.facts.agents", { count: props.usedBy }, props.usedBy) : t("skillLibrary.facts.noAgents");
  return props.skill.state === "needs_configuration" ? [tools, t("skillLibrary.facts.needsSetup")] : [tools, agents];
});
</script>

<template>
  <article class="skill-card" :class="{ off: unavailable }">
    <div class="sc-head">
      <SkillIcon :name="skill.name" :builtin="!!skill.builtin" />
      <button type="button" class="sc-name" @click="emit('open')">{{ name }}</button>
      <span class="sc-origin">{{ t(`skillLibrary.origin.${skillOrigin(skill)}`) }}</span>
    </div>
    <p class="sc-desc">{{ skillSummary(skill) }}</p>
    <div class="sc-foot">
      <span class="sc-facts" :class="{ warn: unavailable || skill.state === 'needs_configuration' }">{{ facts.join(" · ") }}</span>
      <SkillAddMenu v-if="candidates" :skill-name="name" :agents="candidates" @create="emit('create')" @add-to="emit('addTo', $event)">
        <template #default="{ trigger }">
          <PgButton v-bind="trigger" size="sm" variant="text" class="sc-add">{{ t("skillLibrary.add.button") }}</PgButton>
        </template>
      </SkillAddMenu>
    </div>
  </article>
</template>

<style scoped>
.skill-card {
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 152px;
  padding: 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color);
  transition: border-color var(--pg-dur-fast) var(--pg-ease), background-color var(--pg-dur-fast) var(--pg-ease), box-shadow var(--pg-dur-fast) var(--pg-ease);
}
/* Board 39: pointed at, the card is half a step off the canvas, its edge one step deeper, and it lifts. */
.skill-card:hover, .skill-card:focus-within { border-color: var(--el-border-color); background: color-mix(in srgb, var(--el-bg-color), var(--el-fill-color-lighter)); box-shadow: var(--el-box-shadow-light); }
.skill-card.off { opacity: 0.7; }
.sc-head { display: flex; align-items: center; gap: 12px; }
.sc-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  padding: 0;
  border: 0;
  background: none;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-body);
  line-height: 1.5rem;
  font-weight: 600;
  text-align: left;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
}
/* The name is the card's one link; this stretches it over the whole card. */
.sc-name::after { content: ""; position: absolute; inset: 0; border-radius: inherit; }
.sc-name:focus-visible { outline: 0; }
.skill-card:has(.sc-name:focus-visible) { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.sc-origin { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sc-desc {
  display: -webkit-box;
  /* Board 39, down the card: the tile's 36, 10, two lines' room, 10, the last line's 18. */
  min-height: calc(var(--pg-line-ui) * 2);
  margin: 10px 0 0;
  overflow: hidden;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
}
.sc-foot { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 18px; margin-top: 10px; }
.sc-facts { min-width: 0; overflow: hidden; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-overflow: ellipsis; white-space: nowrap; }
.sc-facts.warn { color: var(--pg-warning-text); }
/* Above the stretched link, so it is a button of its own. */
/* In the last line, at its height: a card with the link is no taller than one without. */
.sc-foot .sc-add { position: relative; z-index: 1; flex: none; height: 18px; padding: 0; border: 0; opacity: 0; color: var(--el-text-color-primary); font-weight: 500; line-height: var(--pg-line-note); text-decoration: underline; text-underline-offset: 3px; transition: opacity var(--pg-dur-fast) var(--pg-ease); }
.skill-card:hover .sc-add, .skill-card:focus-within .sc-add, .sc-add[aria-expanded="true"] { opacity: 1; }
@media (hover: none) { .sc-add { opacity: 1; } }
</style>
