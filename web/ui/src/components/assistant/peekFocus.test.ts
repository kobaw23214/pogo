import { describe, expect, it } from "vitest";
import { rememberPeekClosed, takePeekReturn } from "./peekFocus";

describe("where focus goes back to from the session panel", () => {
  it("is owed once, to the session that was open", () => {
    expect(takePeekReturn()).toBeNull();
    rememberPeekClosed("site");
    expect(takePeekReturn()).toBe("site");
    expect(takePeekReturn()).toBeNull();
  });

  it("is the last session closed", () => {
    rememberPeekClosed("a");
    rememberPeekClosed("b");
    expect(takePeekReturn()).toBe("b");
  });
});
