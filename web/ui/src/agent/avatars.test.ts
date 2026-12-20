import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { describe, expect, it, vi } from "vitest";

vi.mock("@/api/client", () => ({
  api: { avatars: vi.fn(async () => ({ avatars: { alice: 7 } })) },
  avatarURL: (name: string, version: number) => `/api/avatars/${encodeURIComponent(name)}?v=${version}`,
}));

import { avatarSrc, centreSquare, loadAvatars, noteAvatar } from "./avatars";
import MemberAvatar from "@/components/MemberAvatar.vue";

// The rendered face without SSR's fragment markers.
const face = async (name: string) =>
  (await renderToString(createSSRApp({ render: () => h(MemberAvatar, { name }) }))).replace(/<!--.*?-->/g, "");

describe("account avatars", () => {
  it("cuts the centre square of a picture", () => {
    expect(centreSquare(400, 300)).toEqual({ x: 50, y: 0, size: 300 });
    expect(centreSquare(300, 500)).toEqual({ x: 0, y: 100, size: 300 });
    expect(centreSquare(0, 10).size).toBe(0);
  });

  it("knows who has an avatar once loaded, and follows this account's own changes", async () => {
    await loadAvatars();
    expect(avatarSrc("alice")).toBe("/api/avatars/alice?v=7");
    expect(avatarSrc("bob")).toBeNull();
    noteAvatar("bob", 9);
    expect(avatarSrc("bob")).toBe("/api/avatars/bob?v=9");
    noteAvatar("bob", null);
    expect(avatarSrc("bob")).toBeNull();
  });

  it("draws the picture when there is one, else the first character of the name", async () => {
    await loadAvatars();
    expect(await face("alice")).toContain('src="/api/avatars/alice?v=7"');
    // No avatar: a Chinese name shows its first character, a Latin one its
    // first letter in capitals.
    expect(await face("张三")).toBe("张");
    expect(await face("test1")).toBe("T");
  });
});
