import { describe, expect, it } from "vitest";
import type { TimelineCall } from "./timeline";
import { unattendedRefusal, unattendedRefusals } from "./unattended";

const receipt = (text: string, extra: Partial<TimelineCall> = {}): TimelineCall =>
  ({ callId: "c1", name: "bash", args: {}, running: false, result: { call_id: "c1", text, is_error: true }, ...extra }) as TimelineCall;

// core-finish 5eb8698e: in a run nobody is in, an expired card is refused with
// these words; the page counts them for the line above the run's answer.
describe("steps nobody was there to confirm", () => {
  it("are the host's refusal in a run nobody is in, and nothing else", () => {
    const nobody = receipt("Nobody was there to confirm this call within 5m0s (this run has no one to answer it), so it was not run");
    expect(unattendedRefusal(nobody)).toBe(true);
    expect(unattendedRefusal(receipt("Nobody was there to confirm this call within 2s (this run has no one to answer it), so it was not run"))).toBe(true);
    // A person who did not answer in time, before cards stopped expiring: not this.
    expect(unattendedRefusal(receipt("The user did not approve this call within 1m0s"))).toBe(false);
    expect(unattendedRefusal({ ...nobody, result: { ...nobody.result!, is_error: false } })).toBe(false);
    expect(unattendedRefusal({ ...nobody, inputInvalid: true })).toBe(false);
    expect(unattendedRefusals([{ calls: [nobody, nobody, receipt("用户拒绝了这次调用")] }, { calls: [nobody] }])).toBe(3);
  });
});
