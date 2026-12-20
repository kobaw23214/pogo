<script setup lang="ts">
import { useI18n } from "vue-i18n";
const { t: tr } = useI18n();
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue';
import { Icon } from '@iconify/vue/offline';
import AgentAvatar, { AVATAR_ICONS } from '@/components/AgentAvatar.vue';
import { AGENT_ICON_COLUMNS, isAgentIcon } from '@/components/agentIcons';
import { customUIIcons, hiddenUIBuiltins, refreshUIIcons, uiIconName } from '@/agent/uiIcons';
import type { UIIconModule } from '@/api/uiIcons';
import { STARTER_ICONS_NOT_FOR_OPENERS, starterIconFor, starterIconNames } from '@/components/starterIcons';

// color: for an Agent's icons, the Agent's colour, so each tile shows the icon as the Agent will wear it.
const props = withDefaults(defineProps<{ modelValue: string; label: string; module?: UIIconModule; allowNone?: boolean; disabled?: boolean; color?: string }>(), {module: 'starters', allowNone: true, color: '#5965e8'});
const agents = computed(() => props.module === 'agents');
// An Agent's thirty icons: six to a row, as agentIcons.ts lists them, in a panel wide enough for their names in every language (and never wider than the window).
const columns = computed(() => (agents.value ? AGENT_ICON_COLUMNS : 6));
const panelWidth = computed(() => (agents.value ? 'min(384px, calc(100vw - 24px))' : 300));
// Kept 12px off the window's edges (Popper's default is 0: on a phone the panel lay on the right edge).
const popperOptions = { strategy: 'fixed' as const, modifiers: [{ name: 'preventOverflow', options: { padding: 12 } }] };
// An Agent's panel spends 8px a side rather than 12 on its frame: about 1.3px more for each name under a tile.
const popperStyle = computed(() => ({ '--el-bg-color-overlay': 'var(--el-bg-color)', ...(agents.value ? { padding: '8px' } : {}) }));
const emit = defineEmits<{ 'update:modelValue': [value: string] }>();
const root = ref<HTMLElement | null>(null);
const trigger = ref<HTMLButtonElement | null>(null);
const open = ref(false);
const active = ref(0);
const options = computed(() => {
  const hidden = hiddenUIBuiltins(props.module);
  // An opening suggestion is not offered the marks that only say "AI" (starterIcons.ts).
  const builtin = props.module === 'agents' ? [...AVATAR_ICONS] : props.module === 'starters' ? starterIconNames.filter(name => !STARTER_ICONS_NOT_FOR_OPENERS.includes(name)) : starterIconNames;
  const values = [...(props.allowNone ? [''] : []), ...builtin.filter(name => !hidden.includes(name)), ...customUIIcons(props.module).map(i => i.id)];
  if (props.modelValue && !values.includes(props.modelValue)) values.push(props.modelValue);
  return values;
});
const id = `starter-icons-${useId()}`;
const labels: Record<string, string> = {
  get search() { return tr('studioManagement.text309'); }, get filter() { return tr('studioManagement.text310'); }, get eye() { return tr('studioManagement.text311'); }, get target() { return tr('studioManagement.text312'); }, get scan() { return tr('studioManagement.text313'); }, get fingerprint() { return tr('studioManagement.text314'); },
  get compare() { return tr('studioManagement.text315'); }, get graph() { return tr('studioManagement.text316'); }, get trend() { return tr('studioManagement.text317'); }, get clock() { return tr('studioManagement.text318'); }, get list() { return tr('studioManagement.text319'); }, get table() { return tr('studioManagement.text320'); },
  get tag() { return tr('studioManagement.text156'); }, get flag() { return tr('studioManagement.text321'); }, get code() { return tr('studioManagement.text322'); }, get terminal() { return tr('studioManagement.text323'); }, get bug() { return tr('studioManagement.text324'); }, get shield() { return tr('studioManagement.text325'); },
  get lock() { return tr('studioManagement.text326'); }, get key() { return tr('studioManagement.text327'); }, get mask() { return tr('studioManagement.text328'); }, get file() { return tr('studioManagement.text329'); }, get folder() { return tr('studioManagement.text330'); }, get archive() { return tr('studioManagement.text331'); },
  get box() { return tr('studioManagement.text332'); }, get book() { return tr('studioManagement.text333'); }, get layers() { return tr('studioManagement.text334'); }, get database() { return tr('studioManagement.text335'); }, get 'hard-drive'() { return tr('studioManagement.text336'); }, get cpu() { return tr('studioManagement.text337'); },
  get robot() { return tr('studioManagement.text338'); }, get network() { return tr('studioManagement.text339'); }, get share() { return tr('studioManagement.text340'); }, get link() { return tr('studioManagement.text341'); }, get globe() { return tr('studioManagement.text342'); }, get cloud() { return tr('studioManagement.text343'); },
  get mail() { return tr('studioManagement.text344'); }, get message() { return tr('studioManagement.text345'); }, get bell() { return tr('studioManagement.text346'); }, get user() { return tr('studioManagement.text347'); }, get users() { return tr('studioManagement.text348'); }, get puzzle() { return tr('studioManagement.text349'); },
  get wand() { return tr('studioManagement.text350'); }, get spark() { return tr('studioManagement.text351'); }, get bolt() { return tr('studioManagement.text352'); }, get fire() { return tr('studioManagement.text353'); }, get warn() { return tr('studioManagement.text354'); }, get refresh() { return tr('studioManagement.text355'); },
  get history() { return tr('studioManagement.text356'); }, get download() { return tr('studioManagement.text357'); },
};
function iconLabel(name: string) {
  // An Agent's own marks have names of their own (agentEditor.appearance.icons), in every language.
  if (agents.value && isAgentIcon(name)) return tr(`agentEditor.appearance.icons.${name}`);
  return uiIconName(name) || labels[name] || ({pen: tr('studioManagement.text358'), compass: tr('studioManagement.text359'), chart: tr('studioManagement.text316')} as Record<string,string>)[name] || (name ? tr('studioManagement.text360') : tr('studioManagement.text361'));
}
const selectedLabel = computed(() => iconLabel(props.modelValue));
watch(options, () => { active.value = Math.min(active.value, options.value.length - 1); });
function focusActive() {
  void nextTick(() => root.value?.querySelector<HTMLButtonElement>(`[data-icon-index="${active.value}"]`)?.focus());
}
function show() {
  if (props.disabled) return;
  void refreshUIIcons();
  active.value = Math.max(0, options.value.indexOf(props.modelValue));
  open.value = true;
  focusActive();
}
function close(restoreFocus = false) {
  open.value = false;
  if (restoreFocus) trigger.value?.focus();
}
function choose(value: string) { emit('update:modelValue', value); close(true); }
// Element Plus closes the panel by itself on Tab (its focus trap) and hands focus back to the button.
// Without hearing of it the panel stayed open here, and ↓ could not open it again. This listens for the
// panel having left, not for update:visible: a listener on that would make Element Plus treat the popover
// as its own to open, and its key handler would then take Enter away from the button.
function onHidden() { open.value = false; }
function onKey(event: KeyboardEvent) {
  const move: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -columns.value, ArrowDown: columns.value };
  if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); close(true); return; }
  if (event.key === 'Home' || event.key === 'End' || event.key in move) {
    event.preventDefault();
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? options.value.length - 1 : active.value + (move[event.key] ?? 0);
    // Up from the first row and down from the last stay put, as a grid does; left and right stop at the ends.
    if ((event.key === 'ArrowUp' || event.key === 'ArrowDown') && (next < 0 || next >= options.value.length)) return;
    active.value = Math.max(0, Math.min(options.value.length - 1, next));
    focusActive();
  }
}
function outside(event: PointerEvent) { if (!root.value?.contains(event.target as Node)) close(); }
function focusOut(event: FocusEvent) {
  if (event.relatedTarget && !root.value?.contains(event.relatedTarget as Node)) close();
}
onMounted(() => { void refreshUIIcons(); document.addEventListener('pointerdown', outside); });
onBeforeUnmount(() => document.removeEventListener('pointerdown', outside));
</script>

