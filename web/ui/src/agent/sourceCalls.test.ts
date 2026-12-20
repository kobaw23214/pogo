import { describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import type { CiteSource } from "@/api/types";
import { summarizeSource } from "./citeSummary";
import { callsById, sourceCallTitle, type SourceCallLookup } from "./sourceCalls";
import type { TimelineCall } from "./timeline";

const source = (extra: Partial<CiteSource>): CiteSource => ({
  label: "S1", type: "tool", title: "session_read", locator: "tool://session_read/c1", call_id: "c1", excerpt: "", hash: "h", ts: 1, ...extra,
});
const call = (callId: string, name: string, args: unknown): TimelineCall => ({ callId, name, args, running: false } as TimelineCall);
const lookupOf = (...calls: TimelineCall[]): SourceCallLookup => {
  const byId = callsById([{ calls }]);
  return (id) => byId.get(id);
};

describe("a tool source names what its call read", () => {
  setLocale("zh-CN");
  const lookup = lookupOf(call("c1", "session_read", { session_id: "20261118T154955Z-ead5" }));

  it("says it in the words of its step: the verb and the session it read", () => {
    const title = sourceCallTitle(source({}), lookup);
    expect(title).toContain("20261118T154955Z-ead5");
    expect(title).not.toContain("session_read");
    expect(summarizeSource(source({}), title).title).toBe(title);
    // What kind of thing it is stays on the right, as before.
    expect(summarizeSource(source({}), title).meta).toBe("工具输出");
  });

  it("keeps a title the host wrote, and falls back to the stamp without the call", () => {
    expect(sourceCallTitle(source({ title: "已保存的工具结果 · 表格" }), lookup)).toBeUndefined();
    expect(sourceCallTitle(source({ call_id: "unknown" }), lookup)).toBeUndefined();
    expect(sourceCallTitle(source({}), undefined)).toBeUndefined();
    expect(summarizeSource(source({})).title).toBe("session_read");
  });

  it("leaves files, commands and pages to their own words", () => {
    for (const type of ["file_read", "command_exec", "web_page", "search_result"]) {
      expect(sourceCallTitle(source({ type, title: "x" }), lookup), type).toBeUndefined();
    }
  });

  it("finds a call in any turn of the exchange", () => {
    const byId = callsById([{ calls: [call("a", "read", { path: "x.md" })] }, { calls: [call("b", "session_read", { session_id: "s" })] }, {}]);
    expect([...byId.keys()]).toEqual(["a", "b"]);
  });
});
