<script setup lang="ts">
import { computed } from "vue";
import AgentAvatar from "@/components/AgentAvatar.vue";
import { useAgentPageContext } from "@/agent/page/context";

// The empty page's welcome (board 09): the Agent's avatar, its name and one
// sentence on what it is for, centred above the composer. The sentence is the
// starter set's heading, else the Agent's own description, else the general
// hint. Three big starter cards used to fill this place.
const { t, studioAgent, pageAgentTitle, starters } = useAgentPageContext();

const sentence = computed(() => starters.value?.heading?.trim() || studioAgent.value?.description?.trim() || t("agentView.empty.hint"));
</script>

<template>
  <div class="welcome" data-testid="empty-welcome">
    <AgentAvatar v-if="studioAgent" :icon="studioAgent.icon" :color="studioAgent.color" :size="44" :radius="12" :glyph="22" />
    <h2 class="welcome-name">{{ pageAgentTitle }}</h2>
    <p class="welcome-line">{{ sentence }}</p>
  </div>
</template>

<style scoped lang="scss">
/* Board 09: the avatar, sixteen under it the name in 22/30, six under that one
   sentence in 15/24 in the secondary ink; centred on the text's measure. */
.welcome {
  display: flex;
  flex-direction: column;
  align-items: center;
  max-width: var(--pg-measure);
  margin: 0 auto;
  text-align: center;
}

.welcome-name {
  margin: 16px 0 0;
  font-size: 1.375rem;
  line-height: 1.875rem;
  font-weight: 600;
  color: var(--el-text-color-primary);
}

.welcome-line {
  margin: 6px 0 0;
  font-size: 0.9375rem;
  line-height: 1.5rem;
  color: var(--el-text-color-secondary);
}
</style>
