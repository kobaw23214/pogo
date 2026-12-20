<script setup lang="ts">
import { nextTick, ref } from "vue";
import { PgButton, PgIconButton } from "@/components/base";
import { IconClose, IconPlus } from "./icons";
import SecretField from "./SecretField.vue";

/**
 * Name/value pairs, one pair to a row (ui-details 38): request headers,
 * environment variables. A Record's order is invisible to the user, so the
 * form keeps them as ordered rows and the save turns them back into a map.
 *
 * The rows are the form's own array and are edited in place, so the form's
 * change count sees every keystroke without a round trip through an event.
 *
 * Each input is named for a screen reader by its column (the visible label
 * above names the group); adding a row puts the cursor in its name.
 *
 * A value can be a saved secret — a header named for a credential comes back
 * from the server as a stand-in — so the value cell is a SecretField: "Saved"
 * with a way to replace it, an ordinary input for everything else.
 */
const props = defineProps<{
  rows: { k: string; v: string }[];
  /** Accessible names of the two columns and of the remove and add buttons. */
  nameLabel: string;
  valueLabel: string;
  removeLabel: string;
  addLabel: string;
  /** What a saved secret reads as, and the two ways out of it (SecretField). */
  savedLabel: string;
  replaceLabel: string;
  keepLabel: string;
  namePlaceholder?: string;
  valuePlaceholder?: string;
  disabled?: boolean;
}>();

const root = ref<HTMLElement | null>(null);

// A row's place in the list changes when one above it is removed; what a cell
// remembers about its row (that its secret is being replaced) must not move to
// the next row with the index.
const ids = new WeakMap<object, number>();
let lastId = 0;
function keyOf(row: object): number {
  let id = ids.get(row);
  if (id === undefined) {
    id = ++lastId;
    ids.set(row, id);
  }
  return id;
}

async function add() {
  props.rows.push({ k: "", v: "" });
  await nextTick();
  const names = root.value?.querySelectorAll<HTMLInputElement>(".pair-rows__name input");
  names?.[names.length - 1]?.focus();
}
</script>

<template>
  <div ref="root" class="pair-rows">
    <div v-for="(row, index) in rows" :key="keyOf(row)" class="pair-rows__row">
      <el-input
        v-model="row.k"
        class="pair-rows__name is-code"
        :aria-label="nameLabel"
        :placeholder="namePlaceholder"
        :disabled="disabled"
        spellcheck="false"
        autocapitalize="off"
      />
      <SecretField
        v-model="row.v"
        class="pair-rows__value"
        :aria-label="valueLabel"
        :placeholder="valuePlaceholder"
        :disabled="disabled"
        :saved-label="savedLabel"
        :replace-label="replaceLabel"
        :keep-label="keepLabel"
      />
      <PgIconButton :size="28" :icon-size="14" :label="removeLabel" :disabled="disabled" @click="rows.splice(index, 1)"><IconClose :size="14" /></PgIconButton>
    </div>
    <PgButton class="pair-rows__add" variant="text" size="sm" :disabled="disabled" @click="add">
      <template #icon><IconPlus /></template>{{ addLabel }}
    </PgButton>
  </div>
</template>

<style scoped>
.pair-rows {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 8px;
}

.pair-rows__row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.pair-rows__name {
  flex: 0 1 180px;
  min-width: 96px;
}

.pair-rows__value {
  flex: 1 1 0;
  min-width: 0;
}

.pair-rows__add {
  align-self: flex-start;
}
</style>
