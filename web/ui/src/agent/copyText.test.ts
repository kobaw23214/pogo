import { afterEach, describe, expect, it, vi } from "vitest";
import { copyPlainText } from "./copyText";

const command = 'curl "https://model.example/v1" \\\n  -H "Authorization: Bearer $API_KEY"';

function fakeDialog(copy: () => boolean) {
  const area = {
    value: "", style: {}, setAttribute: vi.fn(), focus: vi.fn(), select: vi.fn(), remove: vi.fn(),
  };
  const focus = vi.fn();
  const append = vi.fn();
  const execCommand = vi.fn(copy);
  vi.stubGlobal("document", {
    activeElement: { focus, isConnected: true },
    getSelection: () => null,
    createElement: () => area,
    execCommand,
    body: { append: vi.fn() },
  });
  return { container: { append } as unknown as HTMLElement, area, append, focus, execCommand };
}

describe("copyPlainText in a dialog", () => {
  afterEach(() => { vi.unstubAllGlobals(); });

  it("sends the unchanged command to the native clipboard when available", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const { container, append } = fakeDialog(() => false);
    expect(await copyPlainText(command, container)).toBe(true);
    expect(writeText).toHaveBeenCalledWith(command);
    expect(append).not.toHaveBeenCalled();
  });

  it.each(["missing", "denied"])("uses an in-dialog selection when clipboard access is %s", async (reason) => {
    vi.stubGlobal("navigator", reason === "missing" ? {} : {
      clipboard: { writeText: vi.fn().mockRejectedValue(new Error("denied")) },
    });
    const { container, area, append, execCommand, focus } = fakeDialog(() => true);
    expect(await copyPlainText(command, container)).toBe(true);
    expect(append).toHaveBeenCalledWith(area);
    expect(area.value).toBe(command);
    expect(area.select).toHaveBeenCalledOnce();
    expect(execCommand).toHaveBeenCalledWith("copy");
    expect(area.remove).toHaveBeenCalledOnce();
    expect(focus).toHaveBeenCalledOnce();
  });

  it("cleans up and reports failure for manual copying when both APIs are blocked", async () => {
    vi.stubGlobal("navigator", {});
    const { container, area, focus } = fakeDialog(() => { throw new Error("blocked"); });
    expect(await copyPlainText(command, container)).toBe(false);
    expect(area.remove).toHaveBeenCalledOnce();
    expect(focus).toHaveBeenCalledOnce();
  });
});
