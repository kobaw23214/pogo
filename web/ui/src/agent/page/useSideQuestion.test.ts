import { nextTick, ref } from "vue";
import { describe, expect, it, vi } from "vitest";
import { useSideQuestion } from "./useSideQuestion";

// ⌘⇧Enter (parity 4): the message box's plain words are asked on the side
// instead of sent into the run; anything else only opens the side question.

function page(opts: { text?: string; messages?: number; attachments?: number; room?: boolean } = {}) {
  const state = {
    current: ref<string | null>("s1"),
    input: ref(opts.text ?? ""),
    elementPicks: ref<unknown[]>([]),
    attachments: ref<unknown[]>(Array.from({ length: opts.attachments ?? 0 }, () => ({}))),
    stream: { messages: ref<unknown[]>(Array.from({ length: opts.messages ?? 2 }, () => ({}))) },
    currentRoomBrief: ref<unknown>(opts.room ? { id: "r1" } : null),
    roomViewer: ref(false),
    composerToken: ref<unknown>(null),
    composerShortcuts: ref<unknown[]>([]),
    composerSkills: ref<unknown[]>([]),
    composerMcps: ref<unknown[]>([]),
    composerOffices: ref<unknown[]>([]),
    focusComposer: vi.fn(),
  };
  const side = useSideQuestion(state as unknown as Parameters<typeof useSideQuestion>[0]);
  const panel = { ask: vi.fn(), fill: vi.fn(), focus: vi.fn() };
  side.sideQuestionPanel.value = panel;
  return { state, side, panel };
}

const settle = async () => { await nextTick(); await nextTick(); };

describe("⌘⇧Enter", () => {
  it("asks the box's words on the side and empties the box", async () => {
    const { state, side, panel } = page({ text: "  现在做到哪了？ " });
    expect(side.askSideFromComposer()).toBe(true);
    await nextTick();
    await nextTick();
    expect(side.sideQuestionOpen.value).toBe(true);
    expect(panel.ask).toHaveBeenCalledWith("现在做到哪了？");
    expect(state.input.value).toBe("");
  });

  it("only opens the side question when the box holds more than words, a command, or nothing", async () => {
    for (const opts of [{ text: "看看这个文件", attachments: 1 }, { text: "/compact" }, { text: "" }]) {
      const { state, side, panel } = page(opts);
      side.askSideFromComposer();
      await nextTick();
      await nextTick();
      expect(side.sideQuestionOpen.value).toBe(true);
      expect(panel.ask).not.toHaveBeenCalled();
      expect(panel.focus).toHaveBeenCalled();
      expect(state.input.value).toBe(opts.text);
    }
  });

  it("leaves a first message where it is: a conversation with nothing said has nothing to ask about", async () => {
    const { state, side, panel } = page({ text: "帮我看看这个仓库", messages: 0 });
    side.askSideFromComposer();
    await nextTick();
    await nextTick();
    expect(panel.ask).not.toHaveBeenCalled();
    expect(state.input.value).toBe("帮我看看这个仓库");
  });

  it("does nothing in a group conversation, which has no single owner to ask", () => {
    const { side, panel } = page({ text: "现在做到哪了？", room: true });
    expect(side.askSideFromComposer()).toBe(false);
    expect(side.sideQuestionOpen.value).toBe(false);
    expect(panel.ask).not.toHaveBeenCalled();
  });

  it("keeps a draft holding a file in the box, not in the side question's field", async () => {
    const { side, panel } = page({ text: "看看这个文件", attachments: 1 });
    side.askSideFromComposer();
    await settle();
    expect(panel.fill).not.toHaveBeenCalled();
  });

  it("closes with another conversation, and gives the keyboard back to the box", async () => {
    const { state, side } = page({ text: "" });
    await side.openSideQuestion();
    expect(side.sideQuestionOpen.value).toBe(true);
    state.current.value = "s2";
    await nextTick();
    expect(side.sideQuestionOpen.value).toBe(false);
    await nextTick();
    await nextTick();
    expect(state.focusComposer).toHaveBeenCalled();
  });
});

// /btw, typed in the box: the command's words have already left it (useSend
// empties the box before a command runs); what follows /btw is the question.
describe("/btw", () => {
  it("asks the words after it on the side", async () => {
    const { side, panel } = page();
    expect(side.askSideFromSlash("现在做到哪了？")).toBe(true);
    await settle();
    expect(side.sideQuestionOpen.value).toBe(true);
    expect(panel.ask).toHaveBeenCalledWith("现在做到哪了？");
    expect(panel.fill).not.toHaveBeenCalled();
    expect(panel.focus).toHaveBeenCalled();
  });

  it("alone, opens the side question", async () => {
    const { side, panel } = page();
    expect(side.askSideFromSlash("")).toBe(true);
    await settle();
    expect(side.sideQuestionOpen.value).toBe(true);
    expect(panel.ask).not.toHaveBeenCalled();
    expect(panel.fill).not.toHaveBeenCalled();
    expect(panel.focus).toHaveBeenCalled();
  });

  it("leaves the question in the side question's field when the box held a file, or nothing has been said", async () => {
    for (const opts of [{ attachments: 1 }, { messages: 0 }]) {
      const { side, panel } = page(opts);
      expect(side.askSideFromSlash("现在做到哪了？")).toBe(true);
      await settle();
      expect(side.sideQuestionOpen.value).toBe(true);
      expect(panel.ask).not.toHaveBeenCalled();
      expect(panel.fill).toHaveBeenCalledWith("现在做到哪了？");
    }
  });

  it("is refused in a group conversation, for the commands to say so", () => {
    const { side, panel } = page({ room: true });
    expect(side.askSideFromSlash("现在做到哪了？")).toBe(false);
    expect(side.sideQuestionOpen.value).toBe(false);
    expect(panel.ask).not.toHaveBeenCalled();
    expect(panel.fill).not.toHaveBeenCalled();
  });
});
