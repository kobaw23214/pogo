import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import SignInField from "./SignInField.vue";
import SignInNote from "./SignInNote.vue";
import { attr, renderWithWords, textOf } from "./markupTesting";

beforeEach(() => { setLocale("zh-CN"); });

const field = (props: Record<string, unknown>) => renderWithWords(SignInField, { modelValue: "", id: "f", ...props });

describe("a sign-in field", () => {
  it("is a labelled input: the label is a real label for it", async () => {
    const html = await field({ kind: "key" });
    const label = openingTags(html, "label")[0];
    const input = openingTags(html, "input")[0];
    expect(html).toContain(">访问密钥</label>");
    expect(attr(label, "for")).toBe("f");
    expect(attr(input, "id")).toBe("f");
    expect(attr(input, "aria-label")).toBeUndefined();
    expect(attr(input, "placeholder")).toBeUndefined();
  });

  it("hides a secret as it is typed and offers to show it, by name", async () => {
    for (const [kind, name] of [["key", "显示密钥"], ["password", "显示密码"]] as const) {
      const html = await field({ kind, modelValue: "abc" });
      expect(attr(openingTags(html, "input")[0], "type")).toBe("password");
      const reveal = openingTags(html, "button")[0];
      expect(attr(reveal, "aria-label")).toBe(name);
      expect(attr(reveal, "aria-pressed")).toBe("false");
      expect(attr(reveal, "type")).toBe("button");
      expect(html).toContain(">显示</button>");
    }
  });

  it("shows an account name as typed, with nothing to reveal", async () => {
    const html = await field({ kind: "account" });
    expect(attr(openingTags(html, "input")[0], "type")).toBe("text");
    expect(openingTags(html, "button")).toEqual([]);
    expect(html).toContain(">账号</label>");
  });

  it("tells the browser what each field is, and never offers to remember a key", async () => {
    const hint = async (kind: string) => attr(openingTags(await field({ kind }), "input")[0], "autocomplete");
    expect(await hint("account")).toBe("username");
    expect(await hint("password")).toBe("current-password");
    expect(await hint("key")).toBe("off");
  });

  it("marks a refused value and points at the line that says why", async () => {
    const html = await field({ kind: "key", invalid: true, describedby: "why" });
    const input = openingTags(html, "input")[0];
    expect(attr(input, "aria-invalid")).toBe("true");
    expect(attr(input, "aria-describedby")).toBe("why");
    expect(openingTags(html, "div")[0]).toContain("is-invalid");
  });

  it("says nothing about validity while the value has not been refused", async () => {
    const input = openingTags(await field({ kind: "key" }), "input")[0];
    expect(attr(input, "aria-invalid")).toBeUndefined();
  });

  it("is off while the form is checking, and takes the reveal away with it", async () => {
    const html = await field({ kind: "key", modelValue: "abc", disabled: true });
    expect(openingTags(html, "input")[0]).toContain(" disabled");
    expect(openingTags(html, "button")).toEqual([]);
    expect(openingTags(html, "div")[0]).toContain("is-disabled");
  });

  it("can go without a label, and then carries its name itself", async () => {
    const html = await field({ kind: "key", bare: true });
    expect(openingTags(html, "label")).toEqual([]);
    const input = openingTags(html, "input")[0];
    expect(attr(input, "aria-label")).toBe("访问密钥");
    expect(attr(input, "placeholder")).toBe("访问密钥");
  });
});

const note = (props: Record<string, unknown>) => renderWithWords(SignInNote, { kind: "key", problem: "", sourceId: "src", problemId: "why", ...props });
const shown = (tag: string | undefined) => !!tag && !/display:\s*none/.test(tag);

describe("the line under a sign-in form", () => {
  it("says where the key comes from, with the literal part set as code in one piece", async () => {
    const html = await note({});
    expect(textOf(html)).toBe("密钥由管理员发给你。自己装的离线包：在安装时终端打印的那一段，也存在安装目录的 init/admin-credentials.txt 里。");
    expect(html).toContain("<code>init/admin-credentials.txt</code>");
    const paragraphs = openingTags(html, "p");
    expect(attr(paragraphs[0], "id")).toBe("src");
    expect(shown(paragraphs[0])).toBe(true);
  });

  it("says where an account comes from when that is what is asked for", async () => {
    expect(textOf(await note({ kind: "account" }))).toBe("账号由管理员创建。忘了密码，请管理员重置。");
  });

  it("swaps to the refusal in place, as an alert that was already there", async () => {
    const calm = openingTags(await note({}), "p");
    expect(calm.filter((tag) => tag.includes('role="alert"'))).toHaveLength(1);
    expect(shown(calm.find((tag) => tag.includes('role="alert"')))).toBe(false);

    const html = await note({ problem: "这个密钥不对。" });
    const refused = openingTags(html, "p");
    const alert = refused.find((tag) => tag.includes('role="alert"'))!;
    expect(attr(alert, "id")).toBe("why");
    expect(shown(alert)).toBe(true);
    expect(shown(refused.find((tag) => attr(tag, "id") === "src"))).toBe(false);
    expect(html).toContain("这个密钥不对。");
  });

  it("keeps two lines of room when arriving, so a refusal does not move the button", async () => {
    expect(openingTags(await note({}), "div")[0]).toContain("is-held");
  });

  it("writes nothing until a refusal when the dialog has already explained itself", async () => {
    const html = await note({ quiet: true });
    expect(textOf(html)).toBe("");
    expect(openingTags(html, "div")[0]).not.toContain("is-held");
    expect(textOf(await note({ quiet: true, problem: "这个密钥不对。" }))).toBe("这个密钥不对。");
  });

  it("keeps the literal part literal in every language", async () => {
    for (const locale of ["en", "de", "fr", "es", "ja", "ko", "zh-TW"]) {
      setLocale(locale);
      const html = await note({});
      expect(html, locale).toContain("<code>init/admin-credentials.txt</code>");
      expect(html, locale).not.toContain("{mark}");
    }
  });
});
