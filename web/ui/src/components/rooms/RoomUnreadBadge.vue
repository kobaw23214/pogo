<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed } from "vue";
import { useI18n } from "vue-i18n";

/**
 * What a group conversation holds that the viewer has not read: a count, and
 * an "@" when one of those lines names them. The same pill serves the
 * sidebar's session rows and the group chat list.
 */
const props = defineProps<{ unread: number; mentioned?: boolean }>();
const { t } = useI18n();
const label = computed(() => [t("rooms.unread", { n: props.unread }), props.mentioned ? t("rooms.mentionedBadge") : ""].filter(Boolean).join(" · "));
</script>

<template>
  <span class="room-unread" :class="{ at: mentioned }" role="status" :aria-label="label" v-tip="label" data-testid="room-unread">
    <span v-if="mentioned" class="at-mark" aria-hidden="true">@</span>
    <span aria-hidden="true">{{ unread > 99 ? "99+" : unread }}</span>
  </span>
</template>

<style scoped>
.room-unread {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 2px;
  min-width: 18px;
  height: 18px;
  padding: 0 6px;
  border-radius: var(--pg-radius-control);
  justify-content: center;
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: 1;
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
}
.room-unread.at {
  background: var(--pg-danger-text);
}
.at-mark {
  font-weight: 700;
}
</style>
