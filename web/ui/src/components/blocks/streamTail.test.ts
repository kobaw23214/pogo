import { describe, expect, it } from "vitest";
import { createArrivals, freshText, FRESH_MS } from "./streamTail";

const esc = (text: string) => text.replace(/&/g, "&amp;").replace(/</g, "&lt;");

describe("the newest text of a streaming answer", () => {
  it("keeps the pieces of the last 120 ms, newest first, with their age", () => {
    const arrivals = createArrivals(0);
    expect(arrivals.update(4, 1000)).toEqual([{ len: 4, age: 0 }]);
    expect(arrivals.update(10, 1050)).toEqual([{ len: 6, age: 0 }, { len: 4, age: 50 }]);
    // A render with nothing new still lets the recent pieces finish fading.
    expect(arrivals.update(10, 1100)).toEqual([{ len: 6, age: 50 }, { len: 4, age: 100 }]);
    expect(arrivals.update(10, 1050 + FRESH_MS)).toEqual([]);
  });

  it("does not fade text that was there before", () => {
    const arrivals = createArrivals(500);
    expect(arrivals.update(500, 0)).toEqual([]);
    expect(arrivals.update(503, 10)).toEqual([{ len: 3, age: 0 }]);
    arrivals.reset(20);
    expect(arrivals.update(20, 20)).toEqual([]);
  });

  it("wraps the pieces from the end, each continuing its own fade", () => {
    expect(freshText("这个工作区结构清晰", [{ len: 2, age: 0 }, { len: 3, age: 40 }], esc)).toBe(
      '这个工作<span class="pg-fresh" style="animation-delay:-40ms">区结构</span><span class="pg-fresh" style="animation-delay:-0ms">清晰</span>',
    );
    // A piece longer than this text belongs partly to the text before it.
    expect(freshText("ab", [{ len: 5, age: 0 }], esc)).toBe('<span class="pg-fresh" style="animation-delay:-0ms">ab</span>');
    expect(freshText("a<b", [{ len: 1, age: 0 }], esc)).toBe('a&lt;<span class="pg-fresh" style="animation-delay:-0ms">b</span>');
  });

  it("never splits an emoji between two spans", () => {
    const html = freshText("好😀", [{ len: 1, age: 0 }], esc);
    expect(html).toBe('好<span class="pg-fresh" style="animation-delay:-0ms">😀</span>');
  });
});
