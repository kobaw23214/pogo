<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { useAgentPageContext } from "@/agent/page/context";
import { styles, voices, type Preset } from "@/agent/dive/neuralPlayback";
import { PgButton } from "@/components/base";
import { ChevronDown } from "@/components/icons/lineIcons";

const props = defineProps<{ live?: boolean }>();
const { t, dive, currentLocale, computer } = useAgentPageContext();
const { enabled, checking, voice, style, rate, previewing, load, preview, stopPreview } = dive.speech;
const { speakingNow, playbackState, voiceEnabled } = dive;
const expanded = ref(false);
const activeVoice = computed(() => enabled.value ? voice.value : "system");
const names: Record<Exclude<Preset["voice"], "system">, string> = {
  serena: "Serena", vivian: "Vivian", uncle_fu: "Uncle Fu", dylan: "Dylan", eric: "Eric",
};
function title(id: Preset["voice"]) {
  return id === "system" ? t("dive.systemVoice") : names[id];
}
const canPreview = computed(() => !props.live || previewing.value ||
  (voiceEnabled.value && !computer.state.value && !speakingNow.value && playbackState.value !== "loading"));
onMounted(load);
onBeforeUnmount(stopPreview);
</script>

<template>
  <div class="speech-settings" :class="{ live }" data-testid="dive-speech-settings">
    <div class="summary">
      <button type="button" class="change" :aria-expanded="expanded" data-testid="dive-speech-toggle" @click="expanded = !expanded">
        <span>{{ t("dive.timbre") }}</span>
        <strong>{{ title(activeVoice) }}</strong>
        <span v-if="activeVoice !== 'system'">{{ t("dive." + style) }}</span>
        <span>{{ rate }}×</span>
        <ChevronDown class="chevron" />
      </button>
      <PgButton size="sm" variant="text" data-testid="dive-preview" :disabled="!canPreview" @click="preview(currentLocale ?? 'zh-CN', t('dive.sample'))">
        {{ t(previewing ? "dive.stopPreview" : "dive.preview") }}
      </PgButton>
    </div>
    <div v-if="!enabled" class="availability" role="status">
      <span>{{ t(checking ? "dive.voiceLoading" : "dive.speechFallback") }}</span>
      <PgButton v-if="!checking" size="sm" variant="text" data-testid="dive-speech-retry" @click="load()">{{ t("dive.retry") }}</PgButton>
    </div>
    <div v-if="expanded" class="options">
      <label>{{ t("dive.timbre") }}
        <select :value="activeVoice" :disabled="!enabled" data-testid="dive-speaker" @change="voice = ($event.target as HTMLSelectElement).value as Preset['voice']">
          <option v-for="id in voices" :key="id" :value="id">{{ title(id) }}</option>
        </select>
      </label>
      <label v-if="activeVoice !== 'system'">{{ t("dive.mood") }}
        <select v-model="style" data-testid="dive-mood">
          <option v-for="id in styles" :key="id" :value="id">{{ t("dive." + id) }}</option>
        </select>
      </label>
      <label class="rate">{{ t("dive.speed") }}
        <input v-model.number="rate" data-testid="dive-rate" type="range" min="0.75" max="1.35" step="0.05" :aria-valuetext="rate + '×'" />
        <output>{{ rate }}×</output>
      </label>
      <small v-if="activeVoice !== 'system'">Qwen3-TTS 1.7B · {{ t("dive.localSynthesis") }}</small>
    </div>
    <small v-if="!live && (playbackState === 'error' || playbackState === 'unavailable')" role="alert">{{ t("dive.previewFailed") }}</small>
  </div>
</template>

<style scoped>
.speech-settings { border-top: 1px solid var(--el-border-color-lighter); margin-top: 10px; padding-top: 6px; font-size: var(--pg-font-aux); }
.speech-settings.live { border-top: 0; border-bottom: 1px solid var(--el-border-color-lighter); margin: 0; padding: 4px 16px; }
.summary, .change, .options, label { display: flex; align-items: center; gap: 8px; min-width: 0; }
.summary, .availability { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.availability { color: var(--el-text-color-regular); }
.speech-settings :deep(.pg-btn) { min-width: 48px; flex: none; }
.change {
  padding: 5px 0;
  flex-wrap: wrap;
  border: 0;
  font: inherit;
  color: var(--el-text-color-regular);
  background: transparent;
  cursor: pointer;
}
.change strong { color: var(--el-text-color-primary); font-weight: 600; }
.change:hover strong, .summary :deep(.pg-btn) { color: var(--pg-accent-text); }
.chevron { width: 14px; height: 14px; }
.change[aria-expanded=true] .chevron { transform: rotate(180deg); }
.options { flex-wrap: wrap; padding: 7px 0; gap: 10px 16px; }
label { flex: 1 1 9.8rem; color: var(--el-text-color-regular); }
select { flex: 1; min-width: 0; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: var(--el-text-color-primary); padding: 5px; font: inherit; }
.rate { flex-basis: 14rem; }
input { min-width: 4rem; flex: 1; accent-color: var(--pg-accent-text); cursor: pointer; }
output { font-variant-numeric: tabular-nums; text-align: end; min-width: 3.4em; }
small { flex-basis: 100%; line-height: 1.5; font-size: inherit; color: var(--el-text-color-regular); }
small[role=alert] { color: var(--pg-danger-text); }
</style>
