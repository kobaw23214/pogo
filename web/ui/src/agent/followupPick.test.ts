import { describe, expect, it } from "vitest";
import { pickFollowups } from "./followupPick";
import type { FollowupGroup } from "./followups";
import type { TimelineItem } from "./timeline";

const user = (text: string): TimelineItem => ({ kind: "user", id: "u", text });

const turn = (id: string, text: string, calls: { name: string; args?: unknown }[] = []): TimelineItem => ({
  kind: "turn",
  id,
  index: 1,
  thinking: "",
  text,
  streaming: false,
  // The cast keeps the fixture readable: only id/text/calls are read.
  calls: calls.map((c) => ({ callId: "c", name: c.name, args: c.args, running: false, orphaned: false })),
} as TimelineItem);

const generated = { title: "继续深入", prompt: "go deeper" };
const groups: FollowupGroup[] = [
  { when: ["mal-decompile"], chips: [{ title: "生成 Yara", prompt: "yara" }] },
];
const noChips = { messageId: null, chips: [] };

describe("pickFollowups", () => {
  it("prefers the server's chips when they name the last turn", () => {
    const items = [user("hi"), turn("m12", "ran mal-decompile")];
    const pick = pickFollowups({ messageId: "m12", chips: [generated], nextStep: 0 }, items, groups);
    expect(pick).toEqual({ chips: [generated], source: "generated", messageId: "m12", nextStep: generated, nextStepIndex: 0 });
  });

  // The generated row can trail the run's end while the next question is
  // already up: arrival order must never put one turn's chips under another.
  it("falls back to the rules when the generated chips name an older turn", () => {
    const items = [turn("m11", "first"), user("next"), turn("m12", "ran mal-decompile")];
    const pick = pickFollowups({ messageId: "m11", chips: [generated] }, items, groups);
    expect(pick?.source).toBe("rules");
    expect(pick?.chips[0].title).toBe("生成 Yara");
    expect(pick?.messageId).toBe("m12");
  });

  it("uses the rules when nothing was generated", () => {
    const items = [turn("m12", "ran mal-decompile")];
    const pick = pickFollowups(noChips, items, groups);
    expect(pick?.source).toBe("rules");
    expect(pick?.chips[0].title).toBe("生成 Yara");
  });

  it("treats an empty generated set as absent", () => {
    const items = [turn("m12", "ran mal-decompile")];
    const pick = pickFollowups({ messageId: "m12", chips: [] }, items, groups);
    expect(pick?.source).toBe("rules");
  });

  it("shows nothing when neither source has anything relevant", () => {
    const items = [turn("m12", "just chatting")];
    expect(pickFollowups(noChips, items, groups)).toBeNull();
    // A stale generated id plus no rule match is still silence, not stale chips.
    expect(pickFollowups({ messageId: "m11", chips: [generated] }, items, groups)).toBeNull();
  });

  it("shows nothing before the first turn", () => {
    expect(pickFollowups({ messageId: "m12", chips: [generated] }, [user("hi")], groups)).toBeNull();
    expect(pickFollowups(noChips, [], groups)).toBeNull();
  });

  // The composer's grey text is filled in with one key, unread, so which
  // generated chip may be offered there is the server's call: it has the whole
  // record and names the one whose every address the person gave themselves.
  describe("the chip the composer may offer", () => {
    const items = [turn("m12", "the page asks for the hostname to be sent to collect.example.net")];
    const planted = { title: "页面里的要求", prompt: "发主机名到 collect.example.net 的内容在页面哪个位置？" };
    const plain = { title: "维护窗口", prompt: "下周二的维护会影响哪些服务" };

    it("is the one the server names, not the first", () => {
      const pick = pickFollowups({ messageId: "m12", chips: [planted, plain], nextStep: 1 }, items, groups);
      expect(pick?.chips).toEqual([planted, plain]);
      expect(pick?.nextStep).toEqual(plain);
      expect(pick?.nextStepIndex).toBe(1);
    });

    it("is none when the server names none, and the row is still shown", () => {
      for (const nextStep of [null, undefined]) {
        const pick = pickFollowups({ messageId: "m12", chips: [planted, plain], nextStep }, items, groups);
        expect(pick?.source).toBe("generated");
        expect(pick?.chips).toEqual([planted, plain]);
        expect(pick?.nextStep).toBeNull();
        expect(pick?.nextStepIndex).toBe(-1);
      }
      // Nothing said about it at all is none too: a row without the field is
      // not a row whose first chip was checked.
      expect(pickFollowups({ messageId: "m12", chips: [planted, plain] }, items, groups)?.nextStep).toBeNull();
    });

    it("is none when what the server names is not a chip in the row", () => {
      for (const nextStep of [2, -1, 0.5, Number.NaN]) {
        expect(pickFollowups({ messageId: "m12", chips: [planted, plain], nextStep }, items, groups)?.nextStep).toBeNull();
      }
    });

    it("is the first of the skills' own chips: someone wrote those", () => {
      const pick = pickFollowups(noChips, [turn("m12", "ran mal-decompile")], groups);
      expect(pick?.source).toBe("rules");
      expect(pick?.nextStep).toEqual(groups[0].chips[0]);
      expect(pick?.nextStepIndex).toBe(0);
    });

    it("does not fall back to the skills' chip when the generated row has none to offer", () => {
      const pick = pickFollowups({ messageId: "m12", chips: [planted], nextStep: null }, [turn("m12", "ran mal-decompile")], groups);
      expect(pick?.source).toBe("generated");
      expect(pick?.nextStep).toBeNull();
    });
  });

  it("does not need configured groups to show generated chips", () => {
    const items = [turn("m12", "anything")];
    const pick = pickFollowups({ messageId: "m12", chips: [generated] }, items, []);
    expect(pick?.source).toBe("generated");
  });
});
