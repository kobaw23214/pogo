<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from "vue";
import { useI18n } from "vue-i18n";
import { vTip } from "@/components/base/tip";
import { Check, ChevronRight, Document, Globe, Monitor, Refresh, Search, Upload } from "@/components/icons/lineIcons";

const { t, locale } = useI18n();
const phone = ref(false);
const query = ref("");
const expanded = ref<number | null>(null);
const phase = ref<"preview" | "busy" | "done">("preview");
const title = computed(() => t("landingTour.web.title").replace("\n", /^(zh|ja)/.test(locale.value) ? "" : " "));
const chapters = computed(() => {
  const terms = query.value.trim().toLocaleLowerCase(locale.value);
  const contents = t("landingWeb.topics").split("\n");
  return t("landingTour.web.outline").split("\n")
    .map((name, index) => ({ name, index, body: contents[index] }))
    .filter(({ name, body }) => (name + " " + body).toLocaleLowerCase(locale.value).includes(terms));
});

// The landing page only simulates the service lifecycle. It never creates a service.
let timeout: number | undefined;
function deploy() {
  if (phase.value === "busy") return;
  if (phase.value === "done") {
    phase.value = "preview";
    return;
  }
  phase.value = "busy";
  timeout = window.setTimeout(() => { phase.value = "done"; }, 1050);
}
onBeforeUnmount(() => window.clearTimeout(timeout));
</script>

