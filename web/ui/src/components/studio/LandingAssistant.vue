<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import Logo from "@/components/Logo.vue";
import { Check, ChevronRight, Clock, Document, Layers, Lightning, Refresh, Sparkles } from "@/components/icons/lineIcons";
import { landingScenarios } from "./studioLandingContent";

// The public tour has no account. Selecting or approving a session only
// changes this local illustration, never a user's report or memory.
const { t } = useI18n();
const report = computed(() => landingScenarios.assistant);
const sessions = [
  { key: "template", icon: Lightning, source: "shortcuts.title" },
  { key: "preference", icon: Layers, source: "memoryPanel.title" },
  { key: "draft", icon: Document, source: "landingTour.assistant.file" },
] as const;
const current = ref<(typeof sessions)[number]>(sessions[2]);
const approved = ref(false);
const details = ["risk", "progress", "plan"];
const draft = computed(() => current.value.key === "draft");

function advance() {
  if (draft.value) approved.value = !approved.value;
  else current.value = sessions[2];
}
</script>

<template>
  <div class="landing-assistant">
    <div class="assistant-layout">
      <div class="desk">
        <div class="handoff">
          <Logo :size="26" />
          <strong>{{ t("superAssistant.title") }}</strong>
          <ChevronRight />
          <span>{{ t("superAssistant.by", { agent: report.agent }) }}</span>
        </div>
        <p class="brief">{{ report.question }}</p>
        <div class="response" aria-live="polite">
          <div class="report" :key="current.key">
            <div class="report-title">
              <component :is="current.icon" />
              <strong>{{ t(current.source) }}</strong>
              <span v-if="draft" :class="{ pending: !approved }">
                <component :is="approved ? Check : Clock" />
                {{ t(approved ? "assistantMode.state_done" : "assistantMode.state_waiting_human") }}
              </span>
            </div>
            <div v-if="current.key === 'preference'" class="preference">
              <p>{{ t("landingAssistant.preferenceText") }}</p>
              <small><Check />{{ report.answer }}</small>
            </div>
            <ol v-else>
              <li v-for="(item, index) in report.outline" :key="item">
                <span class="index">0{{ index + 1 }}</span>
                <strong>{{ item }}</strong>
                <span v-if="draft">{{ t('landingAssistant.' + details[index]) }}</span>
                <span v-else class="rule" aria-hidden="true"></span>
              </li>
            </ol>
          </div>
        </div>
        <button type="button" class="assistant-action" :class="{ secondary: !draft || approved }" @click="advance">
          <component :is="!draft ? Document : approved ? Refresh : Check" />
          {{ !draft ? report.file : t(approved ? "landingAssistant.restart" : "landingAssistant.approve") }}
        </button>
      </div>
      <aside class="sessions" :aria-label="t('assistantMode.sessionsTitle')">
        <div class="mode"><Sparkles />{{ t("landingAssistant.mode") }}</div>
        <div class="meter">
          <span>{{ t("assistantMode.sessionsTitle") }}</span>
          <span>{{ approved ? 3 : 2 }} / 3</span>
        </div>
        <div class="progress" aria-hidden="true"><i></i><i></i><i :class="{ waiting: !approved }"></i></div>
        <div class="session-list">
          <button v-for="session in sessions" :key="session.key" type="button"
            class="assistant-session" :aria-pressed="current.key === session.key" @click="current = session">
            <component :is="session.icon" class="kind" />
            <strong>{{ session.key === "draft" && approved ? report.file : t("landingAssistant." + session.key) }}</strong>
            <small v-if="session.key === 'draft' && !approved" class="pending">
              <Clock />{{ t("assistantMode.state_waiting_human") }}
            </small>
            <small v-else><Check />{{ t("assistantMode.state_done") }}</small>
            <ChevronRight class="arrow" />
          </button>
        </div>
      </aside>
    </div>
  </div>
</template>

