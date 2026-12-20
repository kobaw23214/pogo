import { beforeEach, describe, expect, it } from "vitest";
import { i18n, setLocale } from "@/i18n";
import { agentDeleteRows } from "./agentDeleteRows";
import type { AgentDeletePreview } from "./platformTypes";

const empty: AgentDeletePreview = {
  sessions_mine: 0, sessions_others: 0, accounts_others: 0, workflows: 0, schedules: 0, sentinels: 0,
  web_services: [], web_services_others: 0, rooms_dissolved: 0, rooms_left: 0, rooms: [], folder_bytes: 0, folder_files: 0,
};
const full: AgentDeletePreview = {
  sessions_mine: 3, sessions_others: 4, accounts_others: 2, workflows: 1, schedules: 2, sentinels: 1,
  web_services: [{ id: "wu_1", name: "周报站点" }], web_services_others: 1,
  rooms_dissolved: 1, rooms_left: 2, rooms: [{ title: "产品群", dissolve: true }], folder_bytes: 12_800, folder_files: 5,
};
const rows = (p: AgentDeletePreview, locale: string) =>
  agentDeleteRows(p, (key, named, plural) => i18n.global.t(key, named ?? {}, plural ?? 1), locale).map(r => [r.label, r.value, r.note ?? ""].join(" | "));

describe("the delete dialog's list", () => {
  beforeEach(() => setLocale("zh-CN"));

  it("says only what there is", () => {
    expect(rows(empty, "zh-CN")).toEqual([]);
    expect(rows({ ...empty, schedules: 1 }, "zh-CN")).toEqual(["定时任务 | 1 | "]);
  });

  it("counts other accounts' things and names only the caller's", async () => {
    expect(rows(full, "zh-CN")).toEqual([
      "我的会话 | 3 | ",
      "别的账号的会话 | 4 | 来自 2 个账号",
      "工作流 | 1 | 连同运行记录和产物",
      "定时任务 | 2 | ",
      "哨兵 | 1 | ",
      "常驻 Web 服务 | 2 | 周报站点和别的账号的 1 个 · 连同数据",
      "群聊 | 解散 1 个 · 移出 2 个 | 产品群",
      "Agent 文件夹 | 13 KB，5 个文件 | ",
    ]);
    await setLocale("en");
    expect(rows({ ...full, accounts_others: 1, folder_files: 1, folder_partial: true }, "en")).toEqual([
      "My conversations | 3 | ",
      "Other accounts’ conversations | 4 | from 1 account",
      "Workflows | 1 | with their runs and outputs",
      "Scheduled tasks | 2 | ",
      "Sentinels | 1 | ",
      "Standing Web services | 2 | 周报站点 and 1 of another account · with their data",
      "Group chats | 1 disbanded · left 2 | 产品群",
      "Agent folder | at least 13 KB, 1 file | ",
    ]);
  });
});
