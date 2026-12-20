import { beforeEach, describe, expect, it, vi } from "vitest";

const host = vi.hoisted(() => ({ confirm: vi.fn() }));
vi.mock("element-plus", () => ({ ElMessageBox: { confirm: host.confirm } }));

import { CONFIRM_CLASS, SHEET_CLASS, SHEET_MODAL_CLASS, confirmAction } from "./confirm";

const ask = { title: "删除这个会话？", body: "“评估这个工作区”会被删除，无法恢复。工作区里的文件不受影响。", confirm: "删除", cancel: "取消" };
type Options = Record<string, unknown>;
const optionsOf = (): Options => host.confirm.mock.calls[0]![2] as Options;

beforeEach(() => host.confirm.mockReset());

describe("the confirm box", () => {
  it("asks the question with what is lost under it, and no icon", async () => {
    host.confirm.mockResolvedValue("confirm");
    expect(await confirmAction(ask)).toBe(true);
    const [body, title] = host.confirm.mock.calls[0]!;
    expect(title).toBe("删除这个会话？");
    expect(body).toContain("无法恢复");
    expect(optionsOf()).toMatchObject({ type: "", customClass: CONFIRM_CLASS, showClose: false, confirmButtonText: "删除", cancelButtonText: "取消" });
  });

  it("answers no for Cancel, Esc and a click outside alike", async () => {
    for (const reason of ["cancel", "close"]) {
      host.confirm.mockRejectedValueOnce(reason);
      expect(await confirmAction(ask)).toBe(false);
    }
  });

  it("draws an action that cannot be taken back as the red one, with focus starting elsewhere", async () => {
    host.confirm.mockResolvedValue("confirm");
    await confirmAction({ ...ask, danger: true });
    expect(optionsOf()).toMatchObject({ confirmButtonClass: `${CONFIRM_CLASS}__danger`, cancelButtonClass: `${CONFIRM_CLASS}__cancel`, autofocus: false });
  });

  it("rises from the bottom of a phone when asked: the box and the page under it are marked for it", async () => {
    host.confirm.mockResolvedValue("confirm");
    await confirmAction({ ...ask, sheet: true });
    expect(optionsOf()).toMatchObject({ customClass: `${CONFIRM_CLASS} ${SHEET_CLASS}`, modalClass: SHEET_MODAL_CLASS });
    host.confirm.mockReset(); host.confirm.mockResolvedValue("confirm");
    await confirmAction(ask);
    expect(optionsOf()).toMatchObject({ customClass: CONFIRM_CLASS, modalClass: "" });
  });

  it("leaves an ordinary confirmation its usual focus on the action", async () => {
    host.confirm.mockResolvedValue("confirm");
    await confirmAction(ask);
    expect(optionsOf()).toMatchObject({ confirmButtonClass: "", autofocus: true });
  });
});
