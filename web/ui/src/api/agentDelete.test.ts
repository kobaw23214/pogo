import { afterEach, expect, it, vi } from "vitest";
import { platformApi } from "./platform";

afterEach(() => vi.unstubAllGlobals());

it("sends the exact confirmation in the delete body only, never with the preview or a redirect", async () => {
  const send = vi.fn()
    .mockResolvedValueOnce(new Response("{}", { status: 200 }))
    .mockResolvedValueOnce(new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", send);
  await platformApi.deletePreview("ag_one");
  const credential = "ab".repeat(32);
  await platformApi.remove("ag_one", credential);
  expect(send.mock.calls[0]).toEqual(["/api/manage/agents/ag_one/delete-preview", expect.objectContaining({
    method: "GET", body: undefined,
  })]);
  expect(send.mock.calls[1]).toEqual(["/api/manage/agents/ag_one", expect.objectContaining({
    method: "DELETE", redirect: "error", body: JSON.stringify({ credential }),
  })]);
});

it("returns the confirmation error separately from expired sign-in", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(
    JSON.stringify({ code: "invalid_credential", error: "incorrect Agent deletion key" }), { status: 403 },
  )));
  await expect(platformApi.remove("ag_one", "wrong")).rejects.toMatchObject({ status: 403, code: "invalid_credential" });
});
