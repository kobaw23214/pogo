import { afterEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import { renderWithWords, textOf } from "@/components/markupTesting";
import { pluginRequest } from "@/api/client";
import PluginDependencyList from "./PluginDependencyList.vue";
import {
  exportName, installPlan, inventoryRows, preferredRegistry, saveRegistry, zipBlob,
  type Dependency, type ZipInspection,
} from "./pluginDependencies";

const system: Dependency = { name: "jq", kind: "system", version: "1.7.1", range: "^1", status: "install" };
const npm: Dependency = { name: "lib", kind: "npm", range: "^2", version: "", status: "download" };
const info: ZipInspection = { id: "@pogo/demo", version: "1.2.3", offline: false, dependencies: [system, npm] };

afterEach(() => vi.unstubAllGlobals());

describe("DSH installation plans", () => {
  it("requires approval for system tools and a registry for downloads", () => {
    expect(installPlan(info, "npm", false)).toMatchObject({ blocked: true, tools: ["jq"] });
    expect(installPlan(info, "offline", true).blocked).toBe(true);
    expect(installPlan({ ...info, dependencies: [system] }, "offline", true).blocked).toBe(true);
    expect(installPlan(info, "npmmirror", true)).toMatchObject({
      blocked: false, options: { registry: "npmmirror", install_system: true },
    });
    expect(installPlan({ ...info, dependencies: [npm] }, "npm", true)).toMatchObject({
      blocked: false, options: { registry: "npm", install_system: false },
    });
  });

  it("does not contact a registry for offline packages or grant system permissions implicitly", () => {
    const offline = { ...info, offline: true, dependencies: [system] };
    expect(installPlan(offline, "npm", false).blocked).toBe(true);
    expect(installPlan(offline, "npmmirror", true)).toMatchObject({
      blocked: false, download: false, options: { registry: "offline", install_system: true },
    });
    expect(installPlan({ ...info, offline: true }, "npm", true).blocked).toBe(true);
    expect(installPlan({ ...info, dependencies: [{ ...system, status: "missing" }] }, "npm", true).blocked).toBe(true);
  });

  it("persists a known registry only, tolerating unavailable local storage", () => {
    const setItem = vi.fn();
    vi.stubGlobal("localStorage", { getItem: () => "https://untrusted.invalid", setItem });
    expect(preferredRegistry()).toBe("npm");
    saveRegistry("offline");
    expect(setItem).toHaveBeenCalledWith("pogo:plugins:registry", "offline");
    vi.stubGlobal("localStorage", { getItem: () => "offline" });
    expect(preferredRegistry()).toBe("offline");
    vi.stubGlobal("localStorage", null);
    expect(preferredRegistry()).toBe("npm");
    expect(() => saveRegistry("npmmirror")).not.toThrow();
  });

  it("preserves binary ZIP bytes across chunks and strips filename separators", async () => {
    const contents = "PK\0\xff".repeat(65537);
    const blob = zipBlob(btoa(contents));
    expect(blob.type).toBe("application/zip");
    expect(new Uint8Array(await blob.arrayBuffer()).every((byte, i) => contents.charCodeAt(i) === byte)).toBe(true);
    expect(blob.size).toEqual(contents.length);
    expect(exportName(info)).toEqual("_pogo_demo-1.2.3.pogo.zip");
  });

  it("uses GET for the dependency inventory and POST for private ZIP data", async () => {
    const transport = vi.fn(async (_url: string, _init: RequestInit) => Response.json({}));
    vi.stubGlobal("fetch", transport);
    await pluginRequest("dependencies");
    await pluginRequest("inspect", { source: "zip", zip: "a" });
    await pluginRequest("export", { id: info.id, revision: 4 });
    expect(transport.mock.calls.map(([path, init]) => [path, init.method, init.body])).toEqual([
      ["/api/plugins/dependencies", "GET", undefined],
      ["/api/plugins/inspect", "POST", JSON.stringify({ source: "zip", zip: "a" })],
      ["/api/plugins/export", "POST", JSON.stringify({ id: info.id, revision: 4 })],
    ]);
  });
});

describe("DSH dependency inventory", () => {
  it("groups shared versions without hiding a second version or failed requirements", async () => {
    const lib: Dependency = { ...npm, version: "2.0.0", status: "bundled" };
    const lib3: Dependency = { ...lib, range: "^3", version: "3.1.0" };
    const tool: Dependency = { ...system, status: "ready" };
    const missing: Dependency = { ...system, name: "extra", version: "", status: "missing", detail: "<unsupported>" };
    const rows = inventoryRows({
      system: [system],
      plugins: [
        { id: "app1", version: "1", dependencies: [lib, tool, missing] },
        { id: "app2", version: "2", dependencies: [{ ...lib, range: "*" }, lib3, lib3] },
      ],
    });
    expect(rows).toHaveLength(4);
    expect(rows.find(row => row.version === "2.0.0")?.users).toEqual(["app1", "app2"]);
    expect(rows.find(row => row.version === "3.1.0")?.users).toEqual(["app2"]);
    expect(rows.find(row => row.name === "jq")).toMatchObject({ status: "ready", users: ["app1"] });
    await setLocale("zh-CN");
    const text = textOf(await renderWithWords(PluginDependencyList, { rows }));
    expect(text).toContain("app1, app2");
    expect(text).toContain("缺失");
    expect(text).toContain("&lt;unsupported&gt;");
    expect(text).toContain("已就绪");
  });
});
