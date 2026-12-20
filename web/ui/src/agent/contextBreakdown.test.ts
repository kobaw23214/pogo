import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { barSentence, breakdownFromSession, breakdownFromWire, contextBreakdown, formatShare, formatTokens, formatWindow, sampleBreakdown } from "./contextBreakdown";

beforeEach(() => { setLocale("zh-CN"); });

describe("the context by category (ui-details 26, after Claude Code's panel)", () => {
  it("adds up the panel the user pointed at: 77% of a million, 190k before compaction", () => {
    const view = contextBreakdown(sampleBreakdown());
    expect(view.used).toBe(772_700);
    expect(formatTokens(view.used)).toBe("772.7k");
    expect(Math.round(view.usedPct)).toBe(77);
    expect(view.free).toBe(190_000);
    expect(view.untilCompact).toBe(190_000);
    expect(view.rows.map((row) => row.key)).toEqual(["messages", "systemTools", "mcpTools", "systemPrompt", "skills", "memory", "mcpInstructions", "reserve", "free"]);
    expect(view.rows.reduce((n, row) => n + row.pct, 0)).toBeCloseTo(100, 6);
    expect(view.deferred.map((row) => row.key)).toEqual(["mcpTools", "systemTools"]);
  });

  it("opens the MCP tools onto their servers, largest first, counting tools", () => {
    const view = contextBreakdown(sampleBreakdown());
    const mcp = view.rows.find((row) => row.key === "mcpTools")!;
    expect(mcp.group?.count).toBe(134);
    expect(mcp.group?.items.map((item) => item.name)).toEqual(["github", "linear", "figma", "slack"]);
    expect(view.rows.find((row) => row.key === "memory")?.group?.count).toBe(1);
    expect(view.rows.find((row) => row.key === "skills")?.group?.count).toBe(3);
  });

  it("leaves out a category that holds nothing, but always says the messages and the free room", () => {
    const view = contextBreakdown({ window: 200_000, tokens: { systemPrompt: 4_000 } });
    expect(view.rows.map((row) => row.key)).toEqual(["messages", "systemPrompt", "free"]);
    expect(view.untilCompact).toBeNull();
    expect(view.deferred).toEqual([]);
  });

  it("measures against the working window and names the model's when it differs", () => {
    expect(contextBreakdown({ window: 200_000, modelWindow: 1_000_000, tokens: {} }).modelWindow).toBe(1_000_000);
    expect(contextBreakdown({ window: 200_000, modelWindow: 200_000, tokens: {} }).modelWindow).toBeNull();
  });

  it("keeps small token counts readable, and writes a window round", () => {
    expect(formatTokens(772_700)).toBe("772.7k");
    expect(formatTokens(500)).toBe("500");
    expect(formatTokens(1_000_000)).toBe("1M");
    expect(formatTokens(1_500_000)).toBe("1.5M");
    expect(formatWindow(200_000)).toBe("200k");
    expect(formatWindow(1_000_000)).toBe("1M");
    expect(formatShare(71.234)).toBe("71.2%");
    expect(formatShare(0.04)).toBe("<0.1%");
    expect(formatShare(0)).toBe("0%");
  });

  it("says the bar in one sentence, in its order, small shares as under one percent", () => {
    const sentence = barSentence(contextBreakdown(sampleBreakdown()));
    expect(sentence.startsWith("消息 72%，系统工具 2%，MCP 工具 2%")).toBe(true);
    expect(sentence).toContain("可读取记忆（索引） <1%");
    expect(sentence.endsWith("剩余空间 19%")).toBe(true);
  });
});

