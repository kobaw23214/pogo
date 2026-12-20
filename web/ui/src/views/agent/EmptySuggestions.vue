<script setup lang="ts">
import { computed } from "vue";
import { ArrowUpRight, Edit } from "@/components/icons/lineIcons";
import { useAgentPageContext } from "@/agent/page/context";

// The empty page's suggestions (board 09): three 44px rows under the
// composer; a click puts the suggestion in the composer (or sends it, when the
// set says so — onStarter decides, as it did for the cards). The Agent's
// owner gets one small link to edit them; adding, importing and exporting
// live in the dialog it opens, not on the page.
const { t, dive, starterCards, onStarter, canEditStarters, openStarterCards } = useAgentPageContext();

const rows = computed(() => starterCards.value.slice(0, 3));
</script>

<template>
  <div v-if="!dive.active.value && (rows.length || canEditStarters)" class="suggestions" data-testid="empty-suggestions">
    <ul v-if="rows.length" class="suggestion-list">
      <li v-for="(card, i) in rows" :key="i">
        <button type="button" class="suggestion" @click="onStarter(card)">
          <span class="suggestion-text">{{ card.label || card.title }}</span>
          <ArrowUpRight class="suggestion-go" />
        </button>
      </li>
    </ul>
    <div v-if="canEditStarters" class="suggestion-edit-row">
      <button type="button" class="suggestion-edit" @click="openStarterCards">
        <Edit class="suggestion-edit-icon" />
        <span>{{ t("agentView.empty.editStarters") }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped lang="scss">
/* Board 09: the text's measure, twenty under the composer. Rows 44 high
   with a hairline between them that stops twelve short of each end; 15/24 in
   the regular ink, which turns to the primary on a pale ground under the
   pointer, with an arrow that says where it goes. */
.suggestions {
  box-sizing: border-box;
  width: 100%;
  max-width: calc(var(--pg-measure) + 50px);
  margin: 0 auto;
  padding: 12px 25px 0;
}

.suggestion-list {
  list-style: none;
  margin: 0;
  padding: 0;
}

.suggestion-list li + li::before {
  content: "";
  display: block;
  height: 1px;
  margin: 0 12px;
  background: var(--el-border-color-extra-light);
}

.suggestion {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  height: 44px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: 0.9375rem;
  line-height: 1.5rem;
  text-align: left;
  cursor: pointer;
  transition:
    background var(--pg-transition),
    color var(--pg-transition);

  &:hover,
  &:focus-visible {
    background: var(--el-fill-color-lighter);
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

.suggestion-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The arrow appears with the hover, saying "this goes into the composer". */
.suggestion-go {
  flex: none;
  width: 16px;
  height: 16px;
  color: var(--el-text-color-secondary);
  opacity: 0;
  transition: opacity var(--pg-dur-fast) var(--pg-ease);

  .suggestion:hover &,
  .suggestion:focus-visible & {
    opacity: 1;
  }
}

.suggestion-edit-row {
  display: flex;
  justify-content: flex-end;
  /* Three less than the twelve on the board: the button is three taller
     above and below its words, so they stay where they were. */
  padding-top: 9px;
}

.suggestion-edit {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  /* The smallest thing to press is 24 high (ui-details 45); its words stay 18. */
  min-height: 1.5rem;
  padding: 0 4px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: 0.75rem;
  line-height: 1.125rem;
  cursor: pointer;

  &:hover {
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 2px;
  }
}

.suggestion-edit-icon {
  flex: none;
  width: 14px;
  height: 14px;
}

/* Phone-wide (board 13) the list keeps the page's sixteen from the window's
   sides, and the small link is a 44px target. */
@media (max-width: 599px) {
  .suggestions {
    padding: 12px 12px 0;
  }

  .suggestion-edit-row {
    padding-top: 0;
  }

  .suggestion-edit {
    height: 44px;
    padding: 0 4px;
  }
}
</style>
