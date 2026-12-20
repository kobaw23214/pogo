import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import ElementPlus from "element-plus";
import { describe, expect, it } from "vitest";
import { i18n, setLocale } from "@/i18n";
import RoomsPanel from "./RoomsPanel.vue";

setLocale("zh-CN");

describe("group chat module", () => {
  it("opens on the person's own rooms, with the public ones a tab away", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(RoomsPanel, { agents: [] }) }).use(ElementPlus).use(i18n));
    // The page's two parts are the base tabs: one tab stop, the arrows move between them.
    expect(html).toMatch(/role="tablist"[^>]*aria-label="群聊"/);
    expect(html).toMatch(/id="rooms-tab-mine"[^>]*aria-selected="true"[^>]*aria-controls="rooms-panel-mine"[^>]*tabindex="0"/);
    expect(html).toMatch(/id="rooms-tab-discover"[^>]*aria-selected="false"[^>]*aria-controls="rooms-panel-discover"[^>]*tabindex="-1"/);
    expect(html).toContain("我的群聊");
    expect(html).toContain("发现");
    // Both pages are in the document; the one not chosen is hidden.
    expect(html).toMatch(/id="rooms-panel-mine"[^>]*aria-labelledby="rooms-tab-mine"/);
    expect(html).toMatch(/id="rooms-panel-discover"[^>]*style="display:none;?"/);
    // Starting a room is the page header's action (ManageView), as on the
    // Agents page; the panel itself carries only its tabs and pages.
    expect(html).not.toContain("pg-btn--solid");
  });
});
