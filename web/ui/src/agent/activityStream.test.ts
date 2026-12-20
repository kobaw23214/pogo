import { describe, expect, it } from "vitest";
import { parseActivityEvent } from "./activityStream";

describe("activity stream events", () => {
  it("reads a nudge", () => {
    expect(parseActivityEvent('event: nudge\ndata: {"kind":"room","what":"line","session_id":"s1"}')).toEqual({
      event: "nudge", data: '{"kind":"room","what":"line","session_id":"s1"}',
    });
    expect(parseActivityEvent("event: ready\ndata: {}")).toEqual({ event: "ready", data: "{}" });
  });

  it("ignores the keep-alive and anything without data", () => {
    expect(parseActivityEvent(":")).toBeNull();
    expect(parseActivityEvent("event: nudge")).toBeNull();
  });
});
