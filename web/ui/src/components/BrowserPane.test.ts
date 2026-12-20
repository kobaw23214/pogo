import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
vi.mock("@/api/client", () => ({ api: { browserState: vi.fn() } }));
vi.mock("./NativeBrowserPane.vue", () => ({ default: { render: () => null } }));
vi.mock("./BrowserBookmarks.vue", () => ({ default: { render: () => null } }));
import { i18n, setLocale } from "@/i18n";
import { roomShared } from "@/agent/roomAccess";
import BrowserPane from "./BrowserPane.vue";

// Without a conversation the pane does not connect: what is drawn is the
// panel's own frame, which is where the line goes.
async function render() {
  const app = createSSRApp({ render: () => h(BrowserPane, { title: "浏览器", sessionId: null }) });
  app.use(i18n);
  return renderToString(app);
}

describe("the browser panel of a group conversation", () => {
  beforeEach(() => { setLocale("zh-CN"); });
  afterEach(() => { roomShared.value = false; setLocale("zh-CN"); });

  it("says the members share the browser, sign-ins included", async () => {
    roomShared.value = true;
    const html = await render();
    expect(html).toContain('data-testid="browser-room-shared"');
    expect(html).toContain('role="note"');
    expect(html).toContain("群里的人共用这个浏览器，登录状态也共用：你在这里登录的账号，其他成员也能用。");
    setLocale("en");
    expect(await render()).toContain("Everyone in this group shares this browser, sign-ins included");
  });

  it("says nothing of the kind in a conversation of one's own", async () => {
    const html = await render();
    expect(html).not.toContain("browser-room-shared");
    expect(html).toContain('data-testid="browser-connect"');
  });
});
