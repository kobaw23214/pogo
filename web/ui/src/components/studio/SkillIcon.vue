<script setup lang="ts">
import { computed, type Component } from "vue";
import { Compass, Document, Monitor, PieChart, Skill, Table, Wand, Workflow } from "@/components/icons/lineIcons";

/**
 * A skill's square (ui-details 39): the built-in skills each have a picture
 * of what they are for; anything uploaded is a box, the family's Skill:
 * the same box as in the Studio rail, the slash menu and the work log.
 */
const props = withDefaults(defineProps<{ name: string; builtin?: boolean; size?: 36 | 44 }>(), { builtin: false, size: 36 });

const ICONS: Record<string, Component> = {
  office: Document,
  "agent-workflows": Workflow,
  "browser-use": Compass,
  "skill-creator": Wand,
  "web-development": Monitor,
  "web-drawing": PieChart,
  "work-report": Table,
};
const icon = computed(() => (props.builtin && ICONS[props.name]) || Skill);
</script>

<template>
  <span class="skill-icon" :class="`s${size}`" aria-hidden="true"><el-icon><component :is="icon" /></el-icon></span>
</template>

<style scoped>
.skill-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  /* Boards 30, 36 and 39 draw this corner at 10, which is not a step of the
     radius scale (board 11: 6, 8, 12, 16). A tile is a control: 8. */
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
}
.s36 { width: 36px; height: 36px; font-size: 1.125rem; }
.s44 { width: 44px; height: 44px; font-size: 1.375rem; }
</style>
