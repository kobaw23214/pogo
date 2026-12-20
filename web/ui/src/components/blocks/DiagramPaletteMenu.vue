<script setup lang="ts">
import { computed, defineComponent, h, markRaw, type Component } from "vue";
import { useI18n } from "vue-i18n";
import PgIconButton from "@/components/base/PgIconButton.vue";
import PgMenu from "@/components/base/PgMenu.vue";
import type { PgMenuItem } from "@/components/base/menu";
import { DIAGRAM_PALETTES, applyDiagramPalette, diagramPaletteId } from "@/theme";
import BlockGlyph from "./BlockGlyph.vue";

/**
 * The colour style of diagrams and charts, as one icon in a block's header
 * (ui-details 06: every action is in the header). It opens the app's menu:
 * one row per palette — three stripes in the order a diagram stacks them
 * (node, accent, group), the name, where the hues come from — with the
 * current one ticked.
 *
 * The choice is not this diagram's: it is the reader's, and every diagram and
 * chart on the page follows it.
 */

/** The follow-skin default has no hues of its own; its stripes are the live diagram tokens. */
const SKIN_HUES = ["var(--pg-diagram-node)", "var(--pg-diagram-alt)", "var(--pg-diagram-cluster)"];

/** A palette's three stripes, in the 16px square a menu row keeps for an icon. */
function swatch(hues: readonly string[]): Component {
  return markRaw(defineComponent({
    name: "PaletteSwatch",
    render: () => h("span", { style: { display: "inline-flex", overflow: "hidden", borderRadius: "4px", boxShadow: "inset 0 0 0 1px var(--el-border-color)" } },
      hues.map(hue => h("i", { style: { display: "block", flex: "1 1 0", height: "100%", background: hue } }))),
  }));
}
const SWATCHES = new Map(DIAGRAM_PALETTES.map(palette => [palette.id, swatch(palette.hues ?? SKIN_HUES)]));

const { t } = useI18n();
const items = computed<PgMenuItem[]>(() => DIAGRAM_PALETTES.map(palette => ({
  key: palette.id,
  label: palette.id === "skin" ? t("contentBlock.paletteSkin") : palette.name,
  hint: palette.origin || undefined,
  icon: SWATCHES.get(palette.id),
  checked: palette.id === diagramPaletteId.value,
})));

function pick(id: string) {
  if (id !== diagramPaletteId.value) applyDiagramPalette(id);
}
</script>

<template>
  <PgMenu :items="items" :label="t('contentBlock.palette')" placement="bottom-end" @select="pick">
    <template #trigger="{ props, open }">
      <PgIconButton v-bind="props" :label="t('contentBlock.palette')" :size="28" :active="open" :tip="open ? false : undefined" data-block-action="palette">
        <BlockGlyph name="palette" />
      </PgIconButton>
    </template>
  </PgMenu>
</template>
