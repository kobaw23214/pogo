<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { Check, ChevronRight, Database, Model, Plug, Skill, User } from "@/components/icons/lineIcons";
import type { CapabilityKey } from "./studioLandingContent";

const props = defineProps<{ kind: CapabilityKey }>();
const { t } = useI18n();
const selected = ref(0);
const methods = ref(false);
const example = "dsh-info-tools";
const tools = ["stock_quote", "stock_kline", "info_search"];
const icons = { agent: User, skill: Skill, model: Model, mcp: Database, dsh: Plug };
const choices = computed(() => ({
  agent: ["assistant", "workflow", "web"].map(key => t("landingTour." + key + ".role")),
  skill: ["assistant", "workflow", "web"].map(key => t("landingTour." + key + ".skill")),
  model: ["DeepSeek", "Qwen", "GLM"],
  mcp: ["list_orders", "get_order"],
  dsh: [example, ...tools],
})[props.kind]);
const label = computed(() => ({
  agent: t("landingExamples.agents"),
  skill: t("agentView.commands.selectSkill"),
  model: t("studioManagement.text411"),
  mcp: t("landingExamples.order"),
  dsh: t("agentView.commands.pluginEntryName"),
})[props.kind]);
function onKey(event: KeyboardEvent) {
  if (props.kind !== "dsh" || event.key !== "/") return;
  event.preventDefault();
  methods.value = true;
}
function choose(index: number) {
  selected.value = index;
  methods.value = false;
}
</script>

<template>
  <div class="picker" :data-kind="kind" @keydown="onKey">
    <header><component :is="icons[kind]" />{{ label }}<small>{{ t("landingTour.examples") }}</small></header>
    <div class="choices">
      <template v-if="kind === 'dsh'">
        <button type="button" :aria-pressed="selected === 0" @click="choose(0)">
          <Check v-if="!selected" />{{ example }}
        </button>
        <button type="button" :aria-expanded="methods" @click="methods = !methods">
          / {{ t("agentView.commands.pluginMethods", { count: tools.length }) }}<ChevronRight />
        </button>
      </template>
      <template v-else>
        <button v-for="(choice,index) in choices" :key="choice" type="button" :aria-pressed="selected === index" @click="choose(index)">
          <Check v-if="selected === index" />{{ choice }}
        </button>
      </template>
    </div>
    <div v-if="methods" class="choices">
      <button type="button" v-for="(tool,index) in tools" :key="tool" :aria-pressed="selected===index+1" @click="choose(index+1)">{{ tool }}</button>
    </div>
    <output v-if="kind==='dsh'">{{ t("landingTour.dshCommand") }} {{ example }} / {{ selected ? choices[selected] : t("agentView.commands.pluginAuto") }}</output>
    <output v-else-if="kind==='mcp'">{{ choices[selected] }} → {{ selected ? "#001" : t("landingTour.workflow.summary").split("\n")[0] }}</output>
    <output v-else-if="kind==='agent' || kind==='skill'">{{ t("landingTour." + ["assistant", "workflow", "web"][selected] + ".question") }}</output>
    <output v-else>{{ t('studioManagement.text095') }} · {{ choices[selected] }}</output>
  </div>
</template>

<style scoped>
.picker { margin-top: 14px; padding: 12px 14px; background: #ffffffa8; border: 1px solid #74877d40; color: #2c4441; }
header, button, .choices { display: flex; align-items: center; gap: 7px; }
header { font-weight: 600; line-height: 1.55; }
header small { margin-left: auto; color: #62716c; font-weight: 400; }
.picker svg { flex: none; width: 1rem; height: 1rem; }
.choices { flex-wrap: wrap; margin-top: 10px; }
button { min-height: 34px; cursor: pointer; font: 0.75rem/1.45 var(--sans); background: #fff; color: inherit; border: 1px solid #ccd7d1; border-radius: var(--pg-radius-tag); padding: 6px 9px; }
button:hover, button[aria-pressed=true], button[aria-expanded=true] { color: #185c70; background: #e0f0ee; border-color: #5d9298; }
button:focus-visible { outline: 2px solid var(--blue); }
output { display: block; margin-top: 10px; font: 0.75rem/1.6 var(--sans); overflow-wrap: anywhere; }
</style>
