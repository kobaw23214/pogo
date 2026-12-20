import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { SUPPORTED_LOCALES } from "@/i18n/locales";
import { emptyLive, type AgentEvent, type Recap } from "@/api/types";
import { useAgentStream } from "@/agent/useAgentStream";

const seen = vi.fn(async (_sid: string) => ({ ok: true }));
vi.mock("@/api/client", async (original) => {
  const actual = await original<typeof import("@/api/client")>();
  return { ...actual, api: { ...actual.api, recapSeen: (sid: string) => seen(sid) } };
});
const { default: ReturnRecap } = await import("./ReturnRecap.vue");

const line: Recap = { text: "看了工作区：5 个目录、23 个文件，入口在 src/main.py；没有改动。", message_id: "m4", ended_at: 1 };
const render = (props: Record<string, unknown>) => renderToString(createSSRApp({ render: () => h(ReturnRecap, { sessionId: "s1", busy: false, recap: null, ...props }) }).use(i18n));

beforeEach(() => { setLocale("zh-CN"); seen.mockClear(); });

// Parity 1.6, the page half: what a conversation did while nobody was
// watching, one line above the composer, once.
describe("the line about what happened while you were away", () => {
  it("is one line above the composer, and is said read as soon as it is shown", async () => {
    const html = await render({ recap: line });
    expect(html).toContain('data-testid="return-recap"');
    expect(html).toContain('role="status"');
    // A real space between the label and the line, kept by the compiler.
    expect(html).toMatch(/你不在时<\/span> 看了工作区：5 个目录/);
    expect(html).toContain('aria-label="关闭这行回顾"');
    expect(seen).toHaveBeenCalledWith("s1");
  });

  it("is not there without a line, or while a run is going", async () => {
    expect(await render({ recap: null })).not.toContain("return-recap");
    expect(await render({ recap: { text: "" } })).not.toContain("return-recap");
    expect(await render({ recap: line, busy: true })).not.toContain("return-recap");
    expect(seen).not.toHaveBeenCalled();
  });

  it("is said in every language", async () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      const html = await render({ recap: line });
      expect(html, locale).toContain('data-testid="return-recap"');
      expect(html, locale).not.toContain("returnRecap.");
    }
  });

  it("comes with the snapshot and the recap event, and goes when read or when a run starts", () => {
    const stream = useAgentStream();
    const snapshot = (recap?: Recap): AgentEvent => ({ type: "snapshot", seq: 1, ts: 1, snapshot: {
      seq: 1, messages: [], results: {}, live: emptyLive(), run: { active: false }, policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0,
      ...(recap ? { recap } : {}),
    } });
    stream.apply(snapshot(line));
    expect(stream.recap.value?.text).toBe(line.text);
    stream.apply({ type: "recap", seq: 2, ts: 2 });
    expect(stream.recap.value).toBeNull();
    stream.apply({ type: "recap", seq: 3, ts: 3, recap: line });
    expect(stream.recap.value?.message_id).toBe("m4");
    stream.apply({ type: "run_start", seq: 4, ts: 4, run_id: "r2" });
    expect(stream.recap.value).toBeNull();
    stream.apply(snapshot());
    expect(stream.recap.value).toBeNull();
    stream.disconnect();
  });
});
