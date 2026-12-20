import { describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { renderWithWords, textOf } from "./markupTesting";
import ToolCall from "./ToolCall.vue";

describe("desktop errors in a saved work log", () => {
  it.each([
    ["TARGET_CHANGED", "前台窗口已变化"],
    ["DESKTOP_UNAVAILABLE", "多次尝试仍未读到桌面"],
    ["DESKTOP_PROTECTED", "当前画面受保护"],
    ["LOCKED", "电脑已锁定"],
  ])("explains %s on the failed tool row", async (code, label) => {
    setLocale("zh-CN");
    const call = { name: "computer", callId: "c", args: { action: "observe" }, running: false, orphaned: false,
      result: { call_id: "c", text: code + "\n\n[Stored result: R1]", is_error: true, duration_ms: 496 } };
    const html = await renderWithWords(ToolCall, { call, layered: true, runActive: false, defaultExpanded: true });
    expect(textOf(html)).toContain(label);
    expect(textOf(html)).not.toMatch(/lease expired|控制会话已过期|连不上模型|Stored result/);
  });
});
