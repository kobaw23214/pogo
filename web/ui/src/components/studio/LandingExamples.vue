<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import { At, Chat, Check, Document, Lightning, Pin, Plus, Refresh, User } from "@/components/icons/lineIcons";

const { t } = useI18n();
const id = useId();
const inserted = ref(false);
const pinned = ref(true);
const replied = ref(false);
const outline = computed(() => {
  const items = t("landingTour.assistant.outline").split("\n");
  return pinned.value ? items : [...items.slice(1), items[0]];
});
</script>

<template>
  <div class="samples">
    <article class="example-shortcut">
      <div class="illustration">
        <div class="sheet">
          <header><Lightning />{{ t("shortcuts.title") }}<small aria-hidden="true">01</small></header>
          <div class="reference"><Document />{{ t("landingExamples.template") }}</div>
          <div class="result" :id="id + '-shortcut'" aria-live="polite" aria-atomic="true">
            <div class="hint" :aria-hidden="inserted">
              <Chat />{{ t("assistantMode.hintToAssistant") }}…
            </div>
            <div class="feedback" :class="{ insertion: inserted }" :aria-hidden="!inserted">
              <Check />
              <div>{{ t("landingExamples.insert") }}<small>{{ t("landingTour.assistant.file") }}</small></div>
            </div>
          </div>
          <button type="button" :aria-controls="id + '-shortcut'" :aria-pressed="inserted" @click="inserted = !inserted">
            <Refresh v-if="inserted" /><Plus v-else />
            <span class="labels">
              <span :aria-hidden="inserted">{{ t("shortcuts.insert") }}</span>
              <span :aria-hidden="!inserted">{{ t("landingAssistant.restart") }}</span>
            </span>
          </button>
        </div>
      </div>
      <h3>{{ t("shortcuts.title") }}</h3>
      <p>{{ t("shortcuts.description") }}</p>
    </article>
    <article class="example-memory">
      <div class="illustration">
        <div class="sheet">
          <header><Pin />{{ t("memoryPanel.types.user") }}<small aria-hidden="true">02</small></header>
          <button type="button" class="preference" role="switch" :aria-controls="id + '-outline'"
            :aria-checked="pinned" @click="pinned = !pinned">
            {{ t("landingExamples.prefer") }}<i aria-hidden="true"></i>
          </button>
          <ol :id="id + '-outline'" aria-live="polite" aria-atomic="true">
            <li v-for="(item, i) in outline" :key="item"><small>0{{ i + 1 }}</small>{{ item }}</li>
          </ol>
        </div>
      </div>
      <h3>{{ t("memoryPanel.title") }}</h3>
      <p>{{ t("landingExamples.memory") }}</p>
    </article>
    <article class="example-group">
      <div class="illustration">
        <div class="sheet">
          <header><Chat />{{ t("rooms.title") }}<small aria-hidden="true">03</small></header>
          <div class="speech"><User />{{ t("landingExamples.ask") }}</div>
          <div class="result" :id="id + '-answer'" aria-live="polite" aria-atomic="true">
            <div class="hint" :aria-hidden="replied"><At />{{ t("landingTour.assistant.role") }}</div>
            <div class="speech feedback" :class="{ reply: replied }" :aria-hidden="!replied">
              <Check />{{ t("landingExamples.answer") }}
            </div>
          </div>
          <button type="button" :aria-controls="id + '-answer'" :aria-pressed="replied" @click="replied = !replied">
            <Refresh v-if="replied" /><At v-else />
            <span class="labels">
              <span :aria-hidden="replied">{{ t("landingExamples.askAgent") }}</span>
              <span :aria-hidden="!replied">{{ t("landingAssistant.restart") }}</span>
            </span>
          </button>
        </div>
      </div>
      <h3>{{ t("rooms.title") }}</h3>
      <p>{{ t("landingTour.groupChat") }}</p>
    </article>
  </div>
</template>

