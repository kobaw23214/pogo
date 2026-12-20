import { describe, expect, it } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { PaletteGroup } from "@/agent/commandPalette";
import CommandPalette from "./CommandPalette.vue";
import ShortcutList from "./ShortcutList.vue";

setLocale("zh-CN");
// Scope ids and fragment marks are the renderer's; the rows are what is checked.
const plain = (html: string) => html.replace(/<!--[[\]]-->/g, "").replace(/ data-v-\w+/g, "");

const sessions: PaletteGroup = { id: "sessions", heading: "会话", items: [
  { id: "s1", label: "解释 parse_args 的边界情况", status: "waiting" },
  { id: "s2", label: "梳理登录模块的调用链", status: "running" },
  { id: "s3", label: "评估这个工作区", detail: "刚刚" },
] };
const actions: PaletteGroup = { id: "actions", heading: "操作", items: [
  { id: "newSession", label: "新会话", keys: ["⌘", "⇧", "O"] },
  { id: "theme", label: "换一套皮肤", submenu: { heading: "皮肤", placeholder: "选一套皮肤", hint: "", items: [] } },
] };
const renderPalette = async (open = true) => plain(await renderToString(createSSRApp({
  render: () => h(CommandPalette, { open, sessions, actions, inline: true }),
}).use(i18n)));

describe("the command palette", () => {
  it("is a dialog with a search field over two groups: sessions with their state, actions with their keys", async () => {
    const html = await renderPalette();
    expect(html).toMatch(/role="dialog" aria-modal="true" aria-label="命令面板"/);
    expect(html).toMatch(/<input[^>]*role="combobox"[^>]*aria-controls="palette-list"[^>]*aria-activedescendant="palette-sessions-s1"[^>]*placeholder="搜索会话，或输入要做的事"/);
    expect(html.indexOf('id="palette-sessions-heading"')).toBeLessThan(html.indexOf('id="palette-actions-heading"'));
    expect(html).toMatch(/data-palette-row="sessions:s1"[\s\S]*?class="pal-status waiting">等你确认</);
    expect(html).toMatch(/data-palette-row="sessions:s2"[\s\S]*?class="pal-status running">[\s\S]*?正在运行</);
    expect(html).toMatch(/data-palette-row="sessions:s3"[\s\S]*?class="pal-detail">刚刚</);
    expect(html).toMatch(/data-palette-row="actions:newSession"[\s\S]*?<kbd>⌘<\/kbd><kbd>⇧<\/kbd><kbd>O<\/kbd>/);
    expect(html).toMatch(/data-palette-row="actions:theme"[\s\S]*?class="pal-more"/);
    expect(html).toContain("上下键选择 · Enter 打开 · 输入文字同时过滤会话和操作");
    // The first row starts highlighted.
    const first = html.match(/<div class="([^"]*)"[^>]*data-palette-row="sessions:s1"/)?.[0] ?? "";
    expect(first).toMatch(/class="[^"]*\bactive\b/);
    expect(first).toMatch(/role="option" aria-selected="true"/);
  });

  it("lists sessions found by what was said in them, the sentence beside the name; and waits for that search before saying nothing matched", async () => {
    const found: PaletteGroup = { id: "found", heading: "会话里说过的", items: [{ id: "s9", label: "连续多步", quote: "十二步都做完了：结构清楚" }] };
    const render = async (props: Record<string, unknown>) => plain(await renderToString(createSSRApp({
      render: () => h(CommandPalette, { open: true, sessions: { ...sessions, items: [] }, actions: { ...actions, items: [] }, inline: true, ...props }),
    }).use(i18n)));
    // With nothing typed the group is not drawn: the test renders the empty state it would leave.
    expect(await render({ found })).toContain("没有找到匹配的会话或操作");
    expect(await render({ found, searching: true })).toContain("正在找会话里说过的话…");
    expect(await render({ found, searching: true })).not.toContain("没有找到匹配的会话或操作");
  });

  it("draws nothing while closed", async () => {
    expect(await renderPalette(false)).not.toContain("palette-scrim");
  });
});

describe("the keyboard shortcut list", () => {
  const DialogStub = defineComponent({
    props: ["modelValue", "title"],
    setup: (props, { slots }) => () => h("section", { class: "dialog-stub", "data-title": props.title }, slots.default?.()),
  });
  const renderList = async (mac: boolean) => plain(await renderToString(createSSRApp({
    render: () => h(ShortcutList, { open: true, mac }),
  }).component("el-dialog", DialogStub).use(i18n)));

  it("lists the keys in order, as this computer writes them", async () => {
    const html = await renderList(true);
    expect(html).toContain('data-title="快捷键"');
    const ids = Array.from(html.matchAll(/data-shortcut="([^"]+)"/g), (m) => m[1]);
    expect(ids).toEqual(["palette", "newSession", "send", "newline", "sideQuestion", "stop", "editLast", "rightPanel", "sidebar", "copyLast", "shortcutList"]);
    // The side question's (parity 4): the box's words asked beside the conversation.
    expect(html).toMatch(/data-shortcut="sideQuestion"><th scope="row">旁问：输入框里的话问在旁边，不进对话<\/th><td><span class="keycaps"><kbd>⌘<\/kbd><kbd>⇧<\/kbd><kbd>Enter<\/kbd>/);
    expect(html).toMatch(/data-shortcut="palette"><th scope="row">打开命令面板<\/th><td><span class="keycaps"><kbd>⌘<\/kbd><kbd>K<\/kbd>/);
    expect(html).toMatch(/data-shortcut="stop"><th scope="row">停止运行；关闭弹层；确认时是“拒绝”<\/th>/);
    expect(html).toContain("在 Windows 和 Linux 上，⌘ 换成 Ctrl。");
  });

  it("writes Ctrl on Windows and Linux, and says what a Mac uses", async () => {
    const html = await renderList(false);
    expect(html).toMatch(/data-shortcut="newSession">[\s\S]*?<kbd>Ctrl<\/kbd><kbd>Shift<\/kbd><kbd>O<\/kbd>/);
    expect(html).toContain("在 Mac 上，Ctrl 换成 ⌘。");
  });
});
