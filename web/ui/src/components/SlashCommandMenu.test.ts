import { describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import SlashCommandMenu from "./SlashCommandMenu.vue";
import { composerSuggestions } from "@/agent/composerSuggestions";

vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key }) }));
// Member faces read the avatar index, which needs the API client: none here.
vi.mock("@/agent/avatars", () => ({ avatarSrc: () => null, loadAvatars: async () => {} }));

describe("MCP slash menu", () => {
  it("shows DSH tools apart from MCP, retaining the public package name", async () => {
    const methods = [{ server: "plugin-short", plugin_id: "@team/video", name: "video_probe", description: "Read video metadata" }];
    const entry = { label: "DSH", description: "Pick a plugin" };
    const render = (text: string) => renderToString(createSSRApp({ render: () => h(SlashCommandMenu, {
      id: "picker", items: composerSuggestions(text, [], [], entry, methods, entry, entry), selectedId: null,
    }) }));
    expect(await render("/")).toContain('data-kind="plugin-entry"');
    const html = await render("/plugin:");
    expect(html).toContain('id="picker-plugins-heading"');
    expect(html).not.toContain("video_probe");
    expect(html).toContain("agentView.commands.pluginAuto");
    expect(html).toContain('class="plugin-methods"');
    expect(html).toContain('aria-keyshortcuts="ArrowRight"');
    const nested = await render("/plugin:@team/video/");
    expect(nested).toContain("video_probe");
    expect(nested).not.toContain('class="plugin-methods"');
    expect(html).toContain("@team/video");
    expect(html).not.toContain("plugin-short");
    expect(html).not.toContain('id="picker-mcp-heading"');
  });

  it("gives methods their own group and retains a qualified, escaped name", async () => {
    const items = composerSuggestions("/mcp:", [], [], { label: "skill", description: "" }, [
      { server: "docs", name: "search<draft>", description: "Search drafts" },
    ]);
    const html = await renderToString(createSSRApp({ render: () => h(SlashCommandMenu, { id: "methods", items, selectedId: items[0].id }) }));
    expect(html).toContain('id="methods-mcp-heading"');
    expect(html).toContain("agentView.commands.mcpGroup");
    expect(html).not.toContain("agentView.commands.skillsGroup");
    expect(html).toContain("docs/search&lt;draft&gt;");
    expect(html).toContain('aria-selected="true"');
    expect(html).toContain('role="option"');
    expect(html).toContain("Search drafts");
  });

  it("keeps rendered groups in keyboard traversal order", async () => {
    const items = composerSuggestions("/", [{ name: "/compact", label: "Compact", description: "" }], [
      { name: "office", description: "Office", source: "embedded" },
    ], { label: "Skill", description: "" }, [], { label: "MCP", description: "" });
    const html = await renderToString(createSSRApp({ render: () => h(SlashCommandMenu, { id: "all", items, selectedId: null }) }));
    const rendered = Array.from(html.matchAll(/id="all-([^" ]+)"[^>]*role="option"/g), match => match[1]);
    expect(rendered).toEqual(items.map(item => item.id));
  });

  it("gives /btw the side question's mark, and leaves the context ring to /compact", async () => {
    const items = composerSuggestions("/", [
      { name: "/compact", label: "Compact", description: "" },
      { name: "/btw", label: "Side question", description: "Ask about this conversation without adding to it" },
    ], [], { label: "Skill", description: "" });
    const html = await renderToString(createSSRApp({ render: () => h(SlashCommandMenu, { id: "c", items, selectedId: null, contextPercent: 40 }) }));
    const row = (id: string) => {
      const start = html.lastIndexOf("<button", html.indexOf(`id="c-${id}"`));
      return html.slice(start, html.indexOf("</button>", start));
    };
    expect(row("command-compact")).toContain("command-token-icon");
    expect(row("command-btw")).not.toContain("command-token-icon");
    expect(row("command-btw")).toContain('viewBox="0 0 24 24"');
    expect(row("command-btw")).toContain("Side question");
    expect(row("command-btw")).toContain("/btw");
  });
});

