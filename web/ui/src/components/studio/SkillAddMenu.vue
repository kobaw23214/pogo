<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { PgMenu, type PgMenuEntry } from "@/components/base";
import type { PlatformAgent } from "@/agent/platformTypes";

/**
 * "Add to an Agent" (ui-details 39): a new Agent that starts with this skill,
 * or one of the Agents that do not have it yet — which opens that Agent's
 * editor with the skill switched on, to look over and save.
 */
const props = defineProps<{
  skillName: string;
  /** The Agents this skill could be added to. */
  agents: readonly PlatformAgent[];
}>();
const emit = defineEmits<{ create: []; addTo: [agent: PlatformAgent] }>();
const { t } = useI18n();

const items = computed<PgMenuEntry[]>(() => {
  const entries: PgMenuEntry[] = [{ key: "new", label: t("skillLibrary.add.newAgent") }];
  if (props.agents.length) {
    entries.push({ separator: true }, { heading: t("skillLibrary.add.existing") });
    for (const agent of props.agents) entries.push({ key: `agent:${agent.id}`, label: agent.name });
  }
  return entries;
});

function select(key: string) {
  if (key === "new") emit("create");
  else {
    const agent = props.agents.find(candidate => `agent:${candidate.id}` === key);
    if (agent) emit("addTo", agent);
  }
}
</script>

<template>
  <PgMenu :items="items" :label="t('skillLibrary.add.label', { name: skillName })" placement="bottom-end" @select="select">
    <template #trigger="{ props: trigger }"><slot :trigger="trigger" /></template>
  </PgMenu>
</template>
