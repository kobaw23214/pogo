import { describe, it, expect } from "vitest";
import { windowPlan } from "./windowCommands";
import { diveRoute } from "./routing";

describe("spoken window scopes", () => {
  it.each([
    ["呃，帮我把打开的文件夹都给关闭吧。", "closeFolders"],
    ["帮我把打开的文件夹都给关闭吧。", "closeFolders"],
    ["嗯，麻烦你把所有的文件夹窗口都关掉。", "closeFolders"],
    ["关闭所有文件夹窗口", "closeFolders"],
    ["呃，关闭所有窗口", "closeAll"],
    ["把桌面上所有的窗口都给关上吧", "closeAll"],
    ["請關上所有資料夾視窗。", "closeFolders"],
    ["把打开的窗口都给我最小化一下吧", "minimizeAll"],
    ["最小化所有文件夹窗口", "minimizeFolders"],
    ["請把所有資料夾視窗都最小化。", "minimizeFolders"],
  ])("accepts the complete request %s even after a side conversation", (q, action) => {
    expect(windowPlan(q)).toEqual({ options: [action], correction: false });
    for (const inTask of [true, false]) expect(diveRoute(q, inTask, true).kind).toBe("start");
  });
  it.each(["呃，帮我把所有的文件都最小化吧。", "帮我把所有的文件都最小化吧。", "不关了，改为最小化吧。"])("asks about an ambiguous scope: %s", q => {
    expect(windowPlan(q)?.options).toEqual(["minimizeFolders", "minimizeAll"]);
  });
  it.each(["你关完了吗", "这个可以关闭所有窗口吗？", "文件夹窗口都关完了吧。", "你关心谁", "不要关闭所有窗口",
    "除了当前窗口，其余全部关闭", "把除了第一个的所有窗口最小化", "关闭所有窗口，先保存", "关闭两个窗口",
    "把这两个文件夹窗口都关掉", "帮我把所有窗口最小化再发消息", "关闭所有聊天窗口", "输入关闭所有文件夹窗口",
    "如果把所有文件夹窗口关闭会怎么样", "请翻译“关闭所有窗口”", "把所有的文件都最小化是什么意思？",
  ])("does not infer full scope from %s", text => expect(windowPlan(text)).toBeUndefined());
});
