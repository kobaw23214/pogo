import { createSSRApp, defineComponent, h } from "vue";
import { renderToString, type SSRContext } from "vue/server-renderer";
import ElementPlus, { ID_INJECTION_KEY, ZINDEX_INJECTION_KEY } from "element-plus";
import { describe, expect, it, vi } from "vitest";

vi.mock("@/agent/avatars", () => ({ avatarSrc: () => null, loadAvatars: async () => {} }));

import { i18n, setLocale } from "@/i18n";
import type { RoomRole, RoomView } from "@/api/types";
import RoomMembersDialog from "./RoomMembersDialog.vue";

setLocale("zh-CN");

const room = (my_role: RoomRole): RoomView => ({
  id: "r1", session_id: "s1", agent_id: "ag_a", agent_name: "alice的Agent", title: "周报", visibility: "private", created_by: "alice", created_at: 1,
  members: [{ username: "alice", role: "owner", added_at: 1 }, { username: "bob", role: "member", added_at: 2 }],
  my_role, participation: "mention",
  agents: [
    { agent_id: "ag_a", name: "alice的Agent", session_id: "s1", first: true, member: "alice" },
    { agent_id: "ag_b", name: "bob的Agent", session_id: "s2", member: "bob" },
  ],
});

// Element's dialog renders its body only once mounted in a browser: here a
// stand-in draws the header, body and footer slots in place.
const DialogStub = defineComponent({
  props: { modelValue: Boolean },
  setup(_, { slots }) {
    return () => h("div", { class: "dialog-stub" }, [slots.header?.(), slots.default?.(), slots.footer?.()]);
  },
});

async function render(view: RoomView, me: string): Promise<string> {
  const ctx: SSRContext = {};
  const app = createSSRApp({ render: () => h(RoomMembersDialog, { modelValue: true, room: view, me, present: ["alice"], usage: null, pageAgent: "ag_a" }) });
  app.provide(ID_INJECTION_KEY, { prefix: 1024, current: 0 });
  app.provide(ZINDEX_INJECTION_KEY, { current: 0 });
  app.use(ElementPlus).use(i18n);
  app.component("ElDialog", DialogStub);
  const html = await renderToString(app, ctx);
  return html + Object.values(ctx.teleports ?? {}).join("");
}

describe("room members dialog", () => {
  it("gives the owner the members with their faces, a list to add people from, and dissolving", async () => {
    const html = await render(room("owner"), "alice");
    expect(html).toContain('data-testid="room-members-dialog"');
    expect(html).toContain('data-testid="room-member-alice"');
    expect(html).toContain('data-testid="room-member-bob"');
    expect(html).toContain('data-testid="room-account-picker"');
    expect(html).toContain('data-testid="room-dissolve-open"');
    expect(html).toContain("解散群聊");
    expect(html).not.toContain('data-testid="room-leave-open"');
    // No read-only role is offered any more.
    expect(html).not.toContain("观察者");
  });

  it("lets a member leave, and tells them only the owner adds people", async () => {
    const html = await render(room("member"), "bob");
    expect(html).toContain('data-testid="room-leave-open"');
    expect(html).not.toContain('data-testid="room-dissolve-open"');
    expect(html).not.toContain('data-testid="room-account-picker"');
    expect(html).toContain("只有群主可以添加成员");
  });
});
