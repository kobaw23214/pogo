import { afterEach, describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import type { Exchange } from "@/agent/exchanges";

vi.mock("@/api/client", () => ({ api: {}, sessionExportMarkdownURL: () => "" }));
import { useShare } from "./useShare";

const turn = (text: string, thinking = "") => ({ id: `t-${text}`, text, thinking, calls: [], sources: [] });
const exchange = (): Exchange => {
  const answer = turn("答案在这里。", "先想一想");
  return { id: "u1", user: { id: "u1", text: "问题是什么？" }, turns: [turn("我先看看。", "看文件"), answer], answer, finished: true } as unknown as Exchange;
};
const share = () => useShare({ current: ref("s1"), showFlash: vi.fn(), t: (key: string) => key, canUse: () => true, unsupported: vi.fn() } as never);

afterEach(() => vi.unstubAllGlobals());

describe("copying an exchange", () => {
  it("copies the whole document from the button, and the reply alone for ⌘⇧C", async () => {
    const writeText = vi.fn(async (_text: string) => {});
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const { copyExchange, copiedExchange } = share();

    expect(await copyExchange(exchange())).toBe(true);
    expect(writeText.mock.calls[0][0]).toMatch(/^## Q\n\n问题是什么？[\s\S]*先想一想[\s\S]*答案在这里。/);

    expect(await copyExchange(exchange(), { answerOnly: true })).toBe(true);
    expect(writeText.mock.calls[1][0]).toBe("答案在这里。");
    expect(copiedExchange.value).toBe("u1");
  });

  it("says so when the clipboard refuses", async () => {
    vi.stubGlobal("navigator", { clipboard: { writeText: async () => { throw new Error("denied"); } } });
    expect(await share().copyExchange(exchange(), { answerOnly: true })).toBe(false);
  });
});
