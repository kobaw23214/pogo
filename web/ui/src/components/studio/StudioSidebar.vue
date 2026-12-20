<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { Bell, ChatSquare, ChatTyping, Document, Edit, FolderOpened, Lock, Model, Monitor, More, Package, PieChart, Plug, Setting, SignOut, Skill, User } from "@/components/icons/lineIcons";
import { onMounted, type Component } from "vue";
import { checkUsageLines, usageAlerts } from "@/agent/usageAlerts";
import { formatPercentOf } from "@/agent/usageSummary";
import Logo from "@/components/Logo.vue";
import { vToolbar } from "@/a11y/toolbar";
import MemberAvatar from "@/components/MemberAvatar.vue";
import AvatarDialog from "@/components/AvatarDialog.vue";
import NotificationSettings from "@/components/NotificationSettings.vue";
import { navigateStudio } from "@/api/platform";
import { superAssistantApi, superAssistantPath } from "@/api/superAssistant";
import AgentMentionIcon from "@/components/AgentMentionIcon.vue";
import { ElMessage } from "element-plus";
import { api, setToken } from "@/api/client";
import { USAGE_PATH, settingsPathForTab, visibleStudioNav, type StudioSection } from "@/agent/studioPresentation";
import { PgMenu, vTip, type PgMenuEntry } from "@/components/base";

/**
 * The Studio's navigation rail: the same chrome surface the workbench sidebar
 * uses (paper behind chrome, canvas behind content), so moving between the
 * conversation and the Studio never changes what the window frame looks like.
 * 208px on desktop; an overlay with a backdrop on narrow screens.
 *
 * Its rows are the same row (ui-details 36): 36 high, the current one on a
 * deeper fill at weight 500 — not the accent, which is for what is live. The
 * modules are named by nouns alone; see studioShell in the message tables.
 */
const props = withDefaults(
  defineProps<{
    section: StudioSection;
    /** Mobile overlay visibility, v-model:open. */
    open?: boolean;
    agentCount?: number;
    accountName?: string;
    /** Whether the users.json account system is on. Without it the account
     *  surfaces (账号与安全 / 设置) are not this deployment's to show. */
    passwordEnabled?: boolean;
    computerUse?: boolean;
    /** Whether the viewer holds the operator grant. An ordinary account
     *  does not see the workspace modules (models, MCP, plugins, accounts). */
    isAdmin?: boolean;
  }>(),
  { open: false, agentCount: 0, accountName: "", passwordEnabled: false, isAdmin: true },
);

const emit = defineEmits<{ "update:open": [boolean] }>();
const { t: tr, locale } = useI18n();

const SECTION_ICONS: Record<StudioSection, Component> = {
  agents: ChatTyping,
  rooms: ChatSquare,
  information: FolderOpened,
  models: Model,
  mcp: Plug,
  skills: Skill,
  plugins: Package,
  computers: Monitor,
  memory: Document,
  account: Lock,
  settings: Setting,
  me: User,
  usage: PieChart,
};

// A quota past the warning line (parity item 7) is the administrator's to
// hear about: the account row carries a dot, and the usage row the fullest
// window's figure. Asked once when the Studio opens; the usage page and the
// conversation page's nudges keep the same list current.
const usageAlert = computed(() => (props.isAdmin ? usageAlerts.value[0] : undefined));
onMounted(() => {
  if (props.isAdmin) void checkUsageLines();
});

const accountInitial = computed(() => {
  const n = (props.accountName ?? "").trim();
  return n ? n.charAt(0).toUpperCase() : "P";
});

// Avatars belong to accounts: a token-only deployment has none to set.
const hasAccount = computed(() => props.passwordEnabled && !!props.accountName);
const avatarOpen = ref(false);
// A token-only deployment has no account Settings route; keep its existing
// notification dialog. Both account roles use the shared Settings tab.
const notifyOpen = ref(false);

/** The account row's menu: first the account's own page ("My account":
 *  password, picture, language and skin — walk of 2026-11-15, item 40; where
 *  someone looking for "change my password" looks first), its avatar, its
 *  notifications in Settings (ui-details 42 — every account's own), and —
 *  last, behind a separator (ui-details 43) —
 *  the way out. */
