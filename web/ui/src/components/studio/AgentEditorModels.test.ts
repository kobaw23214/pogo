import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { buildAgentInput, fallbackChoices, fallbackFor, type AgentFormState } from "@/agent/studioPresentation";
import { attr, renderWithWords, textOf } from "@/components/markupTesting";
import AgentEditorModels, { type ModelRow } from "./AgentEditorModels.vue";

beforeEach(() => { setLocale("zh-CN"); });

const row = (id: string, selected: boolean, provider = "aliyun"): ModelRow => ({ id, provider, available: true, selected, locked: false });
const form = (over: Partial<AgentFormState> = {}): AgentFormState => ({
  name: "A", description: "", instructions: "做事", model: "glm-5.3", models: ["glm-5.3", "kimi-k2"], fallbackModel: "kimi-k2",
  skills: [], mcpServers: [], tools: [], skillsInherited: false, mcpInherited: false, toolsInherited: false,
  color: "#5965e8", icon: "spark", category: "general", starters: [], ...over,
});

describe("the backup model", () => {
  it("is one of the ticked models other than the default, as the server requires", () => {
    expect(fallbackFor(form())).toBe("kimi-k2");
    expect(fallbackFor(form({ model: "kimi-k2" }))).toBe("");
    expect(fallbackFor(form({ models: ["glm-5.3"] }))).toBe("");
    expect(fallbackFor(form({ fallbackModel: undefined }))).toBe("");
    expect(fallbackChoices(form({ models: ["glm-5.3", "kimi-k2", "glm-5.3", "deepseek"] }))).toEqual(["kimi-k2", "deepseek"]);
  });

  it("is always sent, so a backup taken away is taken away on the server too", () => {
    expect(buildAgentInput(form(), "ready").fallback_model).toBe("kimi-k2");
    expect(buildAgentInput(form({ models: ["glm-5.3"] }), "ready").fallback_model).toBe("");
  });

  it("is a labelled select under the model list, with its purpose and the choices that fit", async () => {
    const html = await renderWithWords(AgentEditorModels, {
      rows: [row("glm-5.3", true), row("kimi-k2", true, "kimi"), row("deepseek", false, "deepseek")],
      defaultModel: "glm-5.3", fallbackModel: "kimi-k2", saving: false,
    });
    expect(html).toMatch(/<label[^>]*for="agent-fallback-model"[^>]*>备用模型<\/label>/);
    const select = /<select[^>]*id="agent-fallback-model"[^>]*>/.exec(html)?.[0];
    expect(attr(select, "aria-describedby")).toBe("agent-fallback-hint");
    expect(select).not.toContain("disabled");
    expect(textOf(/<p[^>]*id="agent-fallback-hint"[^>]*>[\s\S]*?<\/p>/.exec(html)?.[0] ?? "")).toBe("额度用完时直接换到它接着做。");
    const options = [...html.matchAll(/<option[^>]*value="([^"]*)"[^>]*>([^<]*)<\/option>/g)].map((m) => [m[1], m[2]]);
    // Not the default, not an unticked model.
    expect(options).toEqual([["", "不用备用模型"], ["kimi-k2", "kimi · kimi-k2"]]);
    // The chosen one is the select's value (set as a property in the page).
    expect(attr(select, "value")).toBe("kimi-k2");
  });

  it("waits for a second ticked model, and says so", async () => {
    const html = await renderWithWords(AgentEditorModels, { rows: [row("glm-5.3", true), row("kimi-k2", false)], defaultModel: "glm-5.3", fallbackModel: "", saving: false });
    expect(/<select[^>]*id="agent-fallback-model"[^>]*>/.exec(html)?.[0]).toContain("disabled");
    expect(textOf(html)).toContain("再勾一个模型，就能把它设为备用模型。");
  });
});
