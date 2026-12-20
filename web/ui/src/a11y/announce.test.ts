import { describe, expect, it } from "vitest";
import { REPEAT_MS, createAnnouncer } from "./announce";

function harness() {
  let time = 0;
  const said: { text: string; now: boolean }[] = [];
  const announcer = createAnnouncer({ write: (text, now) => said.push({ text, now }) }, { now: () => time });
  return { announcer, said, wait: (ms: number) => (time += ms) };
}

describe("the page's one voice", () => {
  it("says a status politely unless told it cannot wait", () => {
    const { announcer, said } = harness();
    announcer.say("已完成，用了 16 秒");
    announcer.say("等你确认：运行 npm test。Enter 允许，Esc 拒绝", { now: true });
    expect(said).toEqual([
      { text: "已完成，用了 16 秒", now: false },
      { text: "等你确认：运行 npm test。Enter 允许，Esc 拒绝", now: true },
    ]);
  });

  it("says the same words once, whoever asks, until a while has passed", () => {
    const { announcer, said, wait } = harness();
    expect(announcer.say("正在运行")).toBe(true);
    wait(500);
    expect(announcer.say("  正在运行 ")).toBe(false);
    wait(REPEAT_MS);
    expect(announcer.say("正在运行")).toBe(true);
    expect(said.map((s) => s.text)).toEqual(["正在运行", "正在运行"]);
  });

  it("says the same words again for another conversation, once told", () => {
    const { announcer, said, wait } = harness();
    announcer.say("正在运行");
    wait(500);
    announcer.forget();
    expect(announcer.say("正在运行")).toBe(true);
    expect(said.map((s) => s.text)).toEqual(["正在运行", "正在运行"]);
  });

  it("says different words one after another", () => {
    const { announcer, said } = harness();
    announcer.say("正在运行");
    announcer.say("已完成");
    announcer.say("正在运行");
    expect(said.map((s) => s.text)).toEqual(["正在运行", "已完成", "正在运行"]);
  });

  it("says nothing for nothing", () => {
    const { announcer, said } = harness();
    expect(announcer.say("   ")).toBe(false);
    expect(said).toEqual([]);
  });
});
