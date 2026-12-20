import { describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { SessionInfo } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { sessionRows } from "@/agent/assistantMode";
import AssistantWorkbench from "./AssistantWorkbench.vue";

vi.mock("@/agent/assistantStatus", async () => {
  const { ref } = await import("vue");
  return { useAssistantStatus: () => ({
    router: ref("router-1"), items: ref([]), history: ref([]), historyPending: ref(false),
    loading: ref(false), failed: ref(false), refresh: async () => {}, setRouter: () => {}, wantArchive: () => {}, fetchArchived: async () => {},
  }) };
});

setLocale("zh-CN");

const room = { id: "rm1", members: 3, my_role: "owner", workspace: "", participation: "mention" } as SessionInfo["room"];
const sessions: SessionInfo[] = [
  { path: "a", id: "s1", title: "整理周报", messages: 4, updated: 3 },
  { path: "b", id: "g1", title: "试用群", messages: 2, updated: 5, room },
  { path: "c", id: "router-1", title: "助理", messages: 9, updated: 9, assistant: { role: "router" } },
];

describe("group conversations in the assistant window", () => {
  it("keeps a session's room on its row", () => {
    const rows = sessionRows(sessions, [], () => false, "router-1");
    expect(rows.map((r) => [r.id, !!r.room])).toEqual([["g1", true], ["s1", false]]);
  });

  it("lists group chats apart from the Agent's sessions, with the 群 tag and the member count", async () => {
    // Both are going on, so the list shows them as it opens.
    const html = await renderToString(createSSRApp({ render: () => h(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions, busyIds: { s1: true, g1: true } }) }).use(i18n));
    const [plain, rooms] = html.split('data-testid="assistant-rooms"');
    expect(plain).toContain('data-session-id="s1"');
    expect(plain).not.toContain('data-session-id="g1"');
    expect(rooms).toContain('data-session-id="g1"');
    expect(rooms).toContain(">群<");
    // How many are in it: with the rest of what is known of the row, in its tip.
    expect(rooms).toMatch(/data-pg-tip="[^"]*3 人"/);
    expect(html).toContain("群聊");
  });

  it("keeps a quiet group chat behind \"All\", like a quiet session", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(AssistantWorkbench, { agentId: "agent-1", enabled: true, sessions }) }).use(i18n));
    expect(html).not.toContain('data-testid="assistant-rooms"');
    expect(html).toContain('data-testid="assistant-sessions-none-active"');
  });
});
