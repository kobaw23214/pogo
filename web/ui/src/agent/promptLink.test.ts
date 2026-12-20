import { describe, expect, it } from "vitest";
import { MAX_PROMPT_LINK, promptLink, requestedPrompt, withPrompt, withoutParam, withoutPrompt } from "./promptLink";

describe("a link's words for the box", () => {
  it("are the prompt parameter, with line ends made plain and invisible characters dropped", () => {
    expect(requestedPrompt("")).toBeNull();
    expect(requestedPrompt("?c=s1")).toBeNull();
    expect(requestedPrompt("?prompt=%20%20")).toBeNull();
    expect(requestedPrompt("?prompt=" + encodeURIComponent(" 写周报\r\n第二行\u0007\u202e "))).toBe("写周报\n第二行");
    expect(requestedPrompt("?prompt=" + encodeURIComponent("删\u200b除\u2066文件\u2069\ufeff"))).toBe("删除文件");
    expect(requestedPrompt("?prompt=" + encodeURIComponent("👨\u200d👩\u200d👧"))).toBe("👨\u200d👩\u200d👧");
    expect(requestedPrompt("?prompt=a%09b")).toBe("a\tb");
    expect([...requestedPrompt("?prompt=" + encodeURIComponent("字".repeat(MAX_PROMPT_LINK + 5)))!].length).toBe(MAX_PROMPT_LINK);
  });

  it("leave the address, which keeps the rest", () => {
    expect(withoutPrompt("http://pogo.test/a/ag_1?c=s1&prompt=hi#end")).toBe("/a/ag_1?c=s1#end");
    expect(withoutPrompt("/a/ag_1?prompt=hi")).toBe("/a/ag_1");
    expect(withoutParam("http://pogo.test/a/ag_s?prompt=x&c=s1", "prompt")).toBe("/a/ag_s?c=s1");
  });

  it("are written into a link to the Agent's page, in a conversation when one is named", () => {
    expect(promptLink("ag_1", "写一份周报 & 发给我")).toBe("/a/ag_1?prompt=%E5%86%99%E4%B8%80%E4%BB%BD%E5%91%A8%E6%8A%A5+%26+%E5%8F%91%E7%BB%99%E6%88%91");
    const link = promptLink("ag 1", "hi", "s1");
    expect(link.startsWith("/a/ag%201?")).toBe(true);
    expect(requestedPrompt(link.slice(link.indexOf("?")))).toBe("hi");
    expect(new URLSearchParams(link.slice(link.indexOf("?"))).get("c")).toBe("s1");
  });

  it("go after the person's draft, never in its place", () => {
    expect(withPrompt("", "hi")).toEqual({ text: "hi", appended: false });
    expect(withPrompt("  \n", "hi")).toEqual({ text: "hi", appended: false });
    expect(withPrompt("我的草稿\n\n", "hi")).toEqual({ text: "我的草稿\n\nhi", appended: true });
  });
});
