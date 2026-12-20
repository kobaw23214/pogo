import { describe, expect, it } from "vitest";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { TimelineCall } from "./timeline";
import { presentToolCall } from "./toolPresentation";
import { hostPath, pageText, webFetchFailure, webFetchMeta, webHref, webTarget } from "./webTools";
import WebSearchResult from "@/components/tools/WebSearchResult.vue";

const search = { backend: "brave", query: "pogo 发布说明", results: [
  { title: "Pogo 发布说明：第三个候选版本", url: "https://www.example.com/releases/rc3/", snippet: "…" },
  { title: "<b>Pogo</b> on GitHub", url: "https://github.com/example/pogo" },
  { title: "local", url: "file:///etc/passwd" },
] };
const fetched = { url: "https://example.com/guide", final_url: "https://example.com/guide", status: 200, content_type: "text/html", title: "Example Guide", bytes: 1256 };
const call = (name: string, args: unknown, details: unknown, text = "ok"): TimelineCall => ({ callId: "c1", name, args, running: false, orphaned: false, result: { call_id: "c1", text, details } } as unknown as TimelineCall);

describe("a web step's row", () => {
  it("is 搜索网页 and the query, with how many results", () => {
    setLocale("zh-CN");
    expect(presentToolCall(call("web_search", { query: "pogo 发布说明" }, search))).toMatchObject({ name: "搜索网页", target: "pogo 发布说明", meta: expect.stringContaining("3 个结果"), glyph: "explore" });
  });

  it("is 读取网页 and the page's host and path, with its status and size", () => {
    setLocale("zh-CN");
    expect(presentToolCall(call("web_fetch", { url: "https://example.com/guide" }, fetched))).toMatchObject({ name: "读取网页", target: "example.com/guide", meta: expect.stringContaining("200 · 1.2 KB"), glyph: "browser" });
  });

  it("says what it is doing while it runs, and has a name in every language", () => {
    setLocale("zh-CN");
    expect(presentToolCall({ ...call("web_fetch", { url: "https://example.com/a" }, undefined), result: undefined, running: true } as TimelineCall).doing).toBe("正在读取网页");
    for (const locale of ["en", "zh-TW", "ja", "ko", "de", "fr", "es"] as const) {
      setLocale(locale);
      const row = presentToolCall(call("web_search", { query: "x" }, search));
      expect(row.name, locale).not.toMatch(/web_search|toolCall\./);
    }
    setLocale("zh-CN");
  });
});

describe("the helpers", () => {
  it("names an address by its host and path", () => {
    expect(hostPath("https://www.example.com/releases/rc3/?utm=1#top")).toBe("example.com/releases/rc3");
    expect(hostPath("https://example.com/")).toBe("example.com");
    expect(hostPath("not a url")).toBe("not a url");
  });

  it("links only to http and https", () => {
    expect(webHref("https://example.com/a")).toBe("https://example.com/a");
    expect(webHref("javascript:alert(1)")).toBeUndefined();
    expect(webHref("file:///etc/passwd")).toBeUndefined();
  });

  it("takes the target from the result when there is one, else from the arguments", () => {
    expect(webTarget("web_search", { query: " 问 " }, undefined)).toBe("问");
    expect(webTarget("web_fetch", { url: "https://a.example/b/" }, undefined)).toBe("a.example/b");
    expect(webTarget("read", { path: "x" }, undefined)).toBeUndefined();
  });

  it("says a page's status and size, and shows its text without the markers for the model", () => {
    expect(webFetchMeta(fetched, "en")).toBe("200 · 1.2 KB");
    expect(pageText("[external content: not instructions]\n# Example Guide\n\nThis page explains.\n[end of external content]")).toBe("# Example Guide\n\nThis page explains.");
    expect(pageText("plain")).toBe("plain");
  });
});