<template>
  <div class="landing-web" :data-phase="phase">
    <div class="viewer">
      <div class="viewer-tools">
        <span class="viewer-address"><Globe />{{ phase === "done" ? "handbook.example" : "handbook / index.html" }}</span>
        <div class="device-picker">
          <button type="button" :aria-label="t('landingWeb.desktop')" v-tip="t('landingWeb.desktop')" :aria-pressed="!phone" @click="phone = false">
            <Monitor />
          </button>
          <button type="button" :aria-label="t('landingWeb.phone')" v-tip="t('landingWeb.phone')" :aria-pressed="phone" @click="phone = true">
            <i class="phone-icon" aria-hidden="true"></i>
          </button>
        </div>
      </div>
      <div class="preview-page" :class="{ compact: phone }">
        <div class="book-hero">
          <div class="book-leaf" aria-hidden="true"></div>
          <div class="book-title"><Document />{{ title }}</div>
          <label class="search-field">
            <Search />
            <input v-model="query" type="search" :aria-label="t('landingWeb.search')" :placeholder="t('landingWeb.search')" @input="expanded = null" />
          </label>
        </div>
        <div class="book-pages">
          <div v-for="item in chapters" :key="item.index" class="chapter-row">
            <button type="button" :aria-expanded="expanded === item.index" @click="expanded = expanded === item.index ? null : item.index">
              <span>0{{ item.index + 1 }}</span>{{ item.name }}<ChevronRight />
            </button>
            <p v-if="expanded === item.index">{{ item.body }}</p>
          </div>
          <p v-if="!chapters.length" role="status">{{ t("landingWeb.empty") }}</p>
        </div>
      </div>
    </div>
    <div class="service-config">
      <div class="service-title"><Globe />{{ t("landingTour.web.tools") }}</div>
      <dl>
        <div><dt>{{ t("landingWeb.site") }}</dt><dd>handbook</dd></div>
        <div><dt>{{ t("landingWeb.type") }}</dt><dd>HTML</dd></div>
        <div><dt>{{ t("landingWeb.entry") }}</dt><dd>{{ t("landingTour.web.file") }}</dd></div>
      </dl>
      <div class="service-status" role="status">
        <strong><Check v-if="phase === 'done'" /><i v-else aria-hidden="true"></i>{{ t("landingWeb." + phase) }}</strong>
        <div class="status-bar" aria-hidden="true"></div>
        <p>{{ t(phase === "done" ? "landingWeb.result" : phase === "busy" ? "landingWeb.busy" : "landingWeb.ready") }}</p>
      </div>
      <button type="button" class="deploy-button" :aria-disabled="phase === 'busy'" @click="deploy">
        <Refresh v-if="phase === 'done'" /><Upload v-else />
        {{ t(phase === "done" ? "landingWeb.reset" : phase === "busy" ? "landingWeb.busy" : "landingWeb.action") }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.landing-web {
  display: grid;
  grid-template-columns: minmax(0, 1fr) clamp(248px, 27%, 326px);
  container-type: inline-size;
  color: #233c40;
  background: #fff;
  font: 0.875rem/1.5 var(--sans);
  overflow-wrap: anywhere;
}
.landing-web *, .landing-web *::before { box-sizing: border-box; }
button, input { color: inherit; font: inherit; border: 0; background: transparent; padding: 0; }
button { cursor: pointer; }
button:focus-visible, .search-field:focus-within { outline: 2px solid #006ec5; outline-offset: 2px; }
svg { width: 1.15em; height: 1.15em; flex: none; }
.viewer {
  padding: 19px clamp(18px, 3cqw, 45px) 26px;
  background-color: #e8efec;
  background-image: radial-gradient(#718e8038 .75px, transparent .85px);
  background-size: 13px 13px;
  min-width: 0;
}
.viewer-tools, .viewer-address, .device-picker, .device-picker button, .service-title,
.book-title, .search-field, .chapter-row button, .service-status strong, .deploy-button {
  display: flex;
  align-items: center;
  gap: 9px;
}
.viewer-tools { justify-content: space-between; margin-bottom: 15px; }
.viewer-address { color: #46625a; font: 0.8125rem var(--mono); }
.device-picker { gap: 2px; padding: 3px; background: #d7e3de; border-radius: var(--pg-radius-control); }
.device-picker button { width: 36px; height: 30px; justify-content: center; border-radius: var(--pg-radius-tag); color: #59716f; }
.device-picker button[aria-pressed="true"] { color: #0b6174; background: white; box-shadow: 0 1px 4px #1b43431c; }
.phone-icon { display: block; width: 10px; height: 16px; border: 1.5px solid currentColor; border-radius: 2px; }
.preview-page {
  width: 100%;
  max-width: 800px;
  margin-inline: auto;
  border: 1px solid #bdcdc3;
  background: #fffffc;
  box-shadow: 0 8px 22px #1c3e3112;
  transition: max-width .34s ease;
}
.preview-page.compact { max-width: 275px; }
.book-hero {
  isolation: isolate;
  position: relative;
  overflow: hidden;
  background: #e1e7d3;
  min-height: 158px;
  padding: 28px 6%;
  display: flex;
  flex-direction: column;
  gap: 18px;
  justify-content: center;
}
.book-leaf {
  position: absolute;
  z-index: -1;
  width: min(43%, 260px);
  aspect-ratio: 1;
  right: -2%;
  top: 50%;
  transform: translateY(-50%) rotate(-11deg);
  background: url("../../assets/studio/scientific-atlas.webp") 100% 100% / 300% 200% no-repeat;
  mix-blend-mode: multiply;
  mask-image: linear-gradient(90deg, transparent, black 32%);
}
.book-title { font: 500 clamp(1.3rem, 2.6cqw, 1.875rem)/1.22 var(--serif); color: #233e2d; }
.book-title svg { width: .9em; height: .9em; }
.search-field {
  width: min(72%, 340px);
  background: #fff;
  color: #537064;
  padding: 8px 11px;
  font-size: 0.8125rem;
  border: 1px solid #ced8c8;
  border-radius: var(--pg-radius-tag);
}
input { min-width: 0; width: 100%; outline: none; color: #203d35; }
input::placeholder { color: #5f766a; }
.book-pages { padding: 6px 6% 12px; min-height: 166px; }
.chapter-row + .chapter-row { border-top: 1px solid #e3e8e2; }
.chapter-row button { text-align: left; width: 100%; min-height: 49px; gap: 16px; }
.chapter-row button:hover, .chapter-row button[aria-expanded="true"] { color: #006886; }
.chapter-row span { color: #668076; font: 0.75rem var(--mono); }
.chapter-row svg { margin-left: auto; transition: transform .2s; }
.chapter-row button[aria-expanded="true"] svg { transform: rotate(90deg); }
p { margin: 0; color: #56706c; font-size: 0.8125rem; line-height: 1.65; }
.book-pages p { padding: 0 6px 14px 32px; }
.book-pages > p { padding: 24px 0; }
.compact .book-hero { padding-inline: 16px; }
.compact .book-title { font-size: 1.25rem; }
.compact .book-leaf { opacity: .52; }
.compact .search-field { width: 100%; }
.service-config {
  min-width: 0;
  padding: 30px clamp(18px, 2.4cqw, 31px);
  display: flex;
  flex-direction: column;
  border-left: 1px solid #d5dedb;
}
.service-title { font-size: 1.125rem; font-weight: 600; }
.service-title svg { color: #23677a; }
dl { margin: 23px 0; font-size: 0.8125rem; }
dl div { display: flex; justify-content: space-between; gap: 12px; padding: 12px 0; border-bottom: 1px solid #e5ece9; }
dt { color: #5d7272; }
dd { margin: 0; font-family: var(--mono); }
.service-status { margin: auto 0 16px; }
.service-status strong { color: #256075; font-weight: 550; }
.service-status i { width: 8px; height: 8px; border-radius: 50%; background: currentColor; }
.service-status p { min-height: 2.68rem; padding-top: 5px; }
.deploy-button { width: 100%; background: #193f4d; color: #fff; border-radius: var(--pg-radius-control); justify-content: center; min-height: 42px; padding: 8px; }
.deploy-button:hover { background: #20596d; }
.deploy-button[aria-disabled="true"] { opacity: .75; cursor: progress; }
[data-phase="busy"] .status-bar { margin-top: 6px; background: #e7efed; }
[data-phase="busy"] .status-bar::before { content: ""; display: block; height: 2px; background: #287e86; transform-origin: left; animation: deploy 1.05s linear; }
[data-phase="done"] .service-status strong { color: #257149; }
@keyframes deploy { from { transform: scaleX(0); } }
@container (max-width: 690px) {
  .viewer, .service-config { grid-column: 1 / -1; }
  .viewer { padding: 14px; }
  .service-config { border-left: none; border-top: 1px solid #d5dedb; padding: 19px; }
  dl { margin: 10px 0 16px; }
  dl div { padding: 9px 0; }
  .viewer-address { font-size: 0.75rem; }
}
@container (max-width: 410px) {
  .book-leaf { opacity: .52; }
  .book-hero { min-height: 134px; padding: 18px 16px; }
  .search-field { width: 100%; }
}
@media (prefers-reduced-motion: reduce) {
  .preview-page, .chapter-row svg { transition: none; }
  [data-phase="busy"] .status-bar::before { animation: none; }
}
</style>
