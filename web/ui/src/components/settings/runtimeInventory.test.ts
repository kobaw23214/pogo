import { describe, expect, it } from "vitest";
import type { RuntimeEnvironmentItem } from "@/api/types";
import { groupInstallations, installationStatus, searchInventory } from "./runtimeInventory";

const base: RuntimeEnvironmentItem = {
  kind: "command", group: "数据库", name: "clickhouse-client", mode: "http", version: "24.1",
  installed: true, container: "pogo-base", keywords: "ck SQL",
};
const python: RuntimeEnvironmentItem = {
  ...base, kind: "python", name: "clickhouse-connect", mode: "", version: "0.8.1", keywords: "",
};
const missing = { ...base, name: "jq", version: "", mode: "", installed: false, keywords: "" } as const;
const plugin = { ...missing, container: "pogo-plugin-runtime", available_version: "1.7.1" } as const;
const rows = [missing, base, python, plugin];
const label = (key: string) => key === "http" ? "HTTP 兼容" : key;

describe("runtime environment", () => {
  it("keeps each installation and groups matching commands, independently of Python packages", () => {
    const lib = { ...python, name: missing.name };
    expect(groupInstallations([...rows, lib])).toEqual([missing, plugin, base, python, lib]);
  });

  it("searches by normalized package name, usage, version and compatibility mode", () => {
    const find = (query: string) => searchInventory(rows, query, "all", "all", "all", label);
    expect(find("  ClickHouse_CONNECT   0.8 ")).toEqual([python]);
    expect(find("兼容 sql 数据库")).toEqual([base]);
    expect(find("plugin 1.7.1")).toEqual([plugin]);
    expect(find("not-a-package")).toEqual([]);
  });

  it("distinguishes missing, installable and private tools and combines filters", () => {
    expect(installationStatus({ ...plugin, installed: true, private: true })).toBe("installed");
    expect(searchInventory(rows, "jq", "command", "all", "missing", label)).toEqual([missing]);
    expect(searchInventory(rows, "jq", "command", plugin.container, "available", label)).toEqual([plugin]);
    expect(searchInventory(rows, "", "python", "pogo-base", "installed", label)).toEqual([python]);
    expect(searchInventory(rows, "", "python", plugin.container, "all", label)).toEqual([]);
  });
});
