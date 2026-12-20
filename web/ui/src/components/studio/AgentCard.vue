<script setup lang="ts">
import { computed, useId } from "vue";
import { useI18n } from "vue-i18n";
import { Delete, Document, Edit, Link, More as MoreIcon } from "@/components/icons/lineIcons";
import AgentAvatar from "@/components/AgentAvatar.vue";
import { PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import type { PlatformAgent } from "@/agent/platformTypes";
import { agentCardParts } from "@/agent/agentCardLine";
import { studioPath } from "@/agent/studioContext";
import { navigateStudio } from "@/api/platform";

/**
 * One Agent on "My Agents" (ui-details 30): who it is, what it does, when it
 * was last used. Choosing between Agents needs no more; models, skills and
 * MCP are on the edit page.
 *
 *   [◇] Code walkthrough                                   ⋯
 *   Explains code: the overall idea, the key logic, the risks.
 *
 *   3 sessions · last used today 18:05
 *
 * The whole card is the way in: a published Agent opens a session, a draft
 * opens its editor. "Last used …" is a way of its own, straight back to that
 * conversation, in session mode (walk of 2026-11-15, item 2). "More" (edit, publish and embed, memory, delete) shows on
 * hover and keyboard focus, and is a real menu: arrows, Esc, focus returns.
 * In the list view the same three things sit on one row.
 */
const props = withDefaults(
  defineProps<{
    agent: PlatformAgent;
    canManage: boolean;
    layout?: "grid" | "list";
  }>(),
  { layout: "grid" },
);

const emit = defineEmits<{
  open: [agent: PlatformAgent];
  edit: [agent: PlatformAgent];
  publish: [agent: PlatformAgent];
  remove: [agent: PlatformAgent];
}>();
const { t } = useI18n();

const draft = computed(() => props.agent.status === "draft");
const description = computed(() => props.agent.description || (props.canManage ? props.agent.instructions : ""));
const line = computed(() => agentCardParts(props.agent));
const lastHref = computed(() => (line.value.lastId ? studioPath(props.agent.id, line.value.lastId, { managedChat: true }) : ""));
const lineId = `agent-card-line-${useId()}`;
const moreLabel = computed(() => t("studioManagement.text005", { value0: props.agent.name }));

const menu = computed<PgMenuEntry[]>(() => {
  const items: PgMenuEntry[] = [];
  if (props.canManage) items.push({ key: "edit", label: t("studioManagement.text006"), icon: Edit });
  if (!draft.value) items.push({ key: "publish", label: t("studioManagement.text007"), icon: Link });
  items.push({ key: "memory", label: t("memoryPanel.manageAction"), icon: Document });
  if (props.canManage) items.push({ separator: true }, { key: "remove", label: t("studioManagement.text008"), icon: Delete, danger: true });
  return items;
});

function open() {
  if (draft.value) emit("edit", props.agent);
  else emit("open", props.agent);
}

function openLast(event: MouseEvent) {
  // A new tab or window, the browser's own way: the link is a real one.
  if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  event.preventDefault();
  void navigateStudio(lastHref.value);
}

function choose(key: string) {
  if (key === "edit") emit("edit", props.agent);
  else if (key === "publish") emit("publish", props.agent);
  else if (key === "remove") emit("remove", props.agent);
  else if (key === "memory") void navigateStudio(`/manage/memory?agent=${encodeURIComponent(props.agent.id)}`);
}
</script>

<template>
  <article class="card" :class="[layout, { draft }]" :data-agent-id="agent.id">
    <div class="card-head">
      <AgentAvatar :icon="agent.icon" :color="agent.color" :size="40" :radius="8" :glyph="20" />
      <!-- Named by what is written on it, the Agent's name (ui-details 45);
           what the line under it says is read after it. -->
      <button type="button" class="card-name" :aria-describedby="lineId" @click="open">{{ agent.name }}</button>
      <span v-if="draft" class="card-draft">{{ t("agentCard.draft") }}</span>
    </div>
    <p class="card-desc" :class="{ muted: !description }">{{ description || t("studioManagement.text009") }}</p>
    <p :id="lineId" class="card-line">
      <template v-if="lastHref">{{ line.lead }} · <a class="card-last" :href="lastHref" data-testid="agent-card-last" @click="openLast">{{ line.last }}</a></template>
      <template v-else>{{ line.last ? `${line.lead} · ${line.last}` : line.lead }}</template>
    </p>
    <div class="card-menu">
      <PgMenu :items="menu" placement="bottom-end" :label="moreLabel" @select="choose">
        <template #trigger="{ props: trigger, open: menuOpen }">
          <PgIconButton v-bind="trigger" class="card-more" :class="{ shown: menuOpen }" :size="28" :label="moreLabel"><MoreIcon /></PgIconButton>
        </template>
      </PgMenu>
    </div>
  </article>
</template>

<style scoped>
.card {
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 164px;
  padding: 16px;
  /* Board 30: the edge at rest, and the deeper one a pointed-at card takes —
     the step between the skin's dark and darker lines, which the ramp has no
     name for. */
  --card-edge-hover: color-mix(in srgb, var(--el-border-color-dark), var(--el-border-color-darker));
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  transition: border-color var(--pg-dur-fast) var(--pg-ease), box-shadow var(--pg-dur-fast) var(--pg-ease);
}
.card:hover, .card:focus-within { border-color: var(--card-edge-hover); box-shadow: var(--el-box-shadow-light); }

.card-head { display: flex; align-items: center; gap: 12px; min-width: 0; padding-right: 36px; }
.card-name {
  min-width: 0;
  overflow: hidden;
  padding: 0;
  border: 0;
  background: none;
  color: inherit;
  font: inherit;
  font-size: var(--pg-font-body);
  line-height: 1.5rem;
  font-weight: 600;
  text-align: left;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
}
/* The name is the card's one way in; this stretches it over the whole card. */
.card-name::after { content: ""; position: absolute; inset: 0; border-radius: inherit; }
.card-name:focus-visible { outline: 0; }
.card:has(.card-name:focus-visible) { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.card-draft {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-weight: 500;
}
/* Top right, above the stretched link, and only when the card is pointed at or reached. */
.card-menu { position: absolute; top: 22px; right: 14px; z-index: 1; }
/* Drawn as a filled tile while the card is pointed at, so it reads as a button
   before the pointer reaches it; its own hover is one step deeper. */
.card-more { opacity: 0; background: var(--el-fill-color-light); transition: opacity var(--pg-dur-fast) var(--pg-ease), background-color var(--pg-dur-fast) var(--pg-ease); }
.card-more:hover, .card-more.shown { background: var(--el-fill-color); }
.card:hover .card-more, .card:focus-within .card-more, .card-more.shown { opacity: 1; }
@media (hover: none) { .card-more { opacity: 1; } }

.card-desc {
  display: -webkit-box;
  /* Two lines' room whether it has one or two, so the last line sits where
     the board puts it: 12 under the description, not on the card's floor. */
  min-height: calc(var(--pg-line-ui) * 2);
  margin: 12px 0 0;
  overflow: hidden;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
}
.card-desc.muted { color: var(--el-text-color-secondary); }
.card-line { margin: 12px 0 0; overflow: hidden; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-overflow: ellipsis; white-space: nowrap; }
/* Above the card's stretched link, like the menu: its own way in. */
.card-last { position: relative; z-index: 1; color: inherit; text-decoration: underline; text-decoration-color: transparent; text-underline-offset: 2px; transition: color var(--pg-dur-fast) var(--pg-ease), text-decoration-color var(--pg-dur-fast) var(--pg-ease); }
.card-last:hover { color: var(--el-text-color-primary); text-decoration-color: currentColor; }

/* The list view: the same things on one row, "more" at its end. */
.card.list { flex-direction: row; align-items: center; gap: 20px; min-height: 0; padding: 12px 16px; }
.card.list .card-head { flex: 0 1 30%; padding-right: 0; }
.card.list .card-desc { flex: 1; min-height: 0; margin: 0; -webkit-line-clamp: 1; }
.card.list .card-line { flex: none; margin: 0; padding: 0; }
.card.list .card-menu { position: relative; top: auto; right: auto; }
@media (max-width: 720px) {
  .card.list { flex-wrap: wrap; gap: 8px; }
  .card.list .card-head { flex-basis: calc(100% - 44px); }
  .card.list .card-desc, .card.list .card-line { flex-basis: 100%; }
  .card.list .card-menu { position: absolute; top: 12px; right: 12px; }
}
</style>
