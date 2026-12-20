import { describe, expect, it } from "vitest";
import { CLOCK_CHOICES, nearestChoice, parseClock } from "./clockTime";

describe("a typed time of day", () => {
  it.each([
    ["9", "09:00"], ["09", "09:00"], ["21", "21:00"], ["930", "09:30"], ["0930", "09:30"], ["2130", "21:30"],
    ["9:5", "09:05"], ["9:", "09:00"], ["21.30", "21:30"], ["21：30", "21:30"], ["9点半", "09:30"], ["9点", "09:00"], [" 07:45 ", "07:45"], ["0:00", "00:00"], ["23:59", "23:59"],
  ])("reads %s as %s", (typed, clock) => { expect(parseClock(typed)).toBe(clock); });

  it.each(["", "24", "24:00", "9:60", "960", "abc", "9am", "12345", "-1"])("refuses %j", (typed) => { expect(parseClock(typed)).toBeNull(); });
});

describe("the list of times", () => {
  it("is every half hour, 24-hour", () => {
    expect(CLOCK_CHOICES).toHaveLength(48);
    expect(CLOCK_CHOICES[0]).toBe("00:00");
    expect(CLOCK_CHOICES[19]).toBe("09:30");
    expect(CLOCK_CHOICES[47]).toBe("23:30");
  });

  it("opens at the value, or the half hour before it", () => {
    expect(CLOCK_CHOICES[nearestChoice("09:00")]).toBe("09:00");
    expect(CLOCK_CHOICES[nearestChoice("09:45")]).toBe("09:30");
    expect(CLOCK_CHOICES[nearestChoice("nonsense")]).toBe("09:00");
  });
});
