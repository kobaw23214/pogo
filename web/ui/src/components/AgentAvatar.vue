<script lang="ts">
import { AGENT_ICONS, type AgentIcon } from './agentIcons';
import { AGENT_COLOR_IDS } from '@/theme/agentColors';
/** The colours an Agent can be given, in the editor's order (theme/agentColors.ts). Others are drawn as the first. */
export const AVATAR_COLORS = AGENT_COLOR_IDS;
/** The marks an Agent can be given (agentIcons.ts). Unknown names are drawn as "spark". */
export const AVATAR_ICONS = AGENT_ICONS;
export type AvatarIcon = AgentIcon;
</script>

<script setup lang="ts">
import { computed } from 'vue';
import { Icon } from '@iconify/vue/offline';
import { starterIconFor } from './starterIcons';
import { agentIconDrawing } from './agentIcons';
import { agentColour, agentColourVar } from '@/theme/agentColors';

const props = withDefaults(
  defineProps<{
    icon: string;
    /** What the Agent stores: one of AVATAR_COLORS. What is painted is that colour's step for the skin in use. */
    color: string;
    size?: number;
    /** The corner and the glyph's size, when the place it sits in sets them (the top bar: 22 with 6; the Studio's card: 40 with an 8 corner and a 20 glyph); otherwise both follow `size`. */
    radius?: number;
    /** The glyph's size, when the place sets one (boards 08 and 09: 14 in 22, 22 in 44). */
    glyph?: number;
  }>(),
  { size: 44, radius: undefined, glyph: undefined },
);

// An icon from the shared library (ui_…) is drawn from its path; every other name is one of the Agent's own marks.
const customGlyph = computed(() => props.icon.startsWith('ui_') ? starterIconFor(props.icon) : null);
const drawing = computed(() => agentIconDrawing(props.icon));
const glyph = computed(() => props.glyph ?? Math.max(12, Math.round(props.size * 0.56)));
const corner = computed(() => props.radius ?? Math.max(8, Math.round(props.size * 0.3)));
// The tile is 8% of the colour over whatever it sits on; the mark is the colour itself.
const boxStyle = computed(() => ({
  width: `${props.size}px`,
  height: `${props.size}px`,
  color: agentColourVar(agentColour(props.color)),
  background: 'color-mix(in srgb, currentColor 8%, transparent)',
  borderRadius: `${corner.value}px`,
}));
</script>

<template>
  <span class="agent-avatar" :style="boxStyle" aria-hidden="true">
    <Icon v-if="customGlyph" :icon="customGlyph" :width="glyph" :height="glyph" />
    <component :is="drawing" v-else :width="glyph" :height="glyph" />
  </span>
</template>

<style scoped>
.agent-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}
.agent-avatar :deep(svg) {
  display: block;
}
</style>
