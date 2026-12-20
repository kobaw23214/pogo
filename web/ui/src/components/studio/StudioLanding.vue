<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { vTip } from "@/components/base/tip";
import { AppWindow, ChevronDown, ChevronUp, Sparkles, Workflow } from "@/components/icons/lineIcons";
import Logo from "@/components/Logo.vue";
import AtlasViewer from "./AtlasViewer.vue";
import LandingAssistant from "./LandingAssistant.vue";
import LandingWorkflow from "./LandingWorkflow.vue";
import LandingWeb from "./LandingWeb.vue";
import LandingCapability from "./LandingCapability.vue";
import LandingExamples from "./LandingExamples.vue";
import { chapters, cinemaPlanes, type Chapter } from "./landingMotionConfig";
import { anatomyFocusContent, landingScenarios, type CapabilityKey, type LandingScenarioKey } from "./studioLandingContent";
import { useLandingMotion } from "./useLandingMotion";

const props = defineProps<{ loginOpen: boolean }>();
const emit = defineEmits<{ login: [opener: HTMLElement] }>();
const { t: tr, locale } = useI18n();
const viewer = ref<InstanceType<typeof AtlasViewer> | null>(null);
const scroller = ref<HTMLElement | null>(null);
const mobileMenu = ref<HTMLDetailsElement | null>(null);
const {
  chapter: activeChapter,
  spreadOpen,
  toggleSpread,
  go,
  moving,
  reduced,
  toggle,
} = useLandingMotion(
  scroller,
  computed(() => props.loginOpen),
);
const activeCapability = ref<CapabilityKey | null>("agent");
const anatomyCaption = computed(() =>
  activeCapability.value ? anatomyFocusContent[activeCapability.value].caption : tr("studioLandingLabels.anatomyTitle"),
);
const anatomyLines = computed(() => anatomyFocusContent[activeCapability.value ?? "agent"].lines);
const activeScenario = ref<LandingScenarioKey>("assistant");
const scenario = computed(() => landingScenarios[activeScenario.value]);
const scenarios = ["assistant", "workflow", "web"] as const;
const scenarioIcons = { assistant: Sparkles, workflow: Workflow, web: AppWindow };
const panels = { assistant: LandingAssistant, workflow: LandingWorkflow, web: LandingWeb };
const nav = [
  { id: "capabilities", name: "studioManagement.text369" },
  { id: "workspace", name: "studioManagement.text370" },
  { id: "possibilities", name: "studioManagement.text371" },
] as const;
const folds = computed(
  () =>
    [
      {
        id: "agent",
        name: "Agent",
        sub: tr("studioManagement.text404"),
        text: tr("studioManagement.text405"),
      },
      {
        id: "model",
        name: tr("studioLandingLabels.models"),
        sub: tr("studioManagement.text409"),
        text: tr("studioManagement.text410"),
      },
      {
        id: "skill",
        name: locale.value.startsWith("zh") ? "Skill" : tr("studioShell.navSkills"),
        sub: tr("studioManagement.text413"),
        text: tr("studioManagement.text414"),
      },
      {
        id: "mcp",
        name: "MCP",
        sub: tr("studioManagement.text418"),
        text: tr("studioManagement.text419"),
      },
      {
        id: "dsh",
        name: tr("landingTour.dshLabel"),
        sub: tr("landingTour.dshSubtitle"),
        text: tr("landingTour.dshDescription"),
      },
    ] as const,
);
function closeMenu(event: Event) {
  const menu = mobileMenu.value;
  if (!menu?.open) return;
  if (event.type === "keydown") {
    menu.open = false;
    menu.querySelector("summary")?.focus();
  } else if (event.target instanceof Node && !menu.contains(event.target)) {
    menu.open = false;
  }
}

function requestLogin(event: MouseEvent) {
  if (event.currentTarget instanceof HTMLElement) emit("login", event.currentTarget);
}

function scrollTo(id: Chapter) {
  if (mobileMenu.value) mobileMenu.value.open = false;
  go(id);
}

