<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgBreathingDot from "./base/PgBreathingDot.vue";
import PgButton from "./base/PgButton.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import type { Outage } from "@/agent/useAgentStream";
import { createConnectionBar, type ConnectionInput } from "@/agent/connectionBar";
import { announce } from "@/a11y/announce";

/**
 * The connection to the server, as one thin bar above the conversation
 * (board 17). The page stays readable underneath; it used to be covered by a
 * full-page screen nine seconds into an outage, with advice written for
 * whoever deployed the server.
 *
 *   reconnecting   ● 连接断开，正在重连  第 2 次                 立即重连
 *   back           ✓ 已重新连接                  (two seconds, then gone)
 *   long           ⚠ 已经半分钟连不上            [重试]  排查方法 ⌄
 *   refused        ⚠ 连不上服务器：<why>                      [刷新页面]
 *
 * A blip shorter than a second and a half shows nothing, and nothing shows
 * before the page has connected once — or while no conversation is open: a
 * new conversation's empty page has no stream to be on, and used to say the
 * connection was lost for as long as it stayed open.
 */
const props = defineProps<{
  connected: boolean;
  /** A conversation is open, so the stream is meant to be connected. */
  attached: boolean;
  /** The stream is switching sessions: a deliberate gap, not an outage. */
  switching: boolean;
  outage: Outage | null;
}>();
const emit = defineEmits<{ reconnect: [] }>();
const { t } = useI18n();
const helpId = `connection-help-${useId()}`;
const helpOpen = ref(false);
const bar = createConnectionBar(props.connected);
const input = computed<ConnectionInput>(() => ({ connected: props.connected, switching: props.switching, attached: props.attached, gaveUp: !!props.outage?.gaveUp }));

// The clock ticks only while the state can still move on by itself.
const now = ref(Date.now());
let ticker: ReturnType<typeof setInterval> | undefined;
function tick() {
  const on = bar.ticking(input.value, now.value);
  if (on && !ticker) ticker = setInterval(() => { now.value = Date.now(); if (!bar.ticking(input.value, now.value)) tick(); }, 500);
  if (!on && ticker) { clearInterval(ticker); ticker = undefined; }
}
watch(input, value => {
  now.value = Date.now();
  bar.update(value, now.value);
  if (value.connected || !value.attached) helpOpen.value = false;
  tick();
}, { immediate: true });
onBeforeUnmount(() => clearInterval(ticker));

const state = computed(() => bar.state(input.value, now.value));
const reload = () => window.location.reload();
// Each change of state is said once, through the page's announcer
// (ui-details 46); the bar itself is not a live region.
watch(state, (now, before) => {
  if (now === before || now === "none") return;
  const words = { reconnecting: "runNotice.connection.reconnecting", back: "runNotice.connection.reconnected", long: "runNotice.connection.long", refused: "runNotice.connection.gaveUp" }[now];
  announce(t(words), { now: now === "refused" });
});
</script>

<template>
  <div v-if="state !== 'none'" class="connection-bar" :class="state" data-testid="connection-bar" :data-state="state">
    <div class="bar">
      <template v-if="state === 'reconnecting'">
        <PgBreathingDot :size="8" tone="muted" />
        <strong>{{ t("runNotice.connection.reconnecting") }}</strong>
        <span v-if="outage && outage.attempts > 1" class="meta">{{ t("runNotice.connection.attempt", { n: outage.attempts }) }}</span>
        <span class="spacer" />
        <button type="button" class="link" @click="emit('reconnect')">{{ t("runNotice.connection.reconnectNow") }}</button>
      </template>
      <template v-else-if="state === 'back'">
        <BlockGlyph class="mark" name="check" />
        <strong>{{ t("runNotice.connection.reconnected") }}</strong>
      </template>
      <template v-else-if="state === 'long'">
        <BlockGlyph class="mark" name="warning" />
        <strong>{{ t("runNotice.connection.long") }}</strong>
        <span class="spacer" />
        <PgButton size="sm" @click="emit('reconnect')">{{ t("runNotice.connection.retry") }}</PgButton>
        <button type="button" class="link quiet" :aria-expanded="helpOpen" :aria-controls="helpId" @click="helpOpen = !helpOpen">
          {{ t("runNotice.connection.howTo") }}<BlockGlyph :name="helpOpen ? 'chevron-up' : 'chevron-down'" />
        </button>
      </template>
      <template v-else>
        <BlockGlyph class="mark" name="warning" />
        <strong>{{ t("runNotice.connection.gaveUp") }}</strong>
        <span v-if="outage?.message" class="meta">{{ outage.message }}</span>
        <span class="spacer" />
        <PgButton size="sm" @click="reload">{{ t("runNotice.connection.reload") }}</PgButton>
      </template>
    </div>
    <ul v-if="state === 'long' && helpOpen" :id="helpId" class="help">
      <li>{{ t("runNotice.connection.causeService") }}</li>
      <li>{{ t("runNotice.connection.causeNetwork") }}</li>
      <li>{{ t("runNotice.connection.causeKey") }}</li>
      <li v-if="outage?.message" class="raw">{{ outage.message }}</li>
    </ul>
  </div>
</template>

<style scoped lang="scss">
.connection-bar { width: min(100% - 32px, var(--pg-measure-wide)); margin: 8px auto 0; }
.bar { display: flex; align-items: center; gap: 10px; min-height: 36px; padding: 4px 12px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.bar strong { font-weight: 500; }
.meta { min-width: 0; overflow: hidden; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-overflow: ellipsis; white-space: nowrap; }
.spacer { flex: 1 1 auto; }
.mark { flex: none; font-size: 1rem; }
.back .bar { background: var(--el-color-success-light-9); }
.back .mark { color: var(--pg-success-text); }
.back strong { color: var(--pg-success-text); }
.long .bar, .refused .bar { background: var(--el-color-warning-light-9); }
.long .mark, .refused .mark { color: var(--pg-warning-text); }
.long strong, .refused strong { color: var(--pg-warning-text); }
.link { display: inline-flex; align-items: center; gap: 4px; height: 28px; padding: 0; border: 0; background: transparent; color: var(--el-text-color-regular); font: inherit; text-decoration: underline; text-underline-offset: 3px; cursor: pointer; }
.link.quiet { text-decoration: none; }
.link .block-glyph { font-size: 0.75rem; }
.help { margin: 4px 0 0; padding: 8px 12px 8px 32px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.help .raw { color: var(--el-text-color-secondary); font-family: var(--pg-mono); font-size: var(--pg-font-note); list-style: none; margin-left: -20px; overflow-wrap: anywhere; }
</style>