<template>
  <span ref="root" class="starter-icon-picker" @focusout="focusOut">
    <!-- role="dialog": Element Plus then gives the button aria-haspopup, aria-expanded and aria-controls itself
         (as a tooltip it struck the button's own and described it by the whole panel, every name in a row). -->
    <el-popover :visible="open" :teleported="false" :persistent="false" role="dialog" :aria-label="tr('studioManagement.text362', { value0: label })"
      :popper-options="popperOptions" :popper-style="popperStyle" :width="panelWidth" placement="bottom-start" @after-leave="onHidden">
      <template #reference>
        <button ref="trigger" type="button" class="starter-icon-trigger" :aria-label="label"
          :disabled="disabled" @click="open ? close() : show()"
          @keydown.down.prevent="show" @keydown.up.prevent="show" @keydown.esc.stop.prevent="close()">
          <AgentAvatar v-if="module === 'agents' && modelValue" :icon="modelValue" :color="color" :size="22" />
          <Icon v-else-if="starterIconFor(modelValue)" aria-hidden="true" :icon="starterIconFor(modelValue)!" />
          <span v-else class="empty-icon" aria-hidden="true">∅</span>
          <span>{{ selectedLabel }}</span><span aria-hidden="true" class="chevron">⌄</span>
        </button>
      </template>
      <div :id="id" class="starter-icon-popup" @keydown="onKey">
        <!-- No name of its own: the panel around it is named, and in Chinese the two names were the same words. -->
        <div class="starter-icon-grid" :class="{ agents }">
          <button v-for="(name, i) in options" :key="name" type="button" class="starter-icon-tile"
            :class="{ selected: name === modelValue }" :data-icon-index="i" :tabindex="i === active ? 0 : -1"
            :aria-label="name ? tr('studioManagement.text364', { value0: iconLabel(name) }) : tr('studioManagement.text365')" :aria-pressed="name === modelValue"
            @focus="active = i" @click="choose(name)">
            <AgentAvatar v-if="module === 'agents' && name" :icon="name" :color="color" :size="24" />
            <Icon v-else-if="name && starterIconFor(name)" aria-hidden="true" :icon="starterIconFor(name)!" />
            <span v-else class="empty-icon" aria-hidden="true">∅</span>
            <span class="icon-caption">{{ iconLabel(name) }}</span>
          </button>
        </div>
      </div>
    </el-popover>
  </span>
</template>

<style scoped>
.starter-icon-picker { display: block; width: 100%; }
.starter-icon-trigger { display: flex; align-items: center; gap: 6px; width: 100%; height: 34px; padding: 0 9px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-tag); color: var(--el-text-color-regular); background: var(--el-bg-color); font: inherit; font-size: 0.75rem; cursor: pointer; }
.starter-icon-trigger:hover { border-color: var(--el-border-color-hover); }
.starter-icon-trigger svg { width: 18px; height: 18px; flex: none; }
.chevron { margin-left: auto; color: var(--el-text-color-secondary); }
.starter-icon-popup { max-height: min(330px, 60dvh); overflow: auto; overscroll-behavior: contain; }
.starter-icon-grid { display: grid; grid-template-columns: repeat(6, minmax(0, 1fr)); gap: 4px; }
/* A <button> otherwise keeps the browser's side padding and typeface, and the name under the icon loses room to both. */
.starter-icon-tile { min-width: 0; min-height: 44px; padding: 0; font: inherit; border: 1px solid transparent; border-radius: var(--pg-radius-tag); background: transparent; color: var(--el-text-color-regular); display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 3px; cursor: pointer; }
.starter-icon-tile:hover, .starter-icon-tile:focus-visible { background: var(--el-fill-color-light); outline-offset: -2px; }
.starter-icon-tile.selected { color: var(--pg-accent-text); border-color: var(--el-color-primary); background: var(--el-color-primary-light-9); }
.starter-icon-tile svg { width: 20px; height: 20px; }
.icon-caption { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-note); line-height: 1.2; }
.empty-icon { font-size: 1.125rem; line-height: 1.25rem; }
</style>
