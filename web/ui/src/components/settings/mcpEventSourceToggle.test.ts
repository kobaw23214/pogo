import { afterEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive, type Ref } from "vue";
import { useMcpSettings } from "./useMcpSettings";
import McpEventAccess from "./McpEventAccess.vue";
import sourcePage from "./McpClientPage.vue?raw";
import type { EventSettings } from "@/api/mcpEvents";

const host = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), settings: vi.fn(), confirm: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { getMCP: host.get, saveMCP: host.put } }));
vi.mock("@/api/mcpEvents", () => ({ mcpEvents: { settings: host.settings } }));
vi.mock("@/components/base", () => ({ toast: vi.fn(), PgButton: {} }));
vi.mock("@/components/base/confirm", () => ({ confirmAction: host.confirm }));
vi.mock("vue", async original => ({
  ...await original<typeof import("vue")>(), onMounted: () => {}, useSSRContext: () => ({ modules: new Set() }),
}));
vi.mock("vue-i18n", async original => ({
  ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key }),
}));
afterEach(() => {
  vi.resetAllMocks();
  vi.clearAllTimers();
  vi.useRealTimers();
});

describe("changing an MCP source with event bindings", () => {
  it("checks impact before saving, respects Cancel, and refreshes grants after a confirmed save", async () => {
    vi.useFakeTimers();
    const scope = effectScope();
    const store = scope.run(() => useMcpSettings())!;
    const info = { config: { servers: { alpha: { url: "https://example.test" } } }, status: [] };
    host.get.mockResolvedValue(info);
    host.put.mockResolvedValue({ ...info, config: { servers: { alpha: { url: "https://example.test", enabled: false } } } });
    const settings = { enabled: true, multi_account: false, source_bindings: { alpha: 2 }, grants: [] };
    host.settings.mockResolvedValue(settings);
    const props = reactive({ revision: store.mcpConfigRevision, sources: ["alpha"] });
    const panel = scope.run(() => (McpEventAccess as unknown as {
      setup(input: typeof props, ctx: unknown): { settings: Ref<EventSettings> };
    }).setup(props, { expose() {} }))!;
    try {
      await store.loadMCP();
      host.confirm.mockResolvedValueOnce(false).mockResolvedValueOnce(true);
      await store.toggleMCPEnabled(store.mcpServers.value[0]);
      expect(host.confirm).toHaveBeenCalledOnce();
      expect(host.put).not.toHaveBeenCalled();
      expect(store.mcpServers.value[0].enabled).toBe(true);
      expect(store.mcpConfigRevision.value).toBe(0);

      host.settings.mockResolvedValueOnce(settings).mockResolvedValueOnce({
        ...settings, grants: [{ id: "grant-a", source_name: "alpha", source_disabled: true }],
      });
      await store.toggleMCPEnabled(store.mcpServers.value[0]);
      await nextTick();
      expect(host.put).toHaveBeenCalledOnce();
      expect(store.mcpConfigRevision.value).toBe(1);
      expect(sourcePage).toContain(':revision="mcpConfigRevision"');
      expect(panel.settings.value.grants[0]).toMatchObject({ id: "grant-a", source_disabled: true });
    } finally {
      scope.stop();
    }
  });
});
