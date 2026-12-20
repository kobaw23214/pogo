import { describe, expect, it } from "vitest";
import { configuration, installSpec, newDraft, suggestedHosts, zipAllowed, type PluginInfo } from "./pluginSettings";

const plugin: PluginInfo = {
  id: "@workspace/tools", source: "npm", version: "1.0.0", revision: 2, tools: [],
  enabled: false, allow_file: false, hosts: [], agent_ids: ["A"],
  fields: [
    { name: "key", type: "secret" }, { name: "other", type: "secret" },
    { name: "url", type: "string", default: "https://example.org" },
    { name: "limit", type: "number", default: 9 },
    { name: "audio", type: "boolean", default: true },
  ],
  config: { audio: false, limit: 0, key: "never render me" }, secrets: ["key"],
};

describe("plugin settings", () => {
  it("installs a ZIP without any remote source or spec", () => {
    expect(installSpec("UEM=")).toEqual({ source: "zip", zip: "UEM=" });
  });
  it.each(["video", "github", "npm", "zip"] as const)("upgrades a %s installation from a ZIP pinned to its revision", source => {
    expect(installSpec("UEM=", { ...plugin, source, spec: "old spec" })).toEqual({
      source: "zip", zip: "UEM=", replace: plugin.id, revision: plugin.revision,
    });
  });
  it("checks ZIP size and extension before encoding", () => {
    const allowed = (size: number, name = "plugin.ZIP") => zipAllowed({ name, size } as File);
    expect(zipAllowed(null)).toBe(false);
    expect(allowed(0)).toBe(false);
    expect(allowed(20 * 1024 * 1024)).toBe(true);
    expect(allowed(48 * 1024 * 1024, "bundle.pogo.zip")).toBe(true);
    expect(allowed(48 * 1024 * 1024 + 1)).toBe(false);
    expect(allowed(10, "plugin.txt")).toBe(false);
  });
  it("retains false and zero while filling defaults and isolating drafts", () => {
    const draft = newDraft(plugin);
    expect(draft.config).toEqual({ url: "https://example.org", limit: 0, audio: false, key: "", other: "" });
    draft.config.limit = "12";
    draft.agents.push("B");
    draft.hosts = " example.org\n\nEXAMPLE.ORG\n10.0.0.1:9010\n";
    draft.allowFile = draft.enabled = true;
    expect(plugin.agent_ids).toEqual(["A"]);
    expect(configuration(plugin, draft)).toEqual({
      id: plugin.id, revision: 2, enabled: true, agent_ids: ["A", "B"], allow_file: true,
      hosts: ["example.org", "10.0.0.1:9010"], config: { url: "https://example.org", audio: false, limit: 12 },
    });
  });
  it("suggests only endpoint hosts and never grants them implicitly", () => {
    const draft = newDraft(plugin);
    draft.config.key = "https://hidden.example";
    expect(suggestedHosts(plugin, draft)).toEqual(["example.org:443"]);
    expect(configuration(plugin, draft).hosts).toEqual([]);
    draft.hosts = "example.org";
    expect(suggestedHosts(plugin, draft)).toEqual([]);
    draft.config.url = "http://10.0.0.1:9100/v1?key=hidden";
    expect(suggestedHosts(plugin, draft)).toEqual(["10.0.0.1:9100"]);
    draft.config.url = "https://name:secret@private.example/";
    expect(suggestedHosts(plugin, draft)).toEqual([]);
  });
  it("never copies secret values and sends an empty secret only for explicit removal", () => {
    const draft = newDraft(plugin);
    expect(configuration(plugin, draft).config).not.toHaveProperty("key");
    draft.config.key = "replacement";
    expect(configuration(plugin, draft).config.key).toBe("replacement");
    draft.clear.push("key");
    expect(configuration(plugin, draft).config.key).toBe("");
    draft.clear.pop();
    draft.config.key = "";
    expect(configuration(plugin, draft).config).not.toHaveProperty("key");
  });
});
