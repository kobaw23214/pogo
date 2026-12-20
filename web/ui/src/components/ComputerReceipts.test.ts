import { describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { renderWithWords, textOf } from "./markupTesting";
import ComputerReceipts from "./ComputerReceipts.vue";

const device = { id: "pc1", name: "PC", fingerprint: "0123456789abcdef", capabilities: ["tree", "invoke"], state: "ready", busy: false };

describe("computer receipt notice", () => {
  it("explains read-only access and identifies which computer to check", async () => {
    setLocale("zh-CN");
    const html = await renderWithWords(ComputerReceipts, { device: { ...device, pending_actions: 1 } });
    expect(textOf(html)).toContain("有 1 项操作待核对。请在 Windows 本机确认执行结果，核对前仅可查看。");
    expect(html).toContain('aria-label="核对回执 · PC · 0123456789AB"');
  });
  it("does not request manual reconciliation on a managed v9 or an offline device", async () => {
    for (const d of [{ client_version: "pogo-win/9", managed: true }, { state: "offline" }]) {
      const html = await renderWithWords(ComputerReceipts, { device: { ...device, ...d, pending_actions: 1 } });
      expect(html).not.toContain("computer-receipts");
    }
  });
  it("disappears once the server reports no pending receipts", async () => {
    const html = await renderWithWords(ComputerReceipts, { device: { ...device, pending_actions: 0 } });
    expect(html).not.toContain("computer-receipts");
  });
});