describe("the breakdown from what a session carries today", () => {
  const parts = [
    { kind: "prompt" as const, name: "base", tokens: 3_000 },
    { kind: "prompt" as const, name: "memory", tokens: 800 },
    { kind: "prompt" as const, name: "skills", tokens: 400 },
    { kind: "prompt" as const, name: "mcp_deferred", tokens: 200 },
    { kind: "tool" as const, name: "read", tokens: 1_000 },
    { kind: "tool" as const, name: "bash", tokens: 500 },
    { kind: "skill_tools" as const, name: "office", tokens: 300, count: 2 },
    { kind: "mcp" as const, name: "github", tokens: 2_000, count: 12 },
  ];

  it("divides the fixed part by the server's own itemization, and the rest is the conversation", () => {
    const input = breakdownFromSession({ used: 20_000, window: 200_000, overhead: 8_200, parts });
    expect(input.tokens).toEqual({ systemPrompt: 3_000, systemTools: 1_500, skills: 700, mcpTools: 2_000, memory: 800, mcpInstructions: 200, messages: 11_800 });
    expect(input.mcpServers).toEqual([{ name: "github", tokens: 2_000, count: 12 }]);
    expect(input.skills).toEqual([{ name: "office", tokens: 300 }]);
    expect(contextBreakdown(input).used).toBe(20_000);
  });

  it("counts a fixed part without its parts as the system prompt, and never more than the request", () => {
    expect(breakdownFromSession({ used: 9_000, window: 100_000, overhead: 7_000 }).tokens).toEqual({ systemPrompt: 7_000, messages: 2_000 });
    expect(breakdownFromSession({ used: 500, window: 100_000, overhead: 5_000 }).tokens).toEqual({ systemPrompt: 500, messages: 0 });
  });
});

describe("the server's breakdown (GET /api/sessions/{sid}/context)", () => {
  // The example in core-context's handover, "怎么接": the numbers are made up, the fields are real.
  const wire = {
    model_window: 1_000_000, working_window: 200_000, compact_at: 180_000, used: 61_234, to_compact: 118_766, measured: true,
    categories: [
      { key: "messages", tokens: 20_480 }, { key: "state", tokens: 120 }, { key: "system_prompt", tokens: 7_600 }, { key: "instructions", tokens: 900 },
      { key: "memory", tokens: 310, count: 4 }, { key: "skills", tokens: 2_400 }, { key: "builtin_tools", tokens: 27_900, count: 21 },
      { key: "mcp_tools", tokens: 1_400, count: 8 }, { key: "mcp_instructions", tokens: 124 }, { key: "compact_reserve", tokens: 20_000 }, { key: "free", tokens: 118_766 },
    ],
    on_demand: [{ key: "builtin_tools", tokens: 1_900, count: 4 }, { key: "mcp_tools", tokens: 31_000, count: 126 }],
    mcp_servers: [{ name: "github", tokens: 1_400, count: 8, on_demand_tokens: 31_000, on_demand_count: 126 }],
    memory: [{ name: "deploy.md", tokens: 24, size: "1.2 KB" }],
  };

  it("draws it against the working window, with the model's said beside it", () => {
    const view = contextBreakdown(breakdownFromWire(wire));
    expect(view.window).toBe(200_000);
    expect(view.modelWindow).toBe(1_000_000);
    expect(view.used).toBe(61_234);
    expect(view.untilCompact).toBe(118_766);
    expect(view.rows.find((row) => row.key === "free")?.tokens).toBe(118_766);
  });

  it("names the server's categories as the panel does: state with the messages, instructions with the system prompt", () => {
    const input = breakdownFromWire(wire);
    expect(input.tokens).toEqual({ messages: 20_600, systemPrompt: 8_500, memory: 310, skills: 2_400, systemTools: 27_900, mcpTools: 1_400, mcpInstructions: 124 });
    expect(input.reserve).toBe(20_000);
    expect(input.deferred).toEqual({ mcpTools: 31_000, systemTools: 1_900 });
    expect(input.mcpServers).toEqual([{ name: "github", tokens: 1_400, count: 8 }]);
    expect(input.memoryFiles).toEqual([{ name: "deploy.md", tokens: 24, size: "1.2 KB" }]);
  });

  it("says nothing of automatic compaction when the server sets no point for it, and marks an estimate", () => {
    const view = contextBreakdown(breakdownFromWire({ ...wire, compact_at: undefined, measured: false }));
    expect(view.untilCompact).toBeNull();
    expect(view.rows.some((row) => row.key === "reserve")).toBe(false);
    expect(view.estimated).toBe(true);
  });
});
