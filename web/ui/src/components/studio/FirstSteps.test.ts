import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import { firstSteps, type FirstStepsInput } from "@/agent/firstSteps";
import { attr, renderWithWords, textOf } from "@/components/markupTesting";
import FirstSteps from "./FirstSteps.vue";

beforeEach(() => { setLocale("zh-CN"); });

const base: FirstStepsInput = { isAdmin: true, canManage: true, models: [], agents: [], dismissed: false };
const card = (over: Partial<FirstStepsInput>) => renderWithWords(FirstSteps, { view: firstSteps({ ...base, ...over }) });
const rows = (html: string) => [...html.matchAll(/<li[^>]*>[\s\S]*?<\/li>/g)].map((match) => match[0]);
const model = { id: "demo-model", provider: "corp", available: true, isDefault: true };
const placeholder = { id: "company-model", provider: "company", available: false, placeholder: true, isDefault: true };
const agent = { id: "ag_1", name: "代码讲解", status: "ready", conversation_count: 0, user_message_count: 0 };

describe("the first-visit checklist", () => {
  it("lists the three steps and counts what is done", async () => {
    const html = await card({ models: [model] });
    expect(html).toContain(">开始用 pogo</h2>");
    expect(textOf(html)).toContain("3 步，做完了 1 步");
    expect(rows(html)).toHaveLength(3);
    expect(openingTags(html, "ol")).toHaveLength(1);
  });

  it("ticks a done step and names what was done", async () => {
    const [first] = rows(await card({ models: [model] }));
    expect(first).toContain("is-done");
    expect(first).toContain("<svg");
    expect(textOf(first!)).toBe("已完成: 连接公司的模型 只有管理员看得到 corp 已经连上，默认用 demo-model");
    expect(first).not.toContain("<button");
  });

  it("gives the next step, and only that one, its button", async () => {
    const html = await card({ models: [model] });
    const [, second, third] = rows(html);
    expect(attr(openingTags(second!, "li")[0], "aria-current")).toBe("step");
    expect(second).toContain("is-current");
    expect(textOf(second!)).toBe("还没做: 建第一个 Agent 起个名字，说清它负责什么 新建 Agent");
    expect(openingTags(second!, "button")[0]).toContain("pg-btn--solid");
    expect(third).not.toContain("<button");
    expect(textOf(third!)).toBe("还没做: 发第一句话 也可以不建 Agent，直接跟“我的助理”说");
    expect(openingTags(html, "button").filter((tag) => tag.includes("pg-btn--solid"))).toHaveLength(1);
  });

  it("moves the button to the conversation once an Agent exists", async () => {
    const [, second, third] = rows(await card({ models: [model], agents: [agent] }));
    expect(textOf(second!)).toBe("已完成: 建第一个 Agent 代码讲解 已经建好");
    expect(textOf(third!)).toContain("开始对话");
  });

  it("starts an administrator at the model", async () => {
    const [first] = rows(await card({}));
    expect(textOf(first!)).toBe("还没做: 连接公司的模型 只有管理员看得到 在“模型”里填上接口地址和密钥 去连接模型");
  });

  it("says why nothing can be sent while the default is the installation's placeholder (board 65)", async () => {
    const [first] = rows(await card({ models: [placeholder] }));
    expect(textOf(first!)).toBe("还没做: 连接公司的模型 只有管理员看得到 现在默认的是安装包里的占位模型，发不出消息。要公司模型服务的地址和密钥 去连接模型");
    expect(first).toContain('data-testid="first-steps-model"');
  });

  it("counts the company's model once it is connected beside the placeholder", async () => {
    const [first] = rows(await card({ models: [{ ...placeholder, isDefault: false }, model] }));
    expect(textOf(first!)).toBe("已完成: 连接公司的模型 只有管理员看得到 corp 已经连上，默认用 demo-model");
  });

  it("leaves the model step out for an account that cannot do it", async () => {
    const html = await card({ isAdmin: false, models: [model] });
    expect(rows(html)).toHaveLength(2);
    expect(textOf(html)).toContain("2 步，做完了 0 步");
    expect(textOf(html)).not.toContain("连接公司的模型");
  });

  it("can be put away", async () => {
    const html = await card({});
    expect(textOf(html)).toContain("不再显示");
    expect(html).toContain('data-testid="first-steps-dismiss"');
  });

  it("is a region named by its title, with its count announced as it changes", async () => {
    const html = await card({});
    expect(attr(openingTags(html, "section")[0], "aria-labelledby")).toBe("first-steps-title");
    expect(html).toContain('<h2 id="first-steps-title">');
    expect(openingTags(html, "p").find((tag) => tag.includes("progress"))).toContain('role="status"');
  });

  it("draws nothing once there is nothing left to do", async () => {
    expect(textOf(await card({ models: [model], agents: [{ ...agent, user_message_count: 2 }] }))).toBe("");
    expect(textOf(await card({ dismissed: true }))).toBe("");
  });
});

describe("the card for an account that cannot connect a model", () => {
  it("is what an ordinary account meets while the default is the placeholder", async () => {
    expect(await card({ isAdmin: false, models: [placeholder] })).toContain('data-testid="first-steps-blocked"');
  });

  it("says what is missing and whom to ask, and lets the page be read again", async () => {
    const html = await card({ isAdmin: false });
    expect(html).toContain(">现在还不能开始</h2>");
    expect(textOf(html)).toContain("这个工作空间还没连接模型，发不出消息。请管理员先在“模型”里连一个。");
    const buttons = [...html.matchAll(/<button[^>]*>([\s\S]*?)<\/button>/g)].map((match) => textOf(match[1]!));
    expect(buttons).toEqual(["再看一次"]);
    expect(html).not.toContain("<ol");
  });
});

describe("the count, in languages that inflect it", () => {
  const progress = async (locale: string, over: Partial<FirstStepsInput>) => {
    setLocale(locale);
    return textOf(/<p[^>]*progress[^>]*>([\s\S]*?)<\/p>/.exec(await card(over))![1]!);
  };

  it("agrees with how many are done", async () => {
    expect(await progress("en", {})).toBe("3 steps, 0 done");
    expect(await progress("fr", {})).toBe("3 étapes, 0 terminée");
    expect(await progress("fr", { models: [model] })).toBe("3 étapes, 1 terminée");
    expect(await progress("fr", { models: [model], agents: [agent] })).toBe("3 étapes, 2 terminées");
    expect(await progress("es", { models: [model] })).toBe("3 pasos, 1 hecho");
    expect(await progress("es", { models: [model], agents: [agent] })).toBe("3 pasos, 2 hechos");
    expect(await progress("de", { models: [model] })).toBe("3 Schritte, 1 erledigt");
  });

  it("never shows the separator between forms", async () => {
    for (const locale of ["zh-CN", "zh-TW", "en", "ja", "ko", "de", "fr", "es"]) {
      for (const over of [{}, { models: [model] }, { models: [model], agents: [agent] }]) expect(await progress(locale, over), locale).not.toContain("|");
    }
  });
});
