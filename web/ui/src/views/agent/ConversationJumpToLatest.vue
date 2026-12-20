<script setup lang="ts">
import { nextTick } from "vue";
import JumpToLatest from "@/components/JumpToLatest.vue";
import { useAgentPageContext } from "@/agent/page/context";

// The jump-to-latest pill (board 02), shown while the reader has scrolled away
// from the end. Whether they have changes as they scroll, so it is read here
// and not in AgentConversation: read there, every change re-rendered every
// turn of the conversation.
const { stickToBottom, endBelow, busy, exchanges, runStartedAt, serverClockOffset, jumpToLatest, focusComposer } = useAgentPageContext();

// Pressed from the keyboard, the pill goes away under the focus once the end
// is reached, and focus would fall to the page: the composer, just under the
// latest, takes it instead (ui-details 45). A click or a tap leaves focus
// alone, so a phone does not raise its keyboard.
function jump() {
  const active = document.activeElement;
  const keyed = active instanceof HTMLElement && active.matches('[data-testid="jump-bottom"]:focus-visible');
  jumpToLatest();
  if (keyed) void nextTick(() => focusComposer());
}
</script>

<template>
  <JumpToLatest
    v-if="!stickToBottom && endBelow"
    :working="busy"
    :started-at="exchanges[exchanges.length - 1]?.startedAt ?? runStartedAt"
    :server-offset="serverClockOffset"
    @jump="jump"
  />
</template>