function toggleCapability(key: CapabilityKey) {
  activeCapability.value = activeCapability.value === key ? null : key;
}
</script>

<template>
  <div
    ref="scroller"
    :lang="locale"
    class="studio-landing"
    @click="closeMenu"
    @focusin="closeMenu"
    @keydown.esc="closeMenu"
    :class="{ 'motion-enabled': moving, 'login-open': loginOpen }"
  >
    <a class="skip-link" href="#capabilities" @click.prevent="scrollTo('capabilities')">{{
      tr("studioManagement.text366")
    }}</a>
    <header class="site-header">
      <a href="#overview" @click.prevent="scrollTo('overview')" class="brand" :aria-label="tr('studioManagement.text367')"
        ><Logo :size="36" /><span>pogo</span><small>{{ tr("studioLandingLabels.foundation") }}</small></a
      >
      <nav class="desktop-nav" :aria-label="tr('studioManagement.text368')">
        <a
          v-for="item in nav"
          :key="item.id"
          :href="'#' + item.id"
          :aria-current="activeChapter === item.id ? 'location' : undefined"
          @click.prevent="scrollTo(item.id)"
          >{{ tr(item.name) }}</a
        >
      </nav>
      <button
        v-if="!reduced"
        type="button"
        class="motion-button"
        :aria-pressed="moving"
        :aria-label="tr('atlasUI.motion')"
        v-tip="tr('atlasUI.motion')"
        @click="toggle"
      >
        <span class="motion-track" aria-hidden="true"></span><span>{{ tr("atlasUI.motion") }}</span>
      </button>
      <button class="button button-dark header-login" type="button" @click="requestLogin">
        {{ tr("studioManagement.text372") }} <span>↗</span>
      </button>
      <details ref="mobileMenu" class="mobile-menu">
        <summary :aria-label="tr('studioManagement.text373')">☰</summary>
        <nav :aria-label="tr('studioManagement.text374')">
          <a
            v-for="item in nav"
            :key="item.id"
            :href="'#' + item.id"
            :aria-current="activeChapter === item.id ? 'location' : undefined"
            @click.prevent="scrollTo(item.id)"
            >{{ tr(item.name) }}</a
          >
        </nav>
      </details>
      <span class="reading-progress" aria-hidden="true"></span>
    </header>

    <aside class="chapter-nav" :aria-label="tr('studioManagement.text375')">
      <a
        v-for="(id, index) in chapters"
        :key="id"
        :href="'#' + id"
        :aria-label="tr('studioManagement.text' + (376 + index))"
        :class="{ 'is-active': activeChapter === id }"
        :aria-current="activeChapter === id ? 'location' : undefined"
        @click.prevent="scrollTo(id)"
        ><span>0{{ index + 1 }}</span
        ><b>{{ tr("studioManagement.text" + (376 + index)) }}</b
        ><i></i
      ></a>
    </aside>
    <main>
      <section id="overview" class="chapter opening-scene" aria-labelledby="opening-title">
        <div class="opening-stage" :class="{ unfolded: spreadOpen }">
          <div class="opening-grid" aria-hidden="true"></div>
          <span class="opening-watermark" aria-hidden="true">pogo</span>
          <div class="cinema-meta opening-meta">
            <span><i></i> {{ tr("studioEntry.atlas") }}</span
            ><span>{{ tr("studioLandingLabels.unfolded") }}</span
            ><span>{{ tr("studioManagement.text381") }}</span>
          </div>
          <div class="opening-art" id="atlas-prints" role="group" :aria-label="tr('studioManagement.text382')">
            <svg class="opening-wires" viewBox="0 0 1000 650" fill="none" aria-hidden="true">
              <g stroke="currentColor">
                <path d="M110 390 270 130 700 76 920 460 660 570 110 390Z" />
                <path d="m270 130 390 440M110 390h810M700 76 420 530" stroke-dasharray="4 8" />
                <circle cx="530" cy="340" r="160" />
                <circle cx="530" cy="340" r="220" stroke-dasharray="1 12" />
              </g>
              <g fill="currentColor">
                <rect x="104" y="384" width="12" height="12" />
                <rect x="264" y="124" width="12" height="12" />
                <rect x="694" y="70" width="12" height="12" />
                <rect x="914" y="454" width="12" height="12" />
              </g>
            </svg>
            <div
              v-for="plane in cinemaPlanes"
              :key="plane.id"
              class="cinema-paper"
              :class="[`paper-${plane.kind}`, `atlas-${plane.id}`]"
              :data-plane="plane.id"
              :style="{
                left: `${plane.x}%`,
                top: `${plane.y}%`,
                width: `${plane.w}%`,
                '--paper-rotation': `${plane.r}deg`,
                zIndex: plane.z,
              }"
            >
              <template v-if="plane.kind === 'archive'"
                ><small>{{ tr("studioLandingLabels.archive") }}</small>
                <div class="archive-lines"></div>
                <span>{{ tr("studioLandingLabels.observeConnectCreate") }}</span></template
              >
              <template v-else-if="plane.kind === 'blueprint'"
                ><small>{{ tr("studioLandingLabels.connections") }}</small
                ><svg viewBox="0 0 240 180" fill="none" stroke="currentColor">
                  <circle cx="120" cy="90" r="62" />
                  <ellipse cx="120" cy="90" rx="104" ry="35" transform="rotate(-26 120 90)" />
                  <path d="M16 90h208M120 10v160M38 25h164v130H38z" />
                  <circle cx="120" cy="90" r="12" /></svg
                ><span>{{ tr("studioLandingLabels.modelSkillMcp") }}</span></template
              >
              <template v-else-if="plane.kind === 'vellum'"
                ><small>{{ tr("studioLandingLabels.openEnded") }}</small
                ><strong>∞</strong><span>{{ tr("studioLandingLabels.yourIdeas") }}</span></template
              >
              <template v-else-if="plane.kind === 'ticket'"
                ><b>pogo</b><small style="white-space: pre-line">{{ tr("studioLandingLabels.buildPossibility") }}</small
                ><i>↗</i></template
              >
              <template v-else-if="plane.kind === 'tag'"
                ><i></i
                ><span style="white-space: pre-line">{{ tr("studioLandingLabels.connectComposeCreate") }}</span></template
              >
              <template v-else>
                <span class="paper-register"
                  >{{ String(plane.z).padStart(2, "0") }} / {{ tr("studioEntry.atlasShort") }}</span
                >
                <button
                  v-if="spreadOpen"
                  type="button"
                  class="print-zoom"
                  aria-haspopup="dialog"
                  :aria-label="tr('atlasUI.view', { name: tr('atlasUI.' + plane.id) })"
                  @click="viewer?.open(plane.id)"
                />
              </template>
            </div>
          </div>
          <div class="atlas-center" aria-hidden="true">
            <div class="atlas-orbit"></div>
            <Logo :size="48" />
            <p>
              {{ tr("studioManagement.text389") }}<br />{{ tr("studioManagement.text390")
              }}<span>{{ tr("studioManagement.text391") }}</span>
            </p>
          </div>
          <div class="opening-copy">
            <p class="cinema-eyebrow">{{ tr("studioLandingLabels.nextFoundation") }}</p>
            <h1 id="opening-title">
              {{ tr("studioManagement.text383") }}<br />{{ tr("studioManagement.text384")
              }}<span>{{ tr("studioManagement.text385") }}<i aria-hidden="true">✳</i></span
              >{{ locale === "zh-CN" ? "。" : "" }}
            </h1>
            <div class="opening-intro">
              <p>{{ tr("studioManagement.text386") }}<br />{{ tr("landingTour.intro") }}</p>
              <button class="cinema-button" type="button" @click="requestLogin">
                {{ tr("studioManagement.text388") }} <span>↗</span>
              </button>
            </div>
          </div>
          <div class="opening-bottom">
            <span>{{ spreadOpen ? tr("atlasUI.browse") : tr("studioLandingLabels.selfHosted") }}</span>
            <button
              type="button"
              class="spread-button"
              aria-controls="atlas-prints"
              :aria-expanded="spreadOpen"
              @click="toggleSpread"
            >
              {{ tr(spreadOpen ? "atlasUI.close" : "atlasUI.open") }}
              <ChevronUp v-if="spreadOpen" /><ChevronDown v-else />
            </button>
            <a href="#capabilities" @click.prevent="scrollTo('capabilities')"
              >{{ tr("studioManagement.text369") }} <ChevronDown
            /></a>
          </div>
        </div>
      </section>

      <section class="capabilities section-pad chapter" id="capabilities" aria-labelledby="capability-title">
        <div class="section-heading">
          <p class="eyebrow">{{ tr("studioLandingLabels.foundationChapter") }}</p>
          <h2 id="capability-title">
            {{ tr("studioManagement.text399") }}<br />{{ tr("studioManagement.text400")
            }}<span class="outline-word">{{ tr("studioManagement.text401") }}</span>
          </h2>
          <p class="section-lead">{{ tr("studioManagement.text402") }}<br />{{ tr("studioManagement.text403") }}</p>
        </div>
        <div class="capability-layout">
          <div class="anatomy-art" aria-hidden="true" :data-focus="activeCapability">
            <Transition name="anatomy-swap" mode="out-in"
              ><span class="anatomy-caption" :key="anatomyCaption">{{ anatomyCaption }}</span></Transition
            >
            <div class="anatomy-back">
              <span>{{ tr("studioLandingLabels.skillMethods") }}</span
              ><em class="anatomy-tag">{{ anatomyFocusContent.skill.tag }}</em>
            </div>
            <div class="anatomy-mid art-iris">
              <em class="anatomy-tag">{{ anatomyFocusContent.model.tag }}</em>
            </div>
            <div class="anatomy-dsh art-wave">
              <em class="anatomy-tag">{{ anatomyFocusContent.dsh.tag }}</em>
            </div>
            <div class="anatomy-front">
              <Logo :size="76" /><Transition name="anatomy-swap" mode="out-in"
                ><span :key="anatomyLines[0]">{{ anatomyLines[0] }}<br />{{ anatomyLines[1] }}</span></Transition
              ><i>↗</i><em class="anatomy-tag">{{ anatomyFocusContent.agent.tag }}</em>
            </div>
            <div class="anatomy-corner art-shell">
              <em class="anatomy-tag">{{ anatomyFocusContent.mcp.tag }}</em>
            </div>
            <div class="anatomy-axis">
              <i></i><span>{{ tr("studioLandingLabels.definePossibilities") }}</span>
            </div>
            <div class="anatomy-ruler">+ ───── + ───── + ───── +</div>
          </div>
          <div class="capability-folds">
            <article
              v-for="(fold, index) in folds"
              :key="fold.id"
              class="capability-fold"
              :class="{ 'is-open': activeCapability === fold.id }"
            >
              <button
                class="fold-trigger"
                type="button"
                :aria-expanded="activeCapability === fold.id"
                :aria-controls="'fold-' + fold.id"
                @click="toggleCapability(fold.id)"
              >
                <span class="fold-no">0{{ index + 1 }}</span>
                <span class="fold-name"
                  >{{ fold.name }} <small>{{ fold.sub }}</small></span
                >
                <span class="fold-icon" aria-hidden="true"></span>
              </button>
              <div class="fold-panel" :id="'fold-' + fold.id" :aria-hidden="activeCapability !== fold.id">
                <div>
                  <div class="fold-body">
                    <p>{{ fold.text }}</p>
                    <LandingCapability v-if="activeCapability === fold.id" :kind="fold.id" />
                  </div>
                </div>
              </div>
            </article>
          </div>
        </div>
        <div class="section-end">
          <span>{{ tr("studioLandingLabels.foundationRemains") }}</span
          ><span>POGO / 02</span>
        </div>
      </section>

      <section class="workspace section-pad chapter" id="workspace" aria-labelledby="workspace-title">
        <div class="workspace-heading">
          <div>
            <p class="eyebrow">{{ tr("studioLandingLabels.intentAction") }}</p>
            <h2 id="workspace-title">
              {{ tr("studioManagement.text423") }}<br />{{ tr("studioManagement.text424")
              }}<span>{{ tr("studioManagement.text425") }}</span>
            </h2>
          </div>
          <div class="workspace-aside">
            <p>{{ activeScenario === "assistant" ? tr("landingTour.assistantLead") : scenario.cardBody }}</p>
            <div class="scenario-switch" role="group" :aria-label="tr('landingTour.examples')">
              <button
                v-for="item in scenarios"
                :key="item"
                type="button"
                :aria-pressed="activeScenario === item"
                @click="activeScenario = item"
              >
                <component :is="scenarioIcons[item]" aria-hidden="true" />{{ landingScenarios[item].tab }}
              </button>
            </div>
          </div>
        </div>
        <div class="demo-desk">
          <div class="demo-window">
            <div class="demo-bar">
              <span class="window-dots" aria-hidden="true"><i></i><i></i><i></i></span>
              <span>pogo / {{ scenario.tab }}</span>
              <span>{{ tr("landingTour.examples") }}</span>
            </div>
            <div class="demo-screen">
              <KeepAlive>
                <component :is="panels[activeScenario]" />
              </KeepAlive>
            </div>
          </div>
        </div>
      </section>

      <section class="possibilities section-pad chapter" id="possibilities" aria-labelledby="possibilities-title">
        <div class="possibility-heading">
          <div>
            <p class="eyebrow">{{ tr("studioLandingLabels.openCanvas") }}</p>
            <h2 id="possibilities-title">{{ tr("studioManagement.text450") }}</h2>
          </div>
          <p>{{ tr("studioManagement.text451") }}<br />{{ tr("studioManagement.text452") }}</p>
        </div>
        <LandingExamples />
      </section>

      <section class="begin section-pad chapter" id="begin" aria-labelledby="begin-title">
        <div class="begin-art" aria-hidden="true">
          <div class="begin-plane bp1 art-neuron"></div>
          <div class="begin-plane bp2 art-shell"></div>
          <div class="begin-plane bp3 art-wave"></div>
          <div class="begin-plane bp4 art-leaf"></div>
          <div class="begin-plane bp5"><span>pogo</span><i>↗</i></div>
        </div>
        <div class="begin-content">
          <p class="eyebrow">{{ tr("studioLandingLabels.nextChapter") }}</p>
          <h2 id="begin-title">{{ tr("studioManagement.text469") }}<br />{{ tr("studioManagement.text470") }}</h2>
          <p>{{ tr("studioManagement.text471") }}<br />{{ tr("studioManagement.text472") }}</p>
          <button class="button button-dark" type="button" @click="requestLogin">
            {{ tr("studioManagement.text372") }} <span>↗</span>
          </button>
        </div>
        <footer class="site-footer">
          <a href="#overview" @click.prevent="scrollTo('overview')" class="footer-brand"
            >pogo <span>{{ tr("studioLandingLabels.foundation") }}</span></a
          >
          <div>
            <a href="#capabilities" @click.prevent="scrollTo('capabilities')">{{ tr("studioManagement.text369") }}</a
            ><a href="#workspace" @click.prevent="scrollTo('workspace')">{{ tr("studioManagement.text370") }}</a
            ><a href="#possibilities" @click.prevent="scrollTo('possibilities')">{{ tr("studioManagement.text371") }}</a>
          </div>
          <small>POGO / {{ tr("studioLandingLabels.foundation") }}</small>
        </footer>
      </section>
    </main>
    <AtlasViewer ref="viewer" />
  </div>
</template>

<style scoped src="./studioLanding.css"></style>
<style scoped src="./studioLandingDetails.css"></style>
<style scoped src="./studioOpening.css"></style>
<style scoped src="./studioStory.css"></style>