describe("@ mention menu", () => {
  it("lists the room's Agents and its members in two groups, like Skills and MCP", async () => {
    const items = [
      { id: "mention-agent-w", kind: "mention" as const, mentionKind: "agent" as const, label: "写作", value: "@写作 ", description: "" },
      { id: "mention-member-t", kind: "mention" as const, mentionKind: "member" as const, label: "test1", value: "@test1 ", description: "" },
    ];
    const html = await renderToString(createSSRApp({ render: () => h(SlashCommandMenu, { id: "at", items, selectedId: null }) }));
    expect(html).toContain('id="at-mention-agents-heading"');
    expect(html).toContain('id="at-mention-members-heading"');
    expect(html.indexOf("rooms.mentionAgents")).toBeLessThan(html.indexOf("rooms.mentionMembers"));
    expect(html).toMatch(/mention-agent[^>]*><svg[^>]*agent-mention-icon/);
  });

  it("puts the viewer's own Agent first, then other people's Agents, then the people", async () => {
    const items = [
      { id: "mention-agent-mine", kind: "mention" as const, mentionKind: "agent" as const, mentionMember: "admin", mentionMine: true, label: "admin的Agent", value: "@admin的Agent ", description: "" },
      { id: "mention-agent-t", kind: "mention" as const, mentionKind: "agent" as const, mentionMember: "test1", label: "test1的Agent", value: "@test1的Agent ", description: "" },
      { id: "mention-member-t", kind: "mention" as const, mentionKind: "member" as const, label: "test1", value: "@test1 ", description: "" },
    ];
    const html = await renderToString(createSSRApp({ render: () => h(SlashCommandMenu, { id: "at", items, selectedId: null }) }));
    const mine = html.indexOf('id="at-mention-mine-heading"'), others = html.indexOf('id="at-mention-agents-heading"'), people = html.indexOf('id="at-mention-members-heading"');
    expect(mine).toBeGreaterThan(-1);
    expect(mine).toBeLessThan(others);
    expect(others).toBeLessThan(people);
    expect(html.indexOf('id="at-mention-agent-mine"')).toBeLessThan(others);
    expect(html.indexOf('id="at-mention-agent-t"')).toBeGreaterThan(others);
  });
});


describe("the / menu rows (ui-details 23)", () => {
  // The server render keeps fragment marks and scope ids; the rows are what is checked.
  const plain = async (props: Record<string, unknown>) => (await renderToString(createSSRApp({ render: () => h(SlashCommandMenu, props as never) })))
    .replace(/<!--[\[\]]-->/g, "").replace(/ data-v-\w+/g, "");
  const all = () => composerSuggestions("/", [{ name: "/compact", label: "压缩对话", description: "把前面的对话收成摘要" }], [
    { name: "office", description: "在 Pogo 内置在线 Office 中读取、编辑和保存 Word/Excel……", source: "embedded" },
    { name: "team-notes", description: "Our own skill", source: "workspace" },
  ], { label: "Skill", description: "" }, [], { label: "MCP", description: "" });

  it("heads the commands with a name, says a built-in Skill in a few words, and shows at the right how a command is written", async () => {
    const html = await plain({ id: "m", items: all(), selectedId: null });
    expect(html).toContain('id="m-commands-heading" class="group-heading"');
    expect(html).toContain("agentView.commands.commandsGroup");
    expect(html).toContain("agentView.commands.skillBlurbs.office");
    expect(html).not.toContain("内置在线 Office");
    expect(html).toContain("Our own skill");
    expect(html).toMatch(/class="suggestion-trailing code"[^>]*>\/compact</);
    expect(html).toMatch(/class="suggestion-trailing"[^>]*>agentView\.commands\.builtin</);
    expect(html).toMatch(/class="suggestion-trailing"[^>]*>agentView\.commands\.external</);
    expect(html).not.toContain("<kbd");
  });

  it("marks what was typed and drops the group names while filtering", async () => {
    const items = composerSuggestions("/we", [], [
      { name: "web-development", description: "", source: "embedded" },
      { name: "web-drawing", description: "", source: "embedded" },
    ], { label: "Skill", description: "" });
    const html = await plain({ id: "f", items, selectedId: items[0].id, query: "we" });
    expect(html).toContain('<b class="hit">we</b>b-development');
    expect(html).toContain('<b class="hit">we</b>b-drawing');
    expect(html).toMatch(/id="f-skills-heading" class="visually-hidden group-heading"/);
  });

  it("keeps the @ groups named while filtering", async () => {
    const items = [{ id: "mention-member-t", kind: "mention" as const, mentionKind: "member" as const, label: "test1", value: "@test1 ", description: "" }];
    const html = await plain({ id: "at", items, selectedId: null, query: "te" });
    expect(html).toContain('id="at-mention-members-heading" class="group-heading"');
    expect(html).not.toContain("visually-hidden");
  });
});
