<script setup lang="ts">
import { computed, defineAsyncComponent, h, onBeforeUnmount, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import { ElConfigProvider, ElMessage } from "element-plus";
import { LOCALE_LABELS, onLocaleLoadFailure } from "@/i18n";
import { elementLocale } from "@/i18n/elementLocale";
import { parseStudioRoute, workbenchRedirect } from "@/agent/studioRoutes";
import { confirmStudioNavigation } from "@/agent/studioNavigation";
import { clearUIIcons, refreshUIIcons } from "@/agent/uiIcons";
import { useSignedIn } from "@/agent/useSignedIn";
import StudioEntryPage from "@/components/studio/StudioEntryPage.vue";
const AgentView = defineAsyncComponent({
  loader: () => import("@/views/AgentView.vue"),
  loadingComponent: () => h(StudioEntryPage, { kind: "chat" }),
  delay: 0,
});
const WorkflowView = defineAsyncComponent({
  loader: () => import("@/views/WorkflowView.vue"),
  loadingComponent: () => h("div", { class: "workflow-entry-loading", "aria-busy": "true", role: "status" }, t("common.loading")),
  delay: 0,
});
const ShareView = defineAsyncComponent({
  loader: () => import("@/views/ShareView.vue"),
  loadingComponent: () => h(StudioEntryPage, { kind: "share" }),
  delay: 0,
});
// Counts requests waiting across assistants in the tab title.
const AssistantAttention = defineAsyncComponent(() => import("@/components/assistant/AssistantAttention.vue"));
const StudioShell = defineAsyncComponent({
  loader: () => import("@/views/StudioShell.vue"),
  loadingComponent: () => h(StudioEntryPage, {
    kind: studioChat.value ? "chat" : "management",
    section: studioSection.value,
    agentId: studioChat.value?.agentId,
    managedChat: studioChat.value?.managedChat,
    embedded: studioChat.value?.embedded,
  }),
  delay: 0,
});
const pathname = ref(location.pathname);
const search = ref(location.search);
// Agent-less workbench addresses are closed on the client too (the server
// hands the app shell to any path): a stray path would otherwise still mount
// the workbench and its no-Agent conversations. The query — the ?token=
// spelling above all — rides along to the home route.
function leaveWorkbenchPath() {
  const to = workbenchRedirect(pathname.value);
  if (!to) return;
  history.replaceState(null, "", to + search.value);
  pathname.value = to;
}
leaveWorkbenchPath();
const updatePath = async (event: Event) => {
  if (event.type === "popstate" && !(await confirmStudioNavigation())) {
    history.pushState(null, "", `${pathname.value}${search.value}`);
    return;
  }
  pathname.value = location.pathname;
  search.value = location.search;
  leaveWorkbenchPath();
};
window.addEventListener("popstate", updatePath);
window.addEventListener("pogo:studio-navigation", updatePath);
onBeforeUnmount(() => {
  window.removeEventListener("popstate", updatePath);
  window.removeEventListener("pogo:studio-navigation", updatePath);
});
const studioRoute = computed(() => parseStudioRoute(pathname.value, search.value));
const studioChat = computed(() => studioRoute.value?.kind === "chat" ? studioRoute.value : null);
const studioSection = computed(() => studioRoute.value?.kind === "manage" ? studioRoute.value.section : "agents");
const settingsTab = computed(() => new URLSearchParams(search.value).get("tab") ?? undefined);
const memoryAgentId = computed(() => studioSection.value === "memory" ? new URLSearchParams(search.value).get("agent") || undefined : undefined);
// Published and managed views never inherit each other's mounted UI state.
// Management pages only: published and embedded chats are other people's
// surfaces, and assistant mode lives in the managed chat.
const attentionSurface = computed(() => studioRoute.value?.kind === "manage" || studioChat.value?.managedChat === true);
const studioViewKey = computed(() => studioChat.value
  ? `${studioChat.value.agentId}:${studioChat.value.managedChat}:${studioChat.value.embedded}`
  : "management");

// Element Plus's own built-in copy (dialog buttons, popconfirm, ...) follows
// the app locale; our own strings go through vue-i18n message files.
const { locale, t } = useI18n();
// A language is fetched when it is chosen. When that fails the page stays as
// it was, so the message is in the language the reader still sees.
onLocaleLoadFailure(failed => { ElMessage.error(t("language.loadFailed", { language: LOCALE_LABELS[failed] })); });
// Those strings arrive with the language pack (see i18n/elementLocale.ts).
const elLocale = computed(() => elementLocale(locale.value));

// /share/{id} is the public page: the server serves it without a token (it is
// not under /api), and routing it to its own view keeps every gate — token,
// login, workspace bootstrap — out of an anonymous visitor's way. The check
// is pathname-only, alongside the Studio's local history navigation.
const isSharePage = computed(() => pathname.value.startsWith("/share/"));
// Anonymous shares lazily resolve only the immutable icon IDs they render.
// Authenticated surfaces refresh the library without keeping it in storage.
// What only a signed-in page may ask for — the icon library here, what waits
// on the user below — starts once the server has taken this page's sign-in
// (agent/useSignedIn.ts). A visitor on the landing page asks for neither:
// both would only be refused.
const signedIn = useSignedIn(() => refreshIcons());
const refreshIcons = () => { if (!isSharePage.value && signedIn.value) void refreshUIIcons(); };
const authChanged = (event: Event) => { clearUIIcons(); if ((event as CustomEvent<{authenticated?:boolean}>).detail?.authenticated !== false) refreshIcons(); };
onMounted(() => { refreshIcons(); window.addEventListener('focus', refreshIcons); window.addEventListener('pogo:auth-changed', authChanged); window.addEventListener('pagehide', clearUIIcons); });
onBeforeUnmount(() => { window.removeEventListener('focus', refreshIcons); window.removeEventListener('pogo:auth-changed', authChanged); window.removeEventListener('pagehide', clearUIIcons); clearUIIcons(); });

</script>

<template>
  <el-config-provider :locale="elLocale">
    <AssistantAttention v-if="attentionSurface && signedIn" />
    <WorkflowView
      v-if="studioRoute?.kind === 'workflows'"
      :key="pathname + ':' + studioRoute.embedded"
      :agent-id="studioRoute.agentId"
      :workflow-id="studioRoute.workflowId"
      :embedded="studioRoute.embedded"
    />
    <StudioShell
      v-else-if="studioRoute"
      :key="studioViewKey"
      :agent-id="studioChat?.agentId"
      :managed-chat="studioChat?.managedChat ?? (studioRoute.kind === 'invalid' && studioRoute.management)"
      :embedded="studioChat?.embedded"
      :section="studioSection"
      :settings-tab="settingsTab"
      :memory-agent-id="memoryAgentId"
      :invalid-route="studioRoute.kind === 'invalid'"
    />
    <ShareView v-else-if="isSharePage" :key="pathname" />
    <AgentView v-else />
  </el-config-provider>
</template>
