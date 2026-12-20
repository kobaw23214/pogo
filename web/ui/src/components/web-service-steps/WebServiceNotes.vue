<script setup lang="ts">
import { computed } from "vue";
import type { TimelineCall } from "@/agent/timeline";
import { serviceError, type ServiceNotes } from "@/agent/webServiceSteps";
import ServiceProgress from "./ServiceProgress.vue";
import TestBlock from "./TestBlock.vue";
import { refusalNote } from "./stepWords";

/**
 * What a Web service's step says under its row before it is opened (ui-details
 * 54): how its build goes while it runs, why it did not work, the tests that
 * did not pass. `bare` is folded live work: the steps of the build under the
 * status line, without the row.
 */
const props = defineProps<{ call: TimelineCall; kind: ServiceNotes; bare?: boolean; layered?: boolean }>();
const reason = computed(() => {
  const error = props.kind === "reason" ? serviceError(props.call) : undefined;
  return error ? refusalNote(error) : "";
});
</script>

<template>
  <div class="service-notes" :class="{ bare, layered }">
    <ServiceProgress v-if="kind === 'progress'" :call="call" />
    <p v-else-if="reason" class="service-note" data-testid="service-step-reason">{{ reason }}</p>
    <TestBlock v-else-if="kind === 'tests'" :call="call" />
  </div>
</template>

<style scoped>
/* Under the row's words, as what a row opens is: 26 in (board 02). */
.service-notes { min-width: 0; margin: 2px 0 6px 22px; }
.service-notes.layered { margin: 2px 0 8px 26px; }
.service-notes:empty { display: none; }
/* Folded live work: indented to the status line's words, as a file's lines are. */
.service-notes.bare { margin: 2px 0 6px 23px; }
/* Board 54: one sentence, 12/18 in the secondary ink — the row carries the red. */
.service-note { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
</style>