const accountItems = computed<PgMenuEntry[]>(() => [
  ...(hasAccount.value ? [
    { key: "me", label: tr("myAccount.nav"), icon: User },
    { key: "avatar", label: tr("avatar.menu"), icon: Edit },
  ] : []),
  // Every account's own usage; an administrator's, everyone's (parity item 7).
  {
    key: "usage",
    label: tr("usage.nav"),
    icon: PieChart,
    ...(usageAlert.value ? { hint: formatPercentOf(usageAlert.value.percent, String(locale.value)) } : {}),
  },
  { key: "notify", label: tr("notify.settingsTitle"), icon: Bell },
  { separator: true as const },
  { key: "logout", label: tr("studioManagement.text508"), icon: SignOut },
]);

function onAccount(key: string) {
  if (key === "usage") go(USAGE_PATH);
  else if (key === "me") void navigateStudio("/manage/me");
  else if (key === "avatar") avatarOpen.value = true;
  else if (key === "notify") {
    if (props.passwordEnabled) go(settingsPathForTab("notify"));
    else notifyOpen.value = true;
  }
  else if (key === "logout") void logout();
}

async function logout() {
  // A ?token= still in the address bar would log straight back in on the
  // reload below; the query string goes before anything else does.
  if (location.search) history.replaceState(null, "", location.pathname);
  try {
    await api.logout();
  } catch {
    // The cookie is best-effort: the local token is cleared either way, and
    // the reload lands on the login gate.
  }
  setToken("");
  location.reload();
}

function go(path: string) {
  emit("update:open", false);
  navigateStudio(path);
}

// "我的助理" (docs/super-agent-design.md): the account's own assistant above
// all of its Agents, made on first use; its page is its one conversation.
const assistantOpening = ref(false);
async function openMyAssistant() {
  if (assistantOpening.value) return;
  assistantOpening.value = true;
  try {
    const { agent_id, session_id } = await superAssistantApi.ensure();
    go(superAssistantPath(agent_id, session_id));
  } catch (error) {
    ElMessage.error(tr("superAssistant.openFailed", { error: (error as Error).message }));
  } finally {
    assistantOpening.value = false;
  }
}
</script>

<template>
  <transition name="fade">
    <div v-if="open" class="rail-backdrop" aria-hidden="true" @click="emit('update:open', false)" />
  </transition>

  <!-- One area for F6 (ui-details 45); the navigation inside it is the landmark. -->
  <div class="rail" :class="{ open }" data-region="nav">
    <div class="brand">
      <Logo :size="24" class="brand-logo" />
      <strong>pogo</strong>
    </div>

    <!-- One stop, ↑ ↓ between the places (ui-details 45; a11y/toolbar.ts): ten
         places were ten Tab stops before anything on the page. Tab lands on
         the place the page is at. -->
    <nav class="rail-nav" :aria-label="tr('studioManagement.text504')" v-toolbar="'vertical'">
      <button
        v-tip.right="tr('superAssistant.hint')"
        type="button"
        class="rail-tab"
        data-testid="my-assistant"
        :disabled="assistantOpening"
        @click="openMyAssistant"
      >
        <span class="rail-ico" aria-hidden="true"><AgentMentionIcon /></span>
        <span class="rail-label">{{ tr('superAssistant.title') }}</span>
      </button>
      <div class="rail-sep" aria-hidden="true" />
      <button
        v-for="item in visibleStudioNav(passwordEnabled, isAdmin, computerUse)"
        :key="item.section"
        type="button"
        class="rail-tab"
        :class="{ active: section === item.section }"
        :aria-current="section === item.section ? 'page' : undefined"
        @click="go(item.path)"
      >
        <el-icon class="rail-ico" aria-hidden="true"><component :is="SECTION_ICONS[item.section]" /></el-icon>
        <span class="rail-label">{{ item.label }}</span>
        <span v-if="item.section === 'agents' && agentCount > 0" class="rail-count">{{ agentCount }}</span>
      </button>
    </nav>

    <div class="rail-foot">
      <PgMenu :items="accountItems" :label="tr('studioShell.accountMenu')" placement="top-start" :width="184" @select="onAccount">
        <template #trigger="{ props: bind }">
          <button v-bind="bind" type="button" class="account" data-testid="account-menu">
            <span class="account-initial" aria-hidden="true"><MemberAvatar v-if="hasAccount" :name="accountName" /><template v-else>{{ accountInitial }}</template></span>
            <span class="account-name">{{ accountName || tr('studioManagement.text506') }}</span>
            <span v-if="usageAlert" class="account-alert" data-testid="account-usage-alert"><span class="pg-sr-only">{{ tr('usage.accountAlert') }}</span></span>
            <More class="account-more" />
          </button>
        </template>
      </PgMenu>
    </div>
  </div>
  <AvatarDialog v-if="hasAccount" v-model="avatarOpen" :name="accountName" />
  <el-dialog v-if="!passwordEnabled" v-model="notifyOpen" :title="tr('notify.settingsTitle')" width="min(520px, calc(100vw - 32px))" append-to-body data-testid="notify-dialog">
    <NotificationSettings v-if="notifyOpen" bare />
  </el-dialog>
