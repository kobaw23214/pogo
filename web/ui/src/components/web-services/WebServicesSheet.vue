<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, provide, ref, shallowRef, watch } from "vue";
import { usePhoneLayout } from "@/agent/phoneLayout";
import type { WebServiceRecord } from "@/api/webServices";
import type { UnitVersion, WebUnit } from "@/api/webUnits";
import ServiceList from "./ServiceList.vue";
import SitePage from "./SitePage.vue";
import UnitPage from "./UnitPage.vue";
import { toast } from "@/components/base";
import { CopyVersionDialog, DeleteDialog, ExportDialog, ImportDialog, KeptDialog, MoreTimeDialog, NewServiceDialog, RenameDialog, fetchDialogs } from "./lazy";
import { askAgentKey } from "./panelKey";
import type { ServiceItem } from "./model";
import { provideServiceDialogs } from "./useServiceActions";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * The Web services sheet of the right panel (ui-details 49 to 53): the list,
 * or one service's page in its place, and the dialogs either can open.
 */
/** `draft`: what to put into the conversation's input box, unsent (ui-details 59). */
const emit = defineEmits<{ close: []; draft: [text: string] }>();
provide(askAgentKey, text => emit("draft", text));
const panel = useWebServicesPanelState();
const { say } = useServiceWords();
const phone = usePhoneLayout();
const root = ref<HTMLElement | null>(null), list = ref<InstanceType<typeof ServiceList> | null>(null);

const item = computed<ServiceItem | undefined>(() => {
  const place = panel.place.value;
  return place.kind === "list" ? undefined : panel.itemOf(`${place.kind}:${place.id}`);
});
// A page whose service is not in the list (any more) has nothing to show.
watch([item, panel.place, panel.unitsLoaded], ([now, place]) => {
  if (now || place.kind === "list") return;
  if (place.kind === "site" || panel.unitsLoaded.value) panel.go({ kind: "list" });
});

// ── the dialogs ─────────────────────────────────────────────────────────────
const creating = ref(false);
const importing = shallowRef<{ file?: File; unit?: WebUnit } | null>(null);
const exporting = shallowRef<{ unit: WebUnit; version?: number } | null>(null);
const renaming = shallowRef<ServiceItem | null>(null);
const extending = shallowRef<WebServiceRecord | null>(null);
const removing = shallowRef<ServiceItem | null>(null);
const kept = shallowRef<{ unit: WebUnit; warnings: { text: string; about: string }[] } | null>(null);
const copying = shallowRef<{ item: ServiceItem; version: UnitVersion } | null>(null);
/** They are fetched when one is first asked for, and there from then on. */
const fetched = ref(false);
async function ask(open: () => void) {
  if (!fetched.value) {
    try { await fetchDialogs(); } catch { toast(say("part.failedBody"), { tone: "error" }); return; }
    fetched.value = true;
  }
  open();
}
const dialogs = {
  create: () => ask(() => { creating.value = true; }),
  importPackage: (file?: File, unit?: WebUnit) => ask(() => { importing.value = { file, unit }; }),
  exportUnit: (unit: WebUnit, version?: number) => ask(() => { exporting.value = { unit, version }; }),
  rename: (target: ServiceItem) => ask(() => { renaming.value = target; }),
  moreTime: (record: WebServiceRecord) => ask(() => { extending.value = record; }),
  remove: (target: ServiceItem) => ask(() => { removing.value = target; }),
  kept: (unit: WebUnit, warnings: { text: string; about: string }[]) => ask(() => { kept.value = { unit, warnings }; }),
  copyVersion: (target: ServiceItem, version: UnitVersion) => ask(() => { copying.value = { item: target, version }; }),
};
provideServiceDialogs(dialogs);
// What a dialog is about can go while it is open.
watch(() => [...panel.items.value, ...panel.detachedItems.value].map(other => other.key), keys => {
  if (renaming.value && !keys.includes(renaming.value.key)) renaming.value = null;
  if (removing.value && !keys.includes(removing.value.key)) removing.value = null;
  if (exporting.value && !keys.includes(`unit:${exporting.value.unit.id}`)) exporting.value = null;
  if (extending.value && !keys.includes(`site:${extending.value.service_id}`)) extending.value = null;
  if (copying.value && !keys.includes(copying.value.item.key)) copying.value = null;
});

// ── focus, going in and coming back ─────────────────────────────────────────
// The list and a page take turns: the control that was pressed leaves with its
// view and focus would fall to the page's body. It goes to what came instead:
// the page's way back, or the row it was entered from.
let gone = false, timer: ReturnType<typeof setTimeout> | undefined;
onBeforeUnmount(() => { gone = true; clearTimeout(timer); });
function settle(find: () => boolean, tries = 20) {
  if (typeof document === "undefined") return;
  clearTimeout(timer);
  const tick = (left: number) => {
    if (gone || !root.value) return;
    const active = document.activeElement as HTMLElement | null;
    const lost = !active || active === document.body || !active.isConnected || root.value.contains(active) && !active.getClientRects().length;
    if (!lost || find() || left <= 0) return;
    timer = setTimeout(() => tick(left - 1), 60);
  };
  void nextTick(() => tick(tries));
}
watch(() => panel.place.value, (now, before) => {
  if (!root.value || typeof document === "undefined") return;
  const held = root.value.contains(document.activeElement);
  if (now.kind === before.kind && (now.kind === "list" || before.kind !== "list" && now.id === before.id)) return;
  if (!held) return;
  if (now.kind !== "list") settle(() => { const back = root.value?.querySelector<HTMLElement>(".page-back"); back?.focus(); return !!back; });
  else if (before.kind !== "list") settle(() => list.value?.focusItem(`${before.kind}:${before.id}`) ?? false);
}, { flush: "pre" });
/** Esc in a page goes back one step, as its way back does, unless a field or a layer in it has a use for Esc. */
function onEsc(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || panel.place.value.kind === "list") return;
  if ((event.target as HTMLElement | null)?.closest("input, textarea, select, [contenteditable=true], .cm-editor, [role=menu], [role=dialog], [role=listbox], .el-popper")) return;
  const back = root.value?.querySelector<HTMLElement>(".crumb-back, .page-back");
  if (!back) return;
  event.preventDefault();
  back.click();
}
</script>

<template>
  <section ref="root" class="web-services" data-testid="web-services-panel" :aria-label="say('title')" @keydown.esc="onEsc">
    <ServiceList v-show="!item" ref="list" :phone="phone" @close="emit('close')" />
    <UnitPage v-if="item?.kind === 'unit'" :key="item.key" :item="item" :phone="phone" @close="emit('close')" />
    <SitePage v-else-if="item?.kind === 'site'" :key="item.key" :item="item" :phone="phone" @close="emit('close')" />

    <template v-if="fetched">
      <NewServiceDialog v-model="creating" />
      <ImportDialog :request="importing" @close="importing = null" />
      <ExportDialog :request="exporting" @close="exporting = null" />
      <RenameDialog :item="renaming" @close="renaming = null" />
      <MoreTimeDialog :record="extending" @close="extending = null" />
      <DeleteDialog :item="removing" @close="removing = null" @export="target => { removing = null; if (target.unit) exporting = { unit: target.unit }; }" />
      <KeptDialog :kept="kept" @close="kept = null" />
      <CopyVersionDialog :request="copying" @close="copying = null" />
    </template>
  </section>
</template>

<style scoped>
.web-services { display: flex; flex-direction: column; height: 100%; min-height: 0; min-width: 0; overflow: hidden; background: var(--el-bg-color); }
.web-services > :deep(*) { flex: 1 1 auto; min-height: 0; }
</style>