<style scoped>
.landing-assistant {
  container-type: inline-size;
  color: #213e44;
  font: 0.875rem/1.5 var(--sans, sans-serif);
  background: #fff;
  overflow-wrap: anywhere;
  text-align: left;
}
.landing-assistant * { box-sizing: border-box; }
.landing-assistant :is(p, ol) { margin: 0; }
.landing-assistant strong { font-weight: 550; }
.landing-assistant button {
  color: inherit;
  background: transparent;
  border: 1px solid transparent;
  text-align: inherit;
  font: inherit;
  cursor: pointer;
  transition: background-color .18s, border-color .18s;
}
.landing-assistant button:focus-visible { outline: 2px solid #096db4; outline-offset: 2px; }
.landing-assistant svg:not(.logo) { width: 17px; height: 17px; flex-shrink: 0; }
.assistant-layout { display: grid; grid-template-columns: minmax(0, 1fr) clamp(230px, 29%, 330px); min-height: 424px; }
.desk, .sessions { display: flex; flex-direction: column; min-width: 0; }
.desk { padding: 25px clamp(24px, 4cqw, 52px); gap: 19px; }
.handoff, .mode, .report-title, .assistant-action, .report-title>span, small, .meter {
  display: flex;
  align-items: center;
  gap: 8px;
}
.handoff { flex-wrap: wrap; }
.handoff strong { font-size: 1rem; }
.handoff span, .meter, small { font-size: 0.8125rem; }
.handoff span { color: #526c73; }
.landing-assistant .brief {
  background: #e5f0f4;
  padding: 12px 18px;
  border-radius: var(--pg-radius-bubble) var(--pg-radius-bubble) 3px var(--pg-radius-bubble);
  align-self: flex-end;
}
.response { flex: 1; }
.report {
  background: #fdfcf7;
  border: 1px solid #dddcd1;
  border-radius: var(--pg-radius-control);
  padding: 15px 20px 11px;
  box-shadow: 0 3px 8px #24434708;
}
.report-title { flex-wrap: wrap; padding-bottom: 12px; border-bottom: 1px solid #e1e1d8; }
.report-title>span { margin-left: auto; color: #287060; font-size: 0.75rem; }
.report-title>span, small { gap: 5px; }
.landing-assistant small svg, .landing-assistant .report-title>span svg { width: 14px; height: 14px; }
.landing-assistant .pending { color: #905919; }
.report ol { list-style: none; padding: 4px 0 0; }
.report li {
  display: grid;
  grid-template-columns: auto minmax(6em, 28%) 1fr;
  gap: 12px;
  align-items: baseline;
  padding-block: 8px;
  font-size: 0.8125rem;
  color: #506265;
}
.index { color: #62818a; font: 0.75rem var(--mono, monospace); }
.report li strong { color: #324a4d; }
.rule { border-bottom: 1px dashed #b6c3bd; }
.preference { padding-block: 20px; }
.preference p { font: 1.125rem/1.5 var(--serif, serif); margin-bottom: 14px; }
.landing-assistant .assistant-action {
  background: #176386;
  color: white;
  border-radius: var(--pg-radius-control);
  align-self: flex-end;
  justify-content: center;
  min-height: 40px;
  padding: 8px 16px;
  font-weight: 500;
}
.landing-assistant .assistant-action:hover { background: #16475f; }
.landing-assistant .assistant-action.secondary { background: #eff5f7; color: #185e7d; }
.landing-assistant .assistant-action.secondary:hover { background: #dbecef; }
.sessions { border-left: 1px solid #d9e3de; background: #f2f5f1; padding: 26px clamp(16px, 2.2cqw, 29px); }
.mode { font: 1.25rem/1.4 var(--serif, serif); }
.mode svg { color: #117ba5; }
.meter { justify-content: space-between; color: #536e68; margin-top: 20px; }
.progress { display: flex; gap: 4px; margin: 8px 0 18px; }
.progress i { flex: 1; height: 3px; background: #5f9284; }
.progress i.waiting { background: #daaa6c; }
.session-list { display: grid; gap: 8px; }
.landing-assistant .assistant-session {
  display: grid;
  grid-template-columns: auto 1fr auto;
  align-items: center;
  gap: 5px 9px;
  padding: 12px;
  border-radius: var(--pg-radius-control);
}
.kind { color: #527775; }
small { color: #307162; grid-column: 2; }
.arrow { grid-area: 1 / 3 / 3; color: #61828a; }
.assistant-session:hover { background: #e7efea; }
.assistant-session[aria-pressed="true"] { background: #fff; border-color: #b7cfcd; box-shadow: 0 2px 4px #29554d08; }
.assistant-session[aria-pressed="true"] .kind { color: #176386; }
@container (max-width: 680px) {
  .assistant-layout { display: flex; flex-direction: column-reverse; }
  .sessions { padding: 14px; border: 0; border-bottom: 1px solid #d9e3de; }
  .mode { font-size: 1rem; }
  .meter { display: none; }
  .progress { margin-bottom: 9px; }
  .session-list { grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 4px; }
  .landing-assistant .assistant-session { padding: 7px; display: flex; flex-direction: column; font-size: 0.75rem; }
  .assistant-session .arrow { display: none; }
  .assistant-session small { margin-top: auto; font-size: 0.75rem; }
  .desk { padding: 15px; gap: 13px; }
  .handoff { gap: 5px; }
  .report { padding: 13px; }
  .report li { grid-template-columns: auto 1fr; gap: 3px 10px; }
  .report li span:last-child { grid-column: 2; }
  .landing-assistant .assistant-action { width: 100%; }
}
@container (max-width: 370px) {
  .session-list { grid-template-columns: 1fr; }
  .landing-assistant .assistant-session { display: grid; grid-template-columns: auto 1fr minmax(0, 33%); }
  .assistant-session small { margin: 0; grid-column: 3; }
  .handoff span { flex-basis: 100%; }
  .handoff svg:not(.logo) { display: none; }
}
@media (prefers-reduced-motion: reduce) {
  .landing-assistant button { transition: none; }
}
</style>
