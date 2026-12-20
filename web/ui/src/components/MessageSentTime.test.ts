import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { createI18n } from "vue-i18n";
import MessageSentTime from "./MessageSentTime.vue";

const draw = (props: Record<string, unknown>) => {
  const app = createSSRApp({ render: () => h(MessageSentTime, props) });
  app.use(createI18n({ legacy: false, locale: "zh-CN", messages: { "zh-CN": {} }, missingWarn: false, fallbackWarn: false }));
  return renderToString(app);
};
const noon = new Date(2026, 11, 3, 12, 0).getTime();

describe("a message's send time", () => {
  it("is drawn above the message", async () => {
    const markup = await draw({ ts: noon });
    expect(markup).toContain('class="message-sent-time"');
    expect(markup).toContain("12:00");
  });

  // A group conversation draws one time per run of messages (agent/roomTimes.ts).
  it("stays in the page for a screen reader when it is kept quiet, and is not drawn", async () => {
    const markup = await draw({ ts: noon, quiet: true });
    expect(markup).not.toContain("message-sent-time\"");
    expect(markup).toContain('class="pg-sr-only"');
    expect(markup).toContain(`datetime="${new Date(noon).toISOString()}"`);
    expect(markup).toContain("12:00");
  });

  it("draws nothing without a time", async () => {
    expect(await draw({})).toBe("<!---->");
    expect(await draw({ quiet: true })).toBe("<!---->");
  });
});
