import { describe, expect, it } from "vitest";
import { previewFramer } from "./preview";

function encoded(bytes: number) {
  const frame = new Uint8Array(bytes + 4);
  new DataView(frame.buffer).setUint32(0, bytes);
  frame.set([255, 216], 4);
  frame.set([255, 217], bytes + 2);
  return frame;
}

describe("private desktop frame boundaries", () => {
  it("splits a header or payload anywhere and consumes coalesced frames in order", () => {
    const first = encoded(257), second = encoded(5);
    const input = Uint8Array.from([...first, ...second]);
    for (const step of [1, 2, 3, 4, 5, 7, 64, 260, 262, input.length]) {
      const output: Uint8Array[] = [];
      const push = previewFramer(frame => output.push(frame));
      for (let i = 0; i < input.length; i += step) push(input.subarray(i, i + step));
      expect(output).toEqual([first.slice(4), second.slice(4)]);
    }
  });
  it("accepts exactly 2 MiB and never emits truncated, empty or oversized payloads", () => {
    const lengths: number[] = [];
    const push = previewFramer(frame => lengths.push(frame.length));
    push(encoded(2 ** 21));
    push(encoded(40).slice(0, 41));
    expect(lengths).toEqual([2 ** 21]);
    for (const header of [[0, 0, 0, 0], [0, 32, 0, 1], [255, 255, 255, 255], [0, 0, 0, 3, 0, 1, 2]]) {
      expect(() => previewFramer(() => {})(new Uint8Array(header))).toThrow();
    }
  });
});
