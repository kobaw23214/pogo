import { describe, expect, it, vi } from "vitest";
import { clippedWithout, createFullContentLoader, type ClippedParts, type FullContentResponse } from "./fullContent";

const flush = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); };

function loader(clipped: ClippedParts | null, fetch = vi.fn(async (): Promise<FullContentResponse> => ({ results: {}, messages: [] }))) {
  const state = { session: "s1" as string | null, clipped, applied: [] as Array<[string, FullContentResponse]> };
  const value = createFullContentLoader({
    session: () => state.session,
    clipped: () => state.clipped,
    fetch,
    apply: (sid, response) => { state.applied.push([sid, response]); state.clipped = clippedWithout(state.clipped, response); },
  });
  return { state, value, fetch };
}

describe("bringing back what a lite snapshot shortened", () => {
  it("asks once for everything opened in the same tick, and only for what was shortened", async () => {
    const { value, fetch, state } = loader({ results: { c1: 9000, c2: 8000 }, thinking: { m1: 4000 } }, vi.fn(async () => ({
      results: { c1: { call_id: "c1", text: "whole one" }, c2: { call_id: "c2", text: "whole two" } },
      messages: [{ id: "m1", role: "assistant", content: [] }],
    }) as FullContentResponse));
    await Promise.all([
      value.complete({ calls: ["c1"] }),
      value.complete({ calls: ["c2", "not-shortened"] }),
      value.complete({ messages: ["m1"] }),
      value.complete({ calls: ["c1"] }),
    ]);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch).toHaveBeenCalledWith("s1", { calls: ["c1", "c2"], messages: ["m1"] });
    expect(state.applied).toHaveLength(1);
    expect(state.clipped).toBeNull();
    expect(value.resultClipped("c1")).toBe(false);
    // Nothing left to ask for.
    await value.complete({ calls: ["c1"], messages: ["m1"] });
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("drops an answer for a conversation the view has left, and lets a failed part be asked for again", async () => {
    let answer!: (value: FullContentResponse) => void;
    const fetch = vi.fn().mockImplementationOnce(() => new Promise<FullContentResponse>(done => { answer = done; }))
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue({ results: { c1: { call_id: "c1", text: "whole" } }, messages: [] });
    const { value, state } = loader({ results: { c1: 9000 } }, fetch);
    const first = value.complete({ calls: ["c1"] });
    await flush();
    state.session = "s2";
    answer({ results: { c1: { call_id: "c1", text: "whole" } }, messages: [] });
    await first;
    expect(state.applied).toHaveLength(0);

    state.session = "s1";
    await expect(value.complete({ calls: ["c1"] })).rejects.toThrow("offline");
    await value.complete({ calls: ["c1"] });
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(state.clipped).toBeNull();
  });

  it("keeps what a response did not bring", () => {
    expect(clippedWithout({ results: { a: 1, b: 2 }, thinking: { m: 3 } }, { results: { a: { call_id: "a", text: "" } }, messages: [] }))
      .toEqual({ results: { b: 2 }, thinking: { m: 3 } });
    expect(clippedWithout(null, { results: {}, messages: [] })).toBeNull();
  });
});