<style scoped>
.samples { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 28px; margin-top: 52px; }
.samples * { box-sizing: border-box; }
.example-memory { margin-top: 54px; }
.example-group { margin-top: 16px; }
.illustration {
  position: relative;
  isolation: isolate;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  place-items: center;
  min-height: clamp(342px, 28vw, 420px);
  padding: 34px 20px;
  border: 1px solid #45371e21;
}
.illustration::before {
  content: "";
  position: absolute;
  inset: 4px;
  z-index: -1;
  background: url("../../assets/studio/scientific-atlas.webp") 0 100% / 300% 200%;
}
.example-memory .illustration::before { background-position: 50% 100%; }
.example-group .illustration::before { background-position: 100% 100%; }
.sheet {
  width: min(100%, 272px);
  padding: 18px;
  background: #fffdf6;
  border: 1px solid #46413336;
  color: #273c42;
  rotate: -2deg;
  font: 0.875rem/1.5 var(--sans);
  overflow-wrap: anywhere;
}
.example-memory .sheet { rotate: 1.5deg; }
.example-group .sheet { rotate: -1deg; }
.samples h3 { margin: 22px 0 8px; font: 400 clamp(1.625rem, 2.3vw, 2.375rem)/1.25 var(--serif); }
.samples p { margin: 0; color: #4f6057; font: 0.9375rem/1.75 var(--sans); }
.sheet header, button, .reference, .speech, .feedback, .hint, li { display: flex; align-items: center; gap: 8px; }
.sheet header { font-size: 0.9375rem; font-weight: 600; margin-bottom: 12px; }
.sheet header svg { color: #166082; }
.sheet svg { width: 1.0625rem; height: 1.0625rem; flex-shrink: 0; }
.sheet small { font: 0.75rem/1.5 var(--mono); color: #536965; }
.sheet header small { margin-left: auto; }
.reference, .speech, .feedback, .hint { padding: 10px; }
.reference, .speech { background: #f0ecdf; }
/* Both states size the same grid cell. Even wrapped translations leave the
   button, its focus outline and the next article at the same position. */
.result, .labels { display: grid; grid-template-columns: minmax(0, 1fr); }
.result { margin-top: 7px; min-height: 58px; }
.result > *, .labels > * { grid-area: 1 / 1; }
.result > [aria-hidden=true], .labels > [aria-hidden=true] { visibility: hidden; }
.hint { color: #51646c; border: 1px dashed #bccdc9; }
.feedback { background: #e1efe9; color: #165b4d; }
.feedback small { display: block; }
button {
  min-height: 44px;
  margin-top: 12px;
  padding: 8px 10px;
  justify-content: center;
  width: 100%;
  font: inherit;
  font-weight: 500;
  color: #fff;
  background: #1d5368;
  border: 1px solid transparent;
  cursor: pointer;
}
button[aria-pressed=true], button.preference { background: #eef4f3; border-color: #c3d7d3; color: #174b61; }
button.preference { justify-content: space-between; text-align: left; }
button:focus-visible { outline: 2px solid #0064ab; outline-offset: 3px; }
@media (hover: hover) {
  button:hover { background: #0f4158; }
  button[aria-pressed=true]:hover, button.preference:hover { background: #dcebe8; border-color: #709d95; }
}
button:active { border-color: #197363; }
.preference i { flex: none; width: 34px; padding: 3px; background: #6a7473; border-radius: var(--pg-radius-bubble); }
.preference i::before { content: ""; display: block; width: 14px; height: 14px; border-radius: 50%; background: white; }
.preference[aria-checked=true] i { background: #197363; }
.preference[aria-checked=true] i::before { translate: 14px 0; }
ol { list-style: none; margin: 8px 0 0; padding: 0; }
li { border-bottom: 1px solid #deddd4; padding: 6px 4px; }
li:first-child { color: #165b4d; background: #e1efe9; }
@media (prefers-reduced-motion: no-preference) {
  .motion-enabled:not(.login-open) .preference i::before { transition: translate .17s ease-out; }
  .motion-enabled:not(.login-open) .feedback[aria-hidden=false] { animation: ink-in .22s ease-out; }
  @keyframes ink-in { from { opacity: .4; } to { opacity: 1; } }
}
@media (max-width: 1060px) {
  .samples { gap: 16px; }
  .sheet { padding: 13px; }
  .illustration { padding-inline: 16px; }
}
@media (max-width: 860px) {
  .samples { grid-template-columns: 1fr; gap: 32px; }
  .samples article { margin: 0; }
  .illustration { min-height: 312px; padding-block: 30px; }
  .samples h3 { margin-top: 15px; }
}
</style>
