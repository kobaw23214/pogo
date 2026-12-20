import { afterEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, ref } from "vue";
import type { McpServerGroup, ToolCatalogEntry } from "@/api/types";
import { renderWithWords, textOf } from "@/components/markupTesting";
import { setLocale } from "@/i18n";
import ToolRow from "@/components/tools/ToolRow.vue";
import { useMcpToolCatalog } from "./useMcpToolCatalog";

const get = vi.hoisted(() => vi.fn());
vi.mock("@/api/client", () => ({ api: { mcpServerTools: get } }));
const tool: ToolCatalogEntry = {
  name: "inspect", wire_name: "mcp_fixture_inspect", title: "查看记录", description: "返回已保存的记录 <b>test</b>",
  input_schema: { type: "object", required: ["record_id"], properties: {
    record_id: { type: ["integer", "null"], description: "记录编号" },
  } },
  read_only: true,
};
const snapshot = (name: string, tools = [tool]): McpServerGroup => ({ name, state: "connected", tools });

const scopes: ReturnType<typeof effectScope>[] = [];
function setup() {
  const scope = effectScope();
  scopes.push(scope);
  const server = ref("");
  return { server, ...scope.run(() => useMcpToolCatalog(server))! };
}

afterEach(() => {
  scopes.splice(0).forEach(scope => scope.stop());
  get.mockReset();
});

describe("MCP connection tool catalog", () => {
  it("reads only on demand, discards outdated catalogs, and filters locally", async () => {
    const c = setup();
    expect(get).not.toHaveBeenCalled();
    let resolve!: (snapshot: McpServerGroup) => void;
    get.mockImplementationOnce(() => new Promise<McpServerGroup>(done => { resolve = done; }));
    c.server.value = "slow";
    await nextTick();
    const signal = get.mock.calls[0][1] as AbortSignal;
    get.mockResolvedValueOnce(snapshot("fast"));
    c.server.value = "fast";
    await nextTick();
    resolve(snapshot("slow", []));
    await nextTick();
    expect(signal.aborted).toBe(true);
    expect(c.group.value?.name).toBe("fast");
    for (const q of ["InsPect", " 查看 ", "已保存", "record_ID", "mcp_fixture"]) {
      c.query.value = q;
      expect(c.filtered.value).toEqual([tool]);
    }
    c.query.value = "absent";
    expect(c.filtered.value).toEqual([]);
    c.server.value = "";
    await nextTick();
    expect(get).toHaveBeenCalledTimes(2);
  });

  it("distinguishes failure, a mismatched catalog, and a connected server with no tools", async () => {
    const c = setup();
    get.mockRejectedValueOnce(new Error("HTTP 503")).mockResolvedValueOnce(snapshot("wrong")).mockResolvedValueOnce(snapshot("events", []));
    c.server.value = "events";
    await nextTick();
    await nextTick();
    expect(c.failed.value).toBe(true);
    c.retry();
    await nextTick();
    await nextTick();
    expect(c.failed.value).toBe(true);
    expect(c.group.value).toBeUndefined();
    c.retry();
    await nextTick();
    await nextTick();
    expect(c.failed.value).toBe(false);
    expect(c.group.value?.tools).toEqual([]);
  });

  it("renders escaped full descriptions, both tool names and required parameters", async () => {
    await setLocale("zh-CN");
    const html = await renderWithWords(ToolRow, { tool, catalog: true });
    const text = textOf(html);
    for (const label of ["inspect", "mcp_fixture_inspect", "只读", "record_id", "integer | null", "记录编号"]) {
      expect(text).toContain(label);
    }
    expect(html).toContain('aria-expanded="false"');
    expect(html).toContain('aria-label="必填"');
    expect(html).toContain("&lt;b&gt;test&lt;/b&gt;");
    expect(html).not.toContain("<b>test</b>");
    const plain = await renderWithWords(ToolRow, { tool });
    expect(plain).not.toContain("catalog-card");
    expect(plain).not.toContain("aria-expanded");
  });
});
