<script setup lang="ts">
import { computed, watch } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { answerNotifyOffer, notifyOffer, tookWords } from "@/agent/notifications";
import { announce } from "@/agent/announcer";

/**
 * The one question about notifications (ui-details 42), under the answer of
 * the conversation it is about: after the first run that took more than
 * thirty seconds and ended while the user was elsewhere. "开启通知" asks the
 * browser for permission then and there; "不用" means it is never asked again.
 * Either way the card goes, and the parent puts the focus back in the input.
 */
const props = defineProps<{ sessionId?: string | null }>();
const emit = defineEmits<{ answered: [] }>();
const { t, locale } = useI18n();

const offer = computed(() => {
  const value = notifyOffer.value;
  return value && props.sessionId && value.sessionId === props.sessionId ? value : null;
});
// Read through the locale so a change of language rewrites the sentence.
const sentence = computed(() => (locale.value, offer.value ? t("notify.offer", { time: tookWords(offer.value.tookMs) }) : ""));

// Said once as it comes up, through the page's one pair of live regions
// (a11y/announce.ts); a live region of its own here was a third, which could
// read it out of turn with the run's end (ui-details 46).
watch(() => offer.value?.sessionId, (id, before) => { if (id && id !== before) announce(sentence.value); });

function answer(on: boolean) {
  answerNotifyOffer(on);
  emit("answered");
}
</script>

<template>
  <div class="notify-offer-slot">
    <div v-if="offer" class="notify-offer" role="group" aria-labelledby="notify-offer-text" data-testid="notify-offer">
      <p id="notify-offer-text">{{ sentence }}</p>
      <div class="acts">
        <PgButton variant="solid" size="sm" data-testid="notify-offer-on" @click="answer(true)">{{ t("notify.turnOn") }}</PgButton>
        <PgButton variant="text" size="sm" data-testid="notify-offer-no" @click="answer(false)">{{ t("notify.notNow") }}</PgButton>
      </div>
    </div>
  </div>
</template>

<style scoped>
.notify-offer-slot:empty { display: none; }
/* Board 42: the question on one line, its two answers under it. */
.notify-offer {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  padding: 12px 16px;
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.notify-offer p {
  min-width: 0;
  margin: 0;
}
.acts {
  display: flex;
  align-items: center;
  gap: 8px;
}
/* Ten from the edge to "开启通知" (board 42), not the solid button's fourteen;
   every button has a 1px border, which counts in (PgButton). */
.acts :deep(.pg-btn--solid) { padding: 0 9px; }
/* "不用" is words in the regular ink, eight from the edge, border counted. */
.acts :deep(.pg-btn--text) { padding: 0 7px; color: var(--el-text-color-regular); }
/* A phone: the two answers are thumb-sized, as the task panel's buttons are. */
@media (max-width: 600px) {
  .acts :deep(.pg-btn) { height: 44px; }
}
</style>
