import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import ElementPlus from "element-plus";
import { describe, expect, it } from "vitest";
import { i18n, setLocale } from "@/i18n";
import type { RoomRole, RoomView, RoomVisibility } from "@/api/types";
import RoomBar from "./RoomBar.vue";

setLocale("zh-CN");

const room = (my_role: RoomRole, visibility: RoomVisibility = "private", extra: Partial<RoomView> = {}): RoomView => ({
  id: "r1", session_id: "s1", agent_id: "a1", agent_name: "团队助手", title: "周报", visibility, created_by: "alice", created_at: 1,
  members: [{ username: "alice", role: "owner", added_at: 1 }, { username: "bob", role: "member", added_at: 2 }, { username: "carol", role: "viewer", added_at: 3 }],
  my_role, participation: "mention", ...extra,
});

const renderRoom = (view: RoomView, me: string) =>
  renderToString(createSSRApp({ render: () => h(RoomBar, { room: view, me, present: ["alice"], busy: false }) }).use(ElementPlus).use(i18n));
const render = (my_role: RoomRole, me: string) => renderRoom(room(my_role), me);

describe("room bar", () => {
  it("shows who is in the room, and nothing of a read-only role", async () => {
    // There are no viewers any more: an old record saying "viewer" reads as a
    // member's room.
    const html = await render("viewer", "carol");
    expect(html).not.toContain("room-viewer-tag");
    expect(html).toContain("3 名成员");
    expect(html).toContain('data-testid="room-members-open"');
  });

  it("marks a public room for everyone in it", async () => {
    const html = await renderRoom(room("member", "public"), "bob");
    expect(html).toContain('data-testid="room-public-tag"');
    expect(html).toContain("公开");
    expect(await render("member", "bob")).not.toContain("room-public-tag");
  });

  it("counts the accounts waiting to join, for the owner", async () => {
    const waiting = { requests: [{ username: "dave", note: "想跟进", at: 1 }, { username: "erin", at: 2 }] };
    const html = await renderRoom(room("owner", "public", waiting), "alice");
    expect(html).toMatch(/data-testid="room-requests-count"[^>]*>2</);
    // The server tells only the owner; a stale list in a member's view is not shown either.
    expect(await renderRoom(room("member", "public", waiting), "bob")).not.toContain("room-requests-count");
  });
});
