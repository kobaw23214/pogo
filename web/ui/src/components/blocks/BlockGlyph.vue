<script setup lang="ts">
import { computed } from "vue";
import { blockGlyphPath, type BlockGlyphName } from "./blockGlyphs";

/**
 * The line icons the content blocks and result cards use (ui-details 35): a
 * 24 grid, 1.75 wide, round caps and joins, never filled, in the text's own
 * colour. Sized in em, so the button or row it sits in decides: 16 by
 * default, 14 beside 12px text.
 *
 * The tick is the one exception to the weight — 2 wide, as on the boards — so
 * that "copied" and "checked" read at 14px.
 */
const props = defineProps<{ name: BlockGlyphName }>();
const path = computed(() => blockGlyphPath(props.name));
</script>

<template>
  <svg class="block-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" :stroke-width="name === 'check' ? 2 : 1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" v-html="path" />
</template>

<style scoped>
.block-glyph {
  flex: none;
  width: 1em;
  height: 1em;
}
</style>
