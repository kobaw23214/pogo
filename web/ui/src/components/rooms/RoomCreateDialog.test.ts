import { createSSRApp, defineComponent, h } from "vue";
import { renderToString, type SSRContext } from "vue/server-renderer";
import ElementPlus, { ID_INJECTION_KEY, ZINDEX_INJECTION_KEY } from "element-plus";
import { describe, expect, it, vi } from "vitest";

vi.mock("@/agent/avatars", () => ({ avatarSrc: () => null, loadAvatars: async () => {} }));
vi.mock("@/api/client", () => ({
  api: { authStatus: async () => ({ user: "alice" }), directoryUsers: async () => [], sessionAttachments: async () => [], createMyRoom: async () => ({}) },
}));

import { i18n, setLocale } from "@/i18n";
import RoomCreateDialog from "./RoomCreateDialog.vue";

setLocale("zh-CN");

// Element's dialog renders its body only once mounted in a browser: here a
// stand-in draws the header, body and footer slots in place.
const DialogStub = defineComponent({
  props: { modelValue: Boolean },
  setup(_, { slots }) {
    return () => h("div", { class: "dialog-stub" }, [slots.header?.(), slots.default?.(), slots.footer?.()]);
  },
});

async function render(props: Record<string, unknown> = {}): Promise<string> {
  const ctx: SSRContext = {};
  const app = createSSRApp({ render: () => h(RoomCreateDialog, { modelValue: true, ...props }) });
  app.provide(ID_INJECTION_KEY, { prefix: 1024, current: 0 });
  app.provide(ZINDEX_INJECTION_KEY, { current: 0 });
  app.use(ElementPlus).use(i18n);
  app.component("ElDialog", DialogStub);
  const html = await renderToString(app, ctx);
  return (html + Object.values(ctx.teleports ?? {}).join("")).replace(/<!--.*?-->/g, "");
}

describe("starting a group chat", () => {
  it("leads with what a group chat is, the room's face beside its name, the members picked and what the room is", async () => {
    const html = await render();
    expect(html).toContain("新建群聊");
    expect(html).toContain("拉同事进来一起聊，每个人都带着自己的 Agent。");
    // No name yet: the face says "群".
    expect(html).toMatch(/data-testid="room-create-face"[^>]*>群</);
    expect(html).toMatch(/data-testid="room-create-count"[^>]*>已选 0 人</);
    expect(html).toContain('data-testid="room-account-picker"');
    expect(html).toContain("加进来的人会带上自己的 Agent。");
    expect(html).toContain("写文件、执行命令每次都要发起人或群主确认。");
    expect(html).toContain('data-testid="room-create-submit"');
    // Not opened from a conversation: nothing to bring along.
    expect(html).not.toContain('data-testid="room-bring"');
  });

  it("offers to bring a conversation along when opened from one", async () => {
    const html = await render({ from: { sessionId: "s1", title: "周报" } });
    expect(html).toContain("从这段对话发起群聊");
    expect(html).toContain('data-testid="room-bring"');
  });
});
