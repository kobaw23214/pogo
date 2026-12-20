import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, h, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import type { EventSettings } from "@/api/mcpEvents";
import McpEventAccess from "./McpEventAccess.vue";

const host = vi.hoisted(() => ({ settings: vi.fn(), grant: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { accounts: vi.fn() } }));
vi.mock("@/api/mcpEvents", async original => ({
  ...await original<typeof import("@/api/mcpEvents")>(), mcpEvents: host,
}));
vi.mock("vue", async original => ({
  ...await original<typeof import("vue")>(), onMounted: () => {}, useSSRContext: () => ({ modules: new Set() }),
}));
vi.mock("vue-i18n", async original => ({
  ...await original<typeof import("vue-i18n")>(),
  useI18n: () => ({ t: (key: string) => key, locale: { value: "zh-CN" } }),
}));

interface Inspector {
  settings: Ref<EventSettings | undefined>;
  username: Ref<string>;
  source: Ref<string>;
  grantSource(): void;
}
const props = { sources: ["expand-mcp"], revision: 0 };
const scopes: ReturnType<typeof effectScope>[] = [];
function setup() {
  const scope = effectScope();
  scopes.push(scope);
  return scope.run(() => (McpEventAccess as unknown as {
    setup(input: typeof props, ctx: unknown): Inspector;
  }).setup(props, { expose() {} }))!;
}
async function render(vm: Inspector) {
  const html = await renderToString(createSSRApp({
    render: () => h({ ...McpEventAccess, setup: () => vm } as Parameters<typeof h>[0], props),
  }));
  return html.replace(/<!--[\s\S]*?-->/g, "");
}
const settings = (over: Partial<EventSettings> = {}): EventSettings => ({
  enabled: true, multi_account: true, source_bindings: {}, grants: [], ...over,
});
beforeEach(() => {
  vi.resetAllMocks();
});
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
});

describe("granting an event source", () => {
  it("asks only for the account and the source, and grants the source as it is configured", async () => {
    const vm = setup();
    vm.settings.value = settings();
    const html = await render(vm);
    expect(html).not.toContain("mcpEvents.identity");
    expect(html.match(/<select/g)).toHaveLength(2);

    vm.settings.value = settings({ multi_account: false });
    expect((await render(vm)).match(/<select/g)).toHaveLength(1);

    host.grant.mockResolvedValue({});
    host.settings.mockResolvedValue(settings());
    vm.username.value = "alice";
    vm.source.value = "expand-mcp";
    vm.grantSource();
    await vi.waitFor(() => expect(host.settings).toHaveBeenCalled());
    expect(host.grant).toHaveBeenCalledWith("alice", "expand-mcp", "operator");
  });

  it("names the identity only on a grant that uses an account's own credentials", async () => {
    const vm = setup();
    vm.settings.value = settings({
      grants: [
        { id: "g1", username: "alice", source_name: "expand-mcp", identity_mode: "operator" },
        { id: "g2", username: "bob", source_name: "expand-mcp", identity_mode: "account" },
      ],
    });
    const html = await render(vm);
    expect(html).toMatch(/<span[^>]*>alice · expand-mcp<\/span>/);
    expect(html).toMatch(/<span[^>]*>bob · expand-mcp · mcpEvents.personal<\/span>/);
    expect(html).not.toContain("mcpEvents.operator");
  });
});
