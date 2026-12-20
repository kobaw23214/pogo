import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import { attr, renderWithWords, textOf } from "@/components/markupTesting";
import ModelMissingBar from "./ModelMissingBar.vue";

beforeEach(() => { setLocale("zh-CN"); });

describe("the line above the box while no model is connected (board 65)", () => {
  it("tells an administrator what the placeholder is, and gives the way to the Models page", async () => {
    const html = await renderWithWords(ModelMissingBar, { admin: true });
    expect(textOf(html)).toBe("还没连接模型：现在默认的是安装包里的占位模型，发不出消息。 去连接模型");
    expect(openingTags(html, "button").some((tag) => attr(tag, "data-testid") === "model-missing-connect")).toBe(true);
  });

  it("tells anyone else whom to ask, with nothing to press", async () => {
    const html = await renderWithWords(ModelMissingBar, { admin: false });
    expect(textOf(html)).toBe("这个工作空间还没连接模型，发不出消息。请管理员先在“模型”里连一个。");
    expect(openingTags(html, "button")).toHaveLength(0);
  });

  it("is a status read once, not an alert that takes focus", async () => {
    const html = await renderWithWords(ModelMissingBar, { admin: true });
    // "<p" also opens the icon's <path>: only the paragraphs.
    expect(openingTags(html, "p").filter((tag) => /^<p[\s>]/.test(tag)).map((tag) => attr(tag, "role"))).toEqual(["status"]);
    expect(html).not.toContain('role="alert"');
  });
});
