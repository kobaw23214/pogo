import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { SUPER_ASSISTANT_NAME } from "@/agent/superAssistantName";
import type { PaletteItem } from "@/agent/commandPalette";
import AgentSidebar from "./AgentSidebar.vue";
import AgentShortcuts from "./AgentShortcuts.vue";

const source = vi.hoisted(() => ({ page: {} as Record<string, unknown> }));
vi.mock("@/agent/page/context", () => ({ useAgentPageContext: () => source.page }));
vi.mock("@/components/ThemePicker.vue", () => ({ default: defineComponent({ render: () => null }) }));
vi.mock("@/components/palette/CommandPalette.vue", () => ({
  default: defineComponent({
    props: ["sessions", "actions"],
    setup: props => () => h("div", {
      "data-testid": "palette-sessions",
      "data-sidebar-action": String(props.actions.items.some((item: PaletteItem) => item.id === "sidebar")),
    }, props.sessions.items.map((item: PaletteItem) => item.label).join(" | ")),
  }),
}));

beforeEach(() => setLocale("en"));

function page(title = SUPER_ASSISTANT_NAME) {
  const session = { path: "/s", id: "mine", title, messages: 1 };
  const state = {
    t: i18n.global.t, locale: ref("en"), currentLocale: ref("en"),
    studioAgentId: "super", studioAgent: ref({ name: SUPER_ASSISTANT_NAME, super_mine: true }),
    isStudio: true, managedChat: true, superAgent: ref(true), current: ref("mine"),
    sessions: ref([session]), sessionGroups: ref([{ key: "today", sessions: [session] }]),
    statusOf: () => "time", isBusy: () => false, groupLabel: () => "Today",
    roomsAvailable: ref(false), currentRoom: ref(null), creatingRoom: ref(false),
    studioEntryLoading: ref(false), collapsed: ref(false), phone: ref(false),
    sidebarEl: ref(null), sidebarFullEl: ref(null), sidebarView: ref("all"),
    waitingCount: ref(0), archivedCount: ref(0), menuOpenFor: ref(""), renamingId: ref(""),
    assistantLayout: ref(false), assistantModeAvailable: ref(false), personalAssistant: ref(true),
    sessionQuery: ref(""), sessionHits: ref<unknown[] | null>(null), roomHits: ref([]),
    sessionSearching: ref(false), sessionQueryTooLong: ref(false),
    hitProject: () => "", hiParts: (text: string) => [{ t: text, m: false }],
    canUse: () => false, unavailableTip: ref(""), activeSheet: ref(null),
    busy: ref(false), compacting: ref(false), exchanges: ref([]),
    sideQuestionAvailable: ref(false), sideQuestionEmpty: ref(true),
    codeReviewAvailable: ref(false), goalAvailable: ref(false),
  };
  source.page = state;
  return state;
}

async function render(component: object) {
  const app = createSSRApp({ render: () => h(component) }).use(i18n);
  const passthrough = defineComponent({ setup: (_props, { slots }) => () => slots.default?.() });
  for (const name of ["ElIcon", "ElDropdown", "ElDropdownMenu", "ElDropdownItem"]) app.component(name, passthrough);
  return renderToString(app);
}

describe("session titles on the account assistant's English page", () => {
  it.each(["MacIntel", "Win32"])("keeps keys out of the new conversation button and gives it no tip on %s", async platform => {
    vi.stubGlobal("navigator", { platform });
    try {
      const state = page();
      state.superAgent.value = false;
      const html = await render(AgentSidebar);
      const row = /<button[^>]*class="new-row"[\s\S]*?<\/button>/.exec(html)?.[0] ?? "";
      const text = row.replace(/<[^>]*>/g, "").trim();
      const label = i18n.global.t("agentView.sidebar.newSession");
      expect(text).toBe(label);
      expect(text).not.toMatch(/⌘|⇧|Ctrl/);
      expect(row).not.toContain("new-keys");
      expect(row).not.toMatch(/data-pg-tip=|data-tip=|\btitle=/);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("localises the sidebar row's visible and accessible text, and leaves the title out of its tip", async () => {
    page();
    const html = await render(AgentSidebar);
    const row = /<button class="srow-open"[\s\S]*?<\/button>/.exec(html)?.[0] ?? "";
    expect(row).toContain("My assistant");
    // The tip says what the row does not (stopped, resuming, who handed it
    // over, when): the title is on the row itself.
    expect(row).not.toMatch(/data-pg-tip="[^"]*My assistant/);
    expect(row).not.toContain(SUPER_ASSISTANT_NAME);
  });

  it("localises a sidebar search result without changing its stored title", async () => {
    const state = page();
    state.sessionQuery.value = "assistant";
    state.sessionHits.value = [{ ...state.sessions.value[0]!, score: 0 }];
    const html = await render(AgentSidebar);
    const row = /<button[^>]*class="hit-open"[\s\S]*?<\/button>/.exec(html)?.[0] ?? "";
    expect(row).toContain("My assistant");
    expect(row).not.toContain(SUPER_ASSISTANT_NAME);
    expect(state.sessions.value[0]!.title).toBe(SUPER_ASSISTANT_NAME);
  });

  it("keeps the original title in the rename field", async () => {
    const state = page();
    state.renamingId.value = "mine";
    expect(await render(AgentSidebar)).toContain('value="我的助理"');
  });

  it("passes the localised title to the command palette and keeps an edited title", async () => {
    page();
    expect(await render(AgentShortcuts)).toContain(">My assistant</div>");
    page("My weekly notes");
    expect(await render(AgentShortcuts)).toContain(">My weekly notes</div>");
  });

  it("hides the session sidebar action on the personal assistant page", async () => {
    const state = page();
    expect(await render(AgentShortcuts)).toContain('data-sidebar-action="false"');
    state.personalAssistant.value = false;
    expect(await render(AgentShortcuts)).toContain('data-sidebar-action="true"');
  });
});
