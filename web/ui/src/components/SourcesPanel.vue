<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import CiteSourceRow from "./CiteSourceRow.vue";
import { numberCitations } from "@/agent/cite";
import { isPointedAt } from "@/agent/citeHover";
import { groupSourceOverview } from "@/agent/citeOverview";
import type { CiteSource } from "@/api/types";

/**
 * The sources at the end of an answer (ui-details 19): one quiet button,
 * "来源 4", that opens the list — a row per source, 36 high, its number, what
 * it is and where. Pointing at a marker in the answer lights its row here.
 *
 * Sources the answer read but cites nowhere stay one step further down, under
 * their own toggle: evidence a reader can inspect, not support for a claim.
 * An answer that cites nothing has no sources, only what it consulted, and
 * the button says so ("查阅材料 4").
 */
const props = defineProps<{
  sources: CiteSource[];
  text: string;
}>();

const { t } = useI18n();
const open = ref(false);
const otherOpen = ref(false);
const bodyId = `sources-${useId()}`;
const otherBodyId = `${bodyId}-other`;
const groups = computed(() => {
  const known = new Set(props.sources.map((src) => src.label));
  return groupSourceOverview(props.sources, numberCitations(props.text, known).nums);
});
const primary = computed(() => groups.value.cited.length ? groups.value.cited : groups.value.others);
const showOthers = computed(() => !groups.value.cited.length || otherOpen.value);
const lit = (label: string) => isPointedAt(props.sources, label);
</script>

<template>
  <div v-if="primary.length" class="sources-panel" role="group" :aria-label="t('cite.panelLabel')">
    <!-- A named group, not a landmark: one per answer would fill a screen
         reader's list of the page's areas (ui-details 46). -->
    <button type="button" class="trigger pg-tap" :aria-expanded="open" :aria-controls="bodyId" @click="open = !open">
      <span>{{ groups.cited.length ? t("sourceList.title") : t("sourceList.consulted") }}</span>
      <span class="count">{{ primary.length }}</span>
      <BlockGlyph class="chevron" :name="open ? 'chevron-up' : 'chevron-down'" />
    </button>

    <div v-if="open" :id="bodyId" class="source-card">
      <ul v-if="groups.cited.length" class="source-list" :aria-label="t('cite.cited')">
        <li v-for="item in groups.cited" :key="item.src.label">
          <CiteSourceRow :source="item.src" :num="item.num" :context="text" :lit="lit(item.src.label)" />
        </li>
      </ul>
      <section v-if="groups.others.length" class="source-others" :aria-label="t('cite.others')">
        <button v-if="groups.cited.length" type="button" class="other-trigger" :aria-expanded="showOthers" :aria-controls="otherBodyId" @click="otherOpen = !otherOpen">
          <BlockGlyph :name="showOthers ? 'chevron-down' : 'chevron-right'" />
          <span>{{ t('cite.otherMaterials', { n: groups.others.length }) }}</span>
        </button>
        <p v-else class="group-note">{{ t('cite.noInlineCitations') }}</p>
        <ul v-if="showOthers" :id="otherBodyId" class="source-list">
          <li v-for="item in groups.others" :key="item.src.label">
            <CiteSourceRow :source="item.src" />
          </li>
        </ul>
      </section>
    </div>
  </div>
</template>

<style scoped lang="scss">
.sources-panel {
  margin-top: 12px;
  min-width: 0;
}

/* A small tag below the answer: 24 high, note type, secondary ink, a fine
   edge and no fill until hover. 12px is the floor, so only one type step down. */
.trigger {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-full);
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  cursor: pointer;
  transition: background-color var(--pg-transition), border-color var(--pg-transition);

  &:hover {
    border-color: var(--el-border-color-light);
    background: var(--el-fill-color-lighter);
    color: var(--el-text-color-primary);
    transition-duration: 0s;
  }
}

.count {
  color: inherit;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
}

.chevron {
  font-size: 0.625rem;
  color: inherit;
}

@media (max-width: 600px) {
  /* The 44 a finger needs (ui-details 13). The press area is drawn from inside
     the 1px edge: 22, and eleven above and below. The answer's actions follow
     twelve below, each a 44 box whose own press area reaches eight further
     up; drawn over that strip, the chip keeps its eleven below, and the
     actions keep their boxes whole. */
  .trigger {
    z-index: 1;
  }

  .trigger::after {
    inset: -11px -4px;
  }
}

.source-card {
  max-width: var(--pg-measure);
  margin-top: 8px;
  padding: 8px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}

.source-list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.source-others {
  margin-top: 4px;
  padding-top: 4px;
  border-top: 1px solid var(--el-border-color-extra-light);

  &:first-child {
    margin-top: 0;
    padding-top: 0;
    border-top: 0;
  }
}

.other-trigger {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  height: 32px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  text-align: left;
  cursor: pointer;

  &:hover {
    background: var(--el-fill-color-lighter);
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline-offset: -2px;
  }

  .block-glyph {
    font-size: 0.875rem;
  }
}

.group-note {
  margin: 4px 8px 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
</style>
