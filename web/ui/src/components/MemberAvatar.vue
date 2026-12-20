<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { avatarSrc, loadAvatars } from "@/agent/avatars";
import { roomInitial } from "@/agent/rooms";

/**
 * An account's face: its avatar when it has set one, otherwise the first
 * character of its name (a Chinese character as is, a letter in capitals).
 * It fills the circle the parent draws, so size, colour and any presence
 * ring stay the parent's.
 */
const props = defineProps<{ name: string }>();
const broken = ref(false);
const src = computed(() => (broken.value ? null : avatarSrc(props.name)));
// A new picture (or another name) gets a fresh chance to load.
watch(() => avatarSrc(props.name), () => { broken.value = false; });
onMounted(() => { void loadAvatars(); });
</script>

<template>
  <img v-if="src" class="member-avatar" :src="src" alt="" draggable="false" data-testid="member-avatar-image" @error="broken = true" />
  <template v-else>{{ roomInitial(name) }}</template>
</template>

<style scoped>
.member-avatar {
  display: block;
  width: 100%;
  height: 100%;
  border-radius: inherit;
  object-fit: cover;
}
</style>
