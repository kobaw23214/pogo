<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed } from "vue";
import MemberAvatar from "./MemberAvatar.vue";

/**
 * A member's own Agent named the way a room shows it: the member's face in
 * place of their name, then the rest ("的Agent"). Hovering the face says
 * whose it is. The name itself stays in the text, visually hidden, so reading
 * it aloud or copying it gives "<name>的Agent".
 */
const props = defineProps<{
  /** The Agent's name in the room, "<member>的Agent". */
  name: string;
  /** Whose own Agent it is. */
  member: string;
}>();
const rest = computed(() => (props.name.startsWith(props.member) ? props.name.slice(props.member.length) : props.name));
</script>

<template>
  <span class="member-agent-label" v-tip="name" data-testid="member-agent-label">
    <span class="mal-face" v-tip="member" aria-hidden="true"><span class="mal-initial"><MemberAvatar :name="member" /></span></span>
    <span class="mal-hidden">{{ member }}</span>{{ rest }}
  </span>
</template>

<style scoped>
.member-agent-label {
  display: inline-flex;
  align-items: center;
  gap: 0.24em;
  vertical-align: middle;
  white-space: nowrap;
  line-height: 1.3;
}
/* The face stands a little taller than the words beside it, so whose Agent
   this is reads at a glance. A place with less height sets --mal-face-size. */
.mal-face {
  display: inline-flex;
  width: var(--mal-face-size, 1.45em);
  height: var(--mal-face-size, 1.45em);
  flex: none;
  border-radius: 50%;
  overflow: hidden;
  align-items: center;
  justify-content: center;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  font-weight: 600;
  line-height: 1;
}
/* The initial of a face without a picture, about half the circle. No box of
   its own: a picture still fills the circle. */
.mal-initial {
  display: contents;
  font-size: 0.8em;
}
.mal-face :deep(img) {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.mal-hidden {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}
</style>