</template>

<style scoped>
.rail {
  width: 208px;
  flex: none;
  display: flex;
  flex-direction: column;
  /* Chrome sits one surface below the content canvas — the workbench's own
     arrangement, so no border has to carry the separation alone. */
  background: var(--el-bg-color-page);
  border-right: 1px solid var(--el-border-color-lighter);
  padding: 12px;
  position: sticky;
  top: 0;
  height: 100dvh;
  min-height: 0;
  z-index: 60;
  box-sizing: border-box;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}

.brand {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  height: 40px;
  padding: 0 8px;
  min-width: 0;
}
.brand-logo {
  flex: none;
  border-radius: var(--pg-radius-tag);
}
.brand strong {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-body);
  font-weight: 600;
}

/* Board 36: the rows start right under the brand's 40. */
.rail-nav {
  /* A short window scrolls the navigation, not the whole workspace. The
     brand and account controls stay reachable above and below it. */
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior-y: contain;
  display: flex;
  flex-direction: column;
}
.rail-tab {
  flex: none;
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  height: 36px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  cursor: pointer;
  text-align: left;
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
.rail-tab:hover {
  background: var(--pg-chrome-hover);
  transition-duration: 0s;
}
/* The current module: a deeper fill and a heavier weight. Selected is not
   live, so it is not the accent. */
.rail-tab.active {
  background: var(--pg-chrome-active);
  font-weight: 500;
}
.rail-tab:disabled {
  cursor: progress;
  opacity: 0.7;
}
/* The glyph is the row's own ink, selected or not (board 36); the fill and
   the weight say which row is current. */
.rail-ico {
  flex: none;
  display: inline-flex;
  font-size: 1rem;
}
.rail-sep {
  flex: none;
  height: 1px;
  margin: 8px;
  background: var(--el-border-color-lighter);
}
.rail-label {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.rail-count {
  flex: none;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 400;
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
}

.rail-foot {
  flex: 0 0 auto;
  margin-top: auto;
  display: flex;
  flex-direction: column;
}
/* PgMenu wraps its trigger; here the wrapper is the row. */
.rail-foot > :deep(.pg-menu-anchor) {
  display: flex;
  min-width: 0;
}
.account {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-width: 0;
  height: 44px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
.account:hover,
.account[aria-expanded="true"] {
  background: var(--pg-chrome-hover);
  transition-duration: 0s;
}
.account-initial {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  overflow: hidden;
  border-radius: 50%;
  background: var(--pg-chrome-active);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 600;
}
.account-name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.account-more {
  flex: none;
  width: 16px;
  height: 16px;
  fill: var(--el-text-color-secondary);
}
/* A quota past the warning line: the amber of something waiting. Its words
   are in the dot for a reader; the usage row of the menu has the figure. */
.account-alert {
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--el-color-warning);
}
@media (forced-colors: active) {
  .account-alert {
    forced-color-adjust: none;
    background: Highlight;
  }
}

.rail-backdrop {
  display: none;
}

@media (max-width: 860px) {
  .rail {
    position: fixed;
    left: 0;
    top: 0;
    bottom: 0;
    transform: translateX(-102%);
    visibility: hidden;
    transition:
      transform var(--pg-dur-slow) var(--pg-ease),
      visibility 0s linear var(--pg-dur-slow);
    box-shadow: none;
  }
  .rail.open {
    transform: translateX(0);
    visibility: visible;
    transition:
      transform var(--pg-dur-slow) var(--pg-ease),
      visibility 0s;
    box-shadow: var(--el-box-shadow-dark);
  }
  .rail-backdrop {
    display: block;
    position: fixed;
    inset: 0;
    z-index: 55;
    background: var(--el-mask-color);
  }
}

.fade-enter-active {
  transition: opacity var(--pg-dur-mid) var(--pg-ease);
}
.fade-leave-active {
  transition: opacity var(--pg-dur-fast) var(--pg-ease);
}
.fade-enter-from,
.fade-leave-to {
  opacity: 0;
}
</style>
