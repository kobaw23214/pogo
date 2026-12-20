<script setup lang="ts">
import { computed } from "vue";
import { More, OpenExternal } from "@/components/icons/lineIcons";
import { PgButton, PgIconButton, PgMenu } from "@/components/base";
import StatusDot from "./StatusDot.vue";
import { serviceStatus, type ServiceItem } from "./model";
import { newsSeen } from "./seenNews";
import { useServiceActions } from "./useServiceActions";
import { useServiceWords, type RowWho } from "./useServiceWords";

/**
 * One service of the list (ui-details 50): the dot, its name, a line under it
 * and one word at the end, which gives way to 打开 and 更多 (and 留下来, for one
 * that goes with its conversation) while the row is pointed at or holds focus.
 * A press on the row goes into the service.
 *
 * The row itself is one stop of the list's one (ServiceList keeps the arrows);
 * the buttons at its end are reached with → and are in no Tab order.
 */
const props = defineProps<{ item: ServiceItem; tabindex: number; phone: boolean; hintId: string }>();
const emit = defineEmits<{ enter: []; focus: [] }>();
const { say, stateWord, subLine, subTone, rowLabel } = useServiceWords();
const actions = useServiceActions();
const now = computed(() => actions.now());
/** Whose the second line names (ui-details 50, second phase). */
const who = computed<RowWho>(() => ({ agent: actions.panel.agentName.value, seen: newsSeen }));
const tone = computed(() => subTone(props.item, now.value, who.value));
const status = computed(() => serviceStatus(props.item));
const keeps = computed(() => props.item.kind === "site" && actions.panel.canKeep.value && !actions.deleting(props.item));
const menu = computed(() => actions.menu(props.item));
let menuRef: InstanceType<typeof PgMenu> | null = null;
function setMenu(value: unknown) { menuRef = value as InstanceType<typeof PgMenu> | null; }
defineExpose({ openMenu: () => menuRef?.show() });
</script>

<template>
  <li class="service-row" :class="{ phone, keeps }" :data-key="item.key" data-testid="web-service-row">
    <button
      type="button"
      class="main"
      :tabindex="tabindex"
      :aria-label="rowLabel(item, now, who)"
      :aria-describedby="hintId"
      @click="emit('enter')"
      @focus="emit('focus')"
    >
      <span class="mark"><StatusDot :tone="status.dot" /></span>
      <span class="text">
        <span class="name">{{ item.name }}</span>
        <span class="sub" :class="tone && `is-${tone}`" data-testid="web-service-line">{{ subLine(item, now, phone, who) }}</span>
      </span>
      <span class="end" :class="[`is-${status.tone}`, { chip: status.key === 'confirm' }]" data-testid="web-service-state">{{ stateWord(item) }}</span>
    </button>
    <span class="acts">
      <PgButton v-if="keeps && !phone" size="sm" tabindex="-1" :loading="actions.panel.keeping.value === item.id" :disabled="actions.busy(item) || !!actions.panel.keeping.value && actions.panel.keeping.value !== item.id" :aria-label="say('action.keepNamed', { name: item.name })" data-testid="web-service-keep" @click="actions.keep(item)">{{ say('action.keep') }}</PgButton>
      <PgIconButton v-if="!phone && actions.canOpen(item)" :size="28" :icon-size="16" tabindex="-1" :label="say('action.openNamed', { name: item.name })" :tip="say('action.open')" data-testid="web-service-open" @click="actions.open(item)"><OpenExternal /></PgIconButton>
      <PgMenu :ref="setMenu" :items="menu" :label="say('moreNamed', { name: item.name })" :sheet="item.name" :cancel-label="say('cancel')" placement="bottom-end" @select="actions.choose(item, $event)">
        <template #trigger="{ props: bind }">
          <PgIconButton v-bind="bind" class="more" :size="28" :icon-size="phone ? 18 : 16" :tabindex="phone ? 0 : -1" :label="say('moreNamed', { name: item.name })" :tip="say('more')" :disabled="!menu.length" data-testid="web-service-more"><More /></PgIconButton>
        </template>
      </PgMenu>
    </span>
  </li>
</template>

<style scoped>
.service-row { position: relative; list-style: none; min-width: 0; }
.service-row:hover, .service-row:has(:focus-visible), .service-row:has([aria-expanded="true"]) { background: var(--el-fill-color-light); }
.main { display: flex; align-items: flex-start; gap: 10px; width: 100%; height: 56px; padding: 9px 12px 0; border: 0; border-radius: 0; background: none; box-sizing: border-box; color: var(--el-text-color-primary); font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); text-align: left; cursor: pointer; }
.main:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.mark { flex: 0 0 16px; height: 20px; display: flex; align-items: center; justify-content: center; }
.text { flex: 1 1 auto; min-width: 0; display: flex; flex-direction: column; }
.name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 500; }
.sub { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.end { flex: none; margin-top: 1px; font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.is-green { color: var(--pg-success-text); }
.is-amber { color: var(--pg-warning-text); }
.is-red { color: var(--pg-danger-text); }
.is-accent { color: var(--pg-accent-text); }
.is-gray { color: var(--el-text-color-secondary); }
.chip { padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--pg-accent-wash); font-weight: 500; }

.acts { position: absolute; top: 16px; right: 8px; display: flex; align-items: center; gap: 4px; opacity: 0; pointer-events: none; transition: opacity var(--pg-dur-fast) var(--pg-ease); }
.keeps .acts { top: 14px; }
.acts :deep(.pg-iconbtn) { width: 24px; height: 24px; border-radius: var(--pg-radius-tag); }
.acts :deep(.pg-iconbtn:hover) { background: var(--el-fill-color); }
.service-row:hover .acts, .service-row:has(:focus-visible) .acts, .acts:focus-within, .acts:has([aria-expanded="true"]) { opacity: 1; pointer-events: auto; }
/* The word gives way to the buttons; the name and the line keep clear of them. */
.service-row:not(.phone):hover .end, .service-row:not(.phone):has(:focus-visible) .end, .service-row:not(.phone):has([aria-expanded="true"]) .end { visibility: hidden; }
.service-row:not(.phone):hover .main, .service-row:not(.phone):has(:focus-visible) .main { padding-right: 68px; }
.service-row.keeps:not(.phone):hover .main, .service-row.keeps:not(.phone):has(:focus-visible) .main { padding-right: 144px; }
.service-row:not(.phone):hover .end, .service-row:not(.phone):has(:focus-visible) .end { position: absolute; }

/* A phone's width (13, 50): rows of 64, 更多 always there and 44 to press. */
.phone .main { height: 64px; padding: 12px 52px 0 16px; }
.phone .mark { height: 22px; }
.phone .name { font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); }
.phone .end { margin-top: 2px; }
.phone .acts { top: 10px; right: 4px; opacity: 1; pointer-events: auto; }
.phone .acts :deep(.pg-iconbtn) { width: 44px; height: 44px; border-radius: var(--pg-radius-control); }

@media (hover: none) {
  .service-row:not(.phone) .acts { opacity: 1; pointer-events: auto; }
  .service-row:not(.phone) .end { visibility: hidden; position: absolute; }
  .service-row:not(.phone) .main { padding-right: 68px; }
  .service-row.keeps:not(.phone) .main { padding-right: 144px; }
}
@media (forced-colors: active) {
  .service-row:hover, .service-row:has(:focus-visible) { outline: 1px solid CanvasText; outline-offset: -1px; }
}
</style>
