import { beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, ref, shallowRef } from "vue";
import type { CodeReview } from "@/api/types";
import { reviewPanelRequest } from "@/agent/codeReview";
import { useCodeReview } from "./useCodeReview";

// "评审这次改动" from the command palette: it opens the review that the
// conversation has, and starts one where it has none — which is known only
// once the conversation is on the page.

const api = vi.hoisted(() => ({ startCodeReview: vi.fn() }));
vi.mock("@/api/client", () => ({ api }));
vi.mock("@/api/delegated", () => ({ isDelegatedEmbed: false }));
vi.mock("vue", async (original) => ({ ...await original<typeof import("vue")>(), provide: () => {} }));

const done = { id: "r1", state: "done", findings: [{ id: "f1", state: "sent" }] } as unknown as CodeReview;
function open(has: CodeReview | null = null) {
  const current = ref<string | null>("s1");
  const stream = { codeReview: shallowRef<CodeReview | null>(has), displaySessionId: ref<string | null>("s1") };
  const page = { current, stream, showFlash: vi.fn(), t: (key: string) => key, canUse: () => true, currentRoomBrief: ref(null), roomViewer: ref(false) };
  const review = effectScope().run(() => useCodeReview(page as never))!;
  /** Another conversation is chosen: what is on the page stays until that is here. */
  const go = async (sid: string) => { current.value = sid; await nextTick(); };
  const here = async (code: CodeReview | null) => { stream.codeReview.value = code; stream.displaySessionId.value = current.value; await nextTick(); };
  return { ...review, page, go, here };
}

beforeEach(() => {
  api.startCodeReview.mockReset().mockResolvedValue({ code_review: { id: "r2", state: "running" } });
  reviewPanelRequest.value = null;
});

describe("a review of the changes, from the command palette", () => {
  it("is started where the conversation has none, and opened where it has one", () => {
    const none = open();
    none.reviewChanges();
    expect([api.startCodeReview.mock.calls, reviewPanelRequest.value]).toEqual([[["s1"]], "s1"]);
    const one = open(done);
    reviewPanelRequest.value = null;
    one.reviewChanges();
    expect([api.startCodeReview.mock.calls.length, reviewPanelRequest.value]).toEqual([1, "s1"]);
  });

  it("is not started before the conversation is here, whatever the one before had", async () => {
    for (const before of [null, done]) {
      const page = open(before);
      await page.go("s2");
      page.reviewChanges();
      expect([api.startCodeReview.mock.calls.length, reviewPanelRequest.value]).toEqual([0, "s2"]);
      await page.here(done);
      expect(api.startCodeReview).not.toHaveBeenCalled();
    }
  });

  it("is started once when the conversation turns out to have none", async () => {
    const page = open(done);
    await page.go("s2");
    page.reviewChanges();
    page.reviewChanges();
    await page.here(null);
    expect(api.startCodeReview.mock.calls).toEqual([["s2"]]);
    // Later news of the conversation is nothing that was asked for.
    page.page.stream.displaySessionId.value = null;
    await page.here(null);
    expect(api.startCodeReview).toHaveBeenCalledOnce();
  });

  it("is not started in another conversation than it was asked for in", async () => {
    const page = open();
    await page.go("s2");
    page.reviewChanges();
    await page.go("s3");
    await page.here(null);
    expect(api.startCodeReview).not.toHaveBeenCalled();
    // Nor when the page comes back to the first one later on.
    await page.go("s2");
    await page.here(null);
    expect(api.startCodeReview).not.toHaveBeenCalled();
  });
});
