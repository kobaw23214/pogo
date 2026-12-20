import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { entryLabel, mainOccupant, occupancySentence, ringDash, roomKey } from "./contextWords";

beforeEach(() => { setLocale("zh-CN"); });

describe("the entry in the tool row", () => {
  it("is a bare percentage while there is room, and words once there is less", () => {
    expect(entryLabel("low", 8.2)).toBe("8%");
    expect(entryLabel("mid", 76)).toBe("上下文 76%");
    expect(entryLabel("high", 93.4)).toBe("快满了 93%");
    expect(entryLabel("low", null)).toBe("—");
  });

  it("says the same in English", () => {
    setLocale("en");
    expect([entryLabel("mid", 76), entryLabel("high", 93)]).toEqual(["Context 76%", "Nearly full 93%"]);
  });

  it("draws the ring as far as the percentage, and a sliver for anything above nothing", () => {
    expect(ringDash(50, 40)).toBe("20.00 40.00");
    expect(ringDash(0.5, 40)).toBe("1.50 40.00");
    expect(ringDash(0, 40)).toBe("0.00 40.00");
    expect(ringDash(null, 40)).toBe("0.00 40.00");
    expect(ringDash(140, 40)).toBe("40.00 40.00");
  });
});

describe("the sentence about what is using the context", () => {
  it("names what actually takes the most", () => {
    expect(mainOccupant({ overhead: 14_400, conversation: 700, tools: 300 })).toBe("overhead");
    expect(mainOccupant({ overhead: 14_400, conversation: 90_000, tools: 300 })).toBe("conversation");
    expect(mainOccupant({ overhead: 0, conversation: 0, tools: 0 })).toBeNull();
    expect(occupancySentence({ overhead: 14_400, conversation: 700, tools: 300 }, 8)).toBe("现在主要是系统与工具说明在占用，空间还很宽裕。");
    expect(occupancySentence({ overhead: 14_400, conversation: 30_000, tools: 120_000 }, 82)).toBe("现在主要是工具返回的结果在占用，空间不多了，可以压缩对话。");
  });

  it("says how much room is left in four steps", () => {
    expect([10, 50, 69.9, 70, 89, 90, 100].map(roomKey)).toEqual(["roomPlenty", "roomEnough", "roomEnough", "roomTight", "roomTight", "roomFull", "roomFull"]);
  });

  it("says only how much room there is when nothing is measured, and nothing without a reading", () => {
    expect(occupancySentence({ overhead: 0, conversation: 0, tools: 0 }, 0)).toBe("空间还很宽裕。");
    expect(occupancySentence({ overhead: 1, conversation: 0, tools: 0 }, null)).toBe("");
  });
});
