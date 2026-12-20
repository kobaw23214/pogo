import { describe, expect, it } from "vitest";
import { rollDelay, showsAtOnce, statusLineKind } from "./statusLine";

describe("the pace of the line that says what a run is doing", () => {
  it("knows what the line is saying", () => {
    expect(statusLineKind(true, false)).toBe("wait");
    expect(statusLineKind(false, true)).toBe("person");
    expect(statusLineKind(false, false)).toBe("step");
    // The wait for the model is over the moment the run waits for someone.
    expect(statusLineKind(true, true)).toBe("wait");
  });

  it("never leaves a wait that is over on screen", () => {
    expect(showsAtOnce("wait", "step")).toBe(true);
    expect(showsAtOnce("wait", "person")).toBe(true);
  });

  it("says at once that the run is waiting for the person", () => {
    expect(showsAtOnce("step", "person")).toBe(true);
  });

  it("still paces one step after another, and the start of a wait", () => {
    expect(showsAtOnce("step", "step")).toBe(false);
    expect(showsAtOnce("step", "wait")).toBe(false);
    expect(showsAtOnce("person", "step")).toBe(false);
    expect(showsAtOnce(undefined, "step")).toBe(false);
  });

  it("waits out what is left of the interval, unless the change may not wait", () => {
    expect(rollDelay(250, 800, false)).toBe(550);
    expect(rollDelay(900, 800, false)).toBe(0);
    expect(rollDelay(250, 800, true)).toBe(0);
  });
});
