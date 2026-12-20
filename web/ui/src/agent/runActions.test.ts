import { describe, expect, it } from "vitest";
import { usualWait, waitStage } from "./runActions";

describe("what a wait for the model is called", () => {
  it("is 'connecting' for the first second, then 'waiting', and 'slower than usual' only after a minute", () => {
    expect(waitStage(0)).toBe("connecting");
    expect(waitStage(999)).toBe("connecting");
    expect(waitStage(1000)).toBe("waiting");
    // r56: a reasoning model behind a slow gateway took ten seconds and more
    // before its first byte as a matter of course, and the page called every
    // such wait slow, offering to stop or switch: read as a timeout.
    expect(waitStage(10_001)).toBe("waiting");
    expect(waitStage(45_000)).toBe("waiting");
    expect(waitStage(60_000)).toBe("waiting");
    expect(waitStage(60_001)).toBe("slow");
  });

  it("goes by this conversation's usual wait when that is longer", () => {
    // Calls that waited 40 s for their first content are the usual here.
    expect(waitStage(70_000, 40_000)).toBe("waiting");
    expect(waitStage(80_001, 40_000)).toBe("slow");
    expect(waitStage(60_001, 5_000)).toBe("slow");
  });

  it("takes the usual wait as the median of the calls that recorded one", () => {
    expect(usualWait([])).toBe(0);
    expect(usualWait([{}, { call: {} }])).toBe(0);
    expect(usualWait([{ call: { ttft_ms: 2_000 } }, { call: { ttft_ms: 40_000 } }, { call: { ttft_ms: 50_000 } }])).toBe(40_000);
    expect(usualWait([{ call: { ttft_ms: 10_000 } }, { call: { ttft_ms: 30_000 } }])).toBe(20_000);
  });
});
