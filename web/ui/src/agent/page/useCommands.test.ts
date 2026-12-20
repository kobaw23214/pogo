import { ref } from "vue";
import { describe, expect, it, vi } from "vitest";
import { useCommands } from "./useCommands";

// /btw among the commands (parity 4): what follows it is a question asked on
// the side; the commands say so where a side question cannot be asked.

const COMMANDS = [
  { name: "/compact", labelKey: "agentView.commands.compactName", hintKey: "agentView.commands.compact", noAbbrev: true },
  { name: "/btw", labelKey: "sideQuestion.menu", hintKey: "sideQuestion.menuDescription", noChip: true },
  { name: "/report", labelKey: "superAssistant.reportMenu", hintKey: "superAssistant.reportMenuDescription", noAbbrev: true, noChip: true, aliases: ["/报表"] },
];

function commands(opts: { sideQuestion?: boolean; asked?: boolean; superAgent?: boolean; room?: boolean } = {}) {
  const page = {
    current: ref<string | null>("s1"),
    pendingWorkspace: ref<string | null>(null),
    draftPolicyMode: ref("ask"),
    stream: { policy: ref({ mode: "ask" }), live: ref({ pending_user_inputs: [] }), undelivered: ref<string[]>([]) },
    immersiveAttention: ref(false),
    studioEntryLoading: ref(false),
    COMMANDS,
    resolveCommand: (word: string) => COMMANDS.find((c) => c.name === word)?.name ?? null,
    showFlash: vi.fn(),
    unsupported: vi.fn(),
    t: (key: string, values?: Record<string, unknown>) => (values ? `${key} ${JSON.stringify(values)}` : key),
    sideQuestionAvailable: ref(opts.sideQuestion ?? true),
    askSideFromSlash: vi.fn(() => opts.sideQuestion ?? true),
    superAgent: ref(opts.superAgent ?? false),
    currentRoomBrief: ref(opts.room ? { id: "r1" } : null),
    roomViewer: ref(false),
  };
  const api = useCommands(page as unknown as Parameters<typeof useCommands>[0]);
  return { page, api };
}

describe("/btw", () => {
  it("asks what follows it on the side, every line of it", async () => {
    const { page, api } = commands();
    await api.runCommand("/btw 现在做到哪了？\n改了哪些文件？");
    expect(page.askSideFromSlash).toHaveBeenCalledWith("现在做到哪了？\n改了哪些文件？");
    expect(page.showFlash).not.toHaveBeenCalled();
  });

  it("alone, opens the side question", async () => {
    const { page, api } = commands();
    await api.runCommand("/btw");
    expect(page.askSideFromSlash).toHaveBeenCalledWith("");
  });

  it("says where it works when it cannot be asked here", async () => {
    const { page, api } = commands({ sideQuestion: false });
    await api.runCommand("/btw 现在做到哪了？");
    expect(page.showFlash).toHaveBeenCalledWith("sideQuestion.slashElsewhere", "error");
  });

  it("is named with the commands only where it works", async () => {
    const here = commands();
    await here.api.runCommand("/");
    expect(here.page.showFlash).toHaveBeenCalledWith("/compact  /btw", "error");
    const room = commands({ sideQuestion: false });
    await room.api.runCommand("/");
    expect(room.page.showFlash).toHaveBeenCalledWith("/compact", "error");
  });
});

// /report (agent/workReport.ts) is sent as a request on the account's own
// assistant page and never run as a command; it reaches the commands only
// where it is not offered.
describe("/report", () => {
  it("is named with the commands on the account's own assistant page only", async () => {
    const mine = commands({ superAgent: true });
    await mine.api.runCommand("/");
    expect(mine.page.showFlash).toHaveBeenCalledWith("/compact  /btw  /report", "error");
    const inRoom = commands({ superAgent: true, room: true, sideQuestion: false });
    await inRoom.api.runCommand("/");
    expect(inRoom.page.showFlash).toHaveBeenCalledWith("/compact", "error");
  });

  it("says where it works when typed elsewhere, by its name or its alias", async () => {
    for (const line of ["/report week", "/报表 本周"]) {
      const elsewhere = commands();
      await elsewhere.api.runCommand(line);
      expect(elsewhere.page.showFlash).toHaveBeenCalledWith("superAssistant.reportElsewhere", "error");
    }
    // The brief became part of the report (2026-12-04): /brief is no command at all.
    for (const line of ["/brief", "/简报 只看失败的"]) {
      const elsewhere = commands({ superAgent: true });
      await elsewhere.api.runCommand(line);
      expect(elsewhere.page.showFlash).toHaveBeenCalledWith(`agentView.flash.unknownCommand ${JSON.stringify({ cmd: line.split(" ")[0] })}`, "error");
    }
  });
});
