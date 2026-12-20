<script setup lang="ts" generic="T extends string">
import { computed } from "vue";
import { ChevronLeft, Close, More, OpenExternal } from "@/components/icons/lineIcons";
import { PgIconButton, PgMenu } from "@/components/base";
import PanelPills, { type PanelPill } from "@/components/PanelPills.vue";
import type { ServiceItem } from "./model";
import { useServiceActions } from "./useServiceActions";
import { useServiceWords } from "./useServiceWords";

/**
 * The two rows at the top of a service's page (ui-details 25, 51): its name
 * and what it is written in, with 打开, 更多 and the way out; and its tabs,
 * which a deeper view (a version, a file) replaces with its own way back.
 */
const props = defineProps<{ item: ServiceItem; phone: boolean; tabs: readonly { value: T; label: string; dot?: boolean }[]; id: string; crumbs?: readonly string[] }>();
const emit = defineEmits<{ close: []; back: []; up: [] }>();
const tab = defineModel<T>({ required: true });
const { say, language } = useServiceWords();
const actions = useServiceActions();
const menu = computed(() => actions.menu(props.item, "page"));
const pills = computed<PanelPill<T>[]>(() => props.tabs.map(({ value, label }) => ({ value, label })));
const marked = computed(() => props.tabs.find(entry => entry.dot)?.value ?? "");
</script>

<template>
  <header class="page-head" :class="{ phone }">
    <div class="first">
      <PgIconButton class="page-back" :size="28" :icon-size="phone ? 18 : 16" :label="say('back')" data-testid="web-service-back" @click="emit('back')"><ChevronLeft /></PgIconButton>
      <!-- A phone puts what it is written in under its name (66); wider, a tag beside it (51). -->
      <span class="title"><h2 class="name">{{ item.name }}</h2><span class="kind">{{ language(item) }}</span></span>
      <span class="gap" />
      <PgIconButton v-if="!item.shared" :size="28" :icon-size="phone ? 18 : 16" :label="say('action.openNamed', { name: item.name })" :tip="say('action.open')" :disabled="!actions.canOpen(item)" data-testid="web-service-page-open" @click="actions.open(item)"><OpenExternal /></PgIconButton>
      <PgMenu v-if="!item.shared" :items="menu" :label="say('moreNamed', { name: item.name })" :sheet="item.name" :cancel-label="say('cancel')" placement="bottom-end" @select="actions.choose(item, $event)">
        <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" :size="28" :icon-size="phone ? 18 : 16" :label="say('moreNamed', { name: item.name })" :tip="say('more')" :disabled="!menu.length" data-testid="web-service-page-more"><More /></PgIconButton></template>
      </PgMenu>
      <PgIconButton v-if="!phone" :size="28" :label="say('close')" @click="emit('close')"><Close /></PgIconButton>
    </div>
    <div v-if="crumbs?.length" class="second crumbs">
      <PgIconButton class="crumb-back" :size="28" :label="say('backTo', { name: crumbs[crumbs.length - 2] ?? '' })" data-testid="web-service-up" @click="emit('up')"><ChevronLeft /></PgIconButton>
      <template v-for="(crumb, index) in crumbs" :key="index">
        <span v-if="index" class="sep" aria-hidden="true">/</span>
        <span class="crumb" :class="{ last: index === crumbs.length - 1 }" :aria-current="index === crumbs.length - 1 ? 'page' : undefined">{{ crumb }}</span>
      </template>
      <span class="gap" />
      <slot name="tools" />
    </div>
    <div v-else class="second" :data-marked="marked || undefined">
      <PanelPills :id="id" v-model="tab" :pills="pills" :label="say('tabs')" class="pills" :class="marked ? `marks-${marked}` : ''" />
    </div>
  </header>
</template>

<style scoped>
.page-head { flex: none; min-width: 0; }
.first { display: flex; align-items: center; gap: 4px; height: 44px; padding: 0 8px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.first :deep(.pg-iconbtn:not(:hover, .is-active, :disabled)) { color: var(--el-text-color-secondary); }
.first :deep(.page-back:not(:hover)) { color: var(--el-text-color-regular); }
.name { min-width: 0; margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; color: var(--el-text-color-primary); }
.title { display: flex; align-items: center; gap: 0; min-width: 0; }
.kind { flex: none; margin-left: 4px; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; white-space: nowrap; }
.gap { flex: 1 1 auto; }
.second { display: flex; align-items: center; gap: 4px; height: 40px; padding: 0 8px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); min-width: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.pills { overflow-x: auto; scrollbar-width: none; }
.pills::-webkit-scrollbar { display: none; }
/* Something waits under 版本: a dot after the word. */
.marks-versions :deep([data-testid$="-tab-versions"])::after { content: ""; width: 6px; height: 6px; border-radius: 50%; background: var(--el-color-primary); }
.crumbs :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-regular); }
.crumbs { font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); }
.crumb { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); }
.crumb.last { color: var(--el-text-color-primary); font-weight: 500; }
.sep { flex: none; color: var(--el-text-color-placeholder); }
.phone .first { height: 52px; padding: 0 4px; gap: 0; }
.phone .first :deep(.pg-iconbtn) { width: 44px; height: 44px; }
.phone .name { max-width: 100%; font-size: var(--pg-font-body); line-height: 1.5rem; }
.phone .title { flex: 1 1 auto; flex-direction: column; align-items: flex-start; padding-left: 4px; }
.phone .title + .gap { display: none; }
.phone .kind { max-width: 100%; margin: 0; padding: 0; overflow: hidden; background: none; color: var(--el-text-color-secondary); font-weight: 400; text-overflow: ellipsis; }
.phone .second { height: 48px; }
.phone .pills :deep(.pill) { height: 44px; }
.phone .crumbs :deep(.pg-iconbtn) { width: 44px; height: 44px; }
</style>