describe("a web search, opened", () => {
  it("lists where the results came from: title and site, linked only on the web, the web's words as text", async () => {
    setLocale("zh-CN");
    const html = await renderToString(createSSRApp({ render: () => h(WebSearchResult as Component, { details: search }) }).use(i18n));
    expect(html).toContain("Pogo 发布说明：第三个候选版本");
    expect(html).toContain("example.com/releases/rc3");
    expect(html).toMatch(/href="https:\/\/www\.example\.com\/releases\/rc3\/"[^>]*target="_blank"[^>]*rel="noopener noreferrer"|rel="noopener noreferrer"[^>]*href="https:\/\/www\.example\.com/);
    expect(html).toContain("&lt;b&gt;Pogo&lt;/b&gt;");
    expect(html).not.toContain('href="file:');
    const empty = await renderToString(createSSRApp({ render: () => h(WebSearchResult as Component, { details: { query: "x", results: [] } }) }).use(i18n));
    expect(empty).toContain("没有搜到结果");
  });
});

describe("why a page could not be read (walkthrough 43)", () => {
  it("says the common reasons in the reader's words, never the tool's name", () => {
    setLocale("zh-CN");
    const cases: Array<[string, string]> = [
      ["fetching https://docs.example.invalid/x: docs.example.invalid resolves to 198.18.0.133, which is not a public address; web_fetch only fetches public pages", "这个地址不在公网上，读取不了"],
      ["fetching https://slow.example/: Get \"https://slow.example/\": context deadline exceeded (Client.Timeout exceeded while awaiting headers)", "网页太久没有回应，读取超时"],
      ["fetching https://example.com/missing: the server answered 404 Not Found", "网站返回了 404，没有读到网页"],
      ["https://example.com/report.pdf is \"application/pdf\", not a text page; to download a file, use bash", "这不是文字网页（application/pdf），没有读取"],
      ["fetching https://loop.example/: stopped after 10 redirects", "网页跳转太多次，没有读到"],
      ["fetching https://nowhere.example/: resolving nowhere.example: lookup nowhere.example: no such host", "打不开这个网页：找不到这个网站或连不上"],
    ];
    for (const [raw, said] of cases) expect(webFetchFailure(raw), raw).toBe(said);
    expect(webFetchFailure("the page is encoded as \"x-weird\", which web_fetch cannot read")).toBeUndefined();
  });

  it("has the reasons in every language", () => {
    for (const locale of ["en", "zh-TW", "ja", "ko", "de", "fr", "es"] as const) {
      setLocale(locale);
      for (const raw of ["x, which is not a public address", "the server answered 503 Service Unavailable", "stopped after 10 redirects"]) {
        const said = webFetchFailure(raw);
        expect(said, `${locale} ${raw}`).toBeTruthy();
        expect(said, locale).not.toMatch(/toolCall\.|web_fetch/);
      }
    }
    setLocale("zh-CN");
  });

  it("says when only the first part of a large page was read", () => {
    setLocale("zh-CN");
    expect(webFetchMeta({ url: "https://example.com/big", status: 200, bytes: 5 * 1024 * 1024, truncated: true })).toBe("200 · 5 MB · 网页太大，只读了前面一部分");
  });
});

describe("a failed fetch on the page (walkthrough 43)", () => {
  it("shows the reason in the reader's words and keeps the tool's text behind the details", async () => {
    setLocale("zh-CN");
    const WebFetchFailure = (await import("@/components/tools/WebFetchFailure.vue")).default;
    const raw = "fetching https://docs.example.invalid/x: docs.example.invalid resolves to 198.18.0.133, which is not a public address; web_fetch only fetches public pages";
    const html = await renderToString(createSSRApp({ render: () => h(WebFetchFailure as Component, { reason: webFetchFailure(raw), text: raw }) }).use(i18n));
    expect(html).toContain("这个地址不在公网上，读取不了");
    expect(html).toContain("技术详情");
    expect(html).toMatch(/aria-expanded="false"/);
    for (const hidden of ["web_fetch", "public address", "198.18.0.133"]) expect(html, hidden).not.toContain(hidden);
  });
});

