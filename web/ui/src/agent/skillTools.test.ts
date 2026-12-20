import { describe, expect, it } from "vitest";
import { agentsUsingSkill, firstSentence, skillToolCount, skillToolLines } from "./skillTools";
import type { PlatformAgent, RuntimeTool } from "./platformTypes";

const office = { name: "office" };
const catalogs = {
  tools: [
    { name: "docs.pdf-info", wire_name: "docs_pdf_info", title: "PDF 导航信息", description: "读取 PDF 的首屏导航信息：页数、目录。长文档先用它定位。", input_schema: { type: "object", properties: { file: { type: "string", description: "PDF 路径" }, mode: { enum: ["a", "b"] } }, required: ["file"] }, read_only: true, skill: "office" },
    { name: "docs.docx-write", wire_name: "docs_docx_write", description: "Writes a .docx file. Overwrites what was there.", input_schema: { type: "object" }, skill: "office" },
    { name: "remote.search", wire_name: "remote_search", description: "x", input_schema: { type: "object" }, skill: "office", server: "remote" },
    { name: "other", wire_name: "other", description: "x", input_schema: { type: "object" }, skill: "web-drawing" },
  ],
  builtin: [
    { name: "browser", description: "Drives a browser.", read_only: false, skill_binding: "browser-use" },
    { name: "read", description: "Reads a file.", read_only: true, protected: true },
  ],
};

describe("a skill's tools as lines", () => {
  it("takes the declared tools of that skill, titled or by their first sentence, with their parameters", () => {
    const lines = skillToolLines(office, catalogs);
    expect(lines.map(line => [line.name, line.does, line.kind])).toEqual([
      ["docs.pdf-info", "PDF 导航信息", "readOnly"],
      ["docs.docx-write", "Writes a .docx file", "changes"],
    ]);
    expect(lines[0]!.params).toEqual([
      { name: "file", type: "string", required: true, description: "PDF 路径" },
      { name: "mode", type: "a | b", required: false, description: "" },
    ]);
  });

  it("adds the app's tools a skill switches on", () => {
    const lines = skillToolLines({ name: "browser-use", native_tools: ["browser"] }, catalogs);
    expect(lines.map(line => [line.name, line.kind])).toEqual([["browser", "changes"]]);
  });

  it("marks a package's own tools as running commands", () => {
    const runtime = [{ provider_id: "report.build", description: "Builds the report. Then saves it.", package: { packageDigest: "d1" } }, { provider_id: "x", description: "", package: { packageDigest: "d2" } }] as unknown as RuntimeTool[];
    const lines = skillToolLines({ name: "weekly", package: { id: "w", version: "1", manifestDigest: "m", packageDigest: "d1" } }, { runtime });
    expect(lines).toEqual([{ name: "report.build", does: "Builds the report", kind: "runsCode", params: [] }]);
  });
});

describe("first sentence", () => {
  it("stops at the first full stop in either script", () => {
    expect(firstSentence("读取 PDF 的页数。长文档先用它。")).toBe("读取 PDF 的页数");
    expect(firstSentence("Reads a file. Then more.")).toBe("Reads a file");
    expect(firstSentence("v1.2 of the tool reads files")).toBe("v1.2 of the tool reads files");
  });
});

describe("tools and Agents per skill", () => {
  it("counts declared and switched-on tools", () => {
    expect(skillToolCount({ tool_count: 7 })).toBe(7);
    expect(skillToolCount({ tool_count: 0, native_tools: ["a", "b"] })).toBe(2);
  });

  it("finds the Agents that use a skill", () => {
    const agents = [{ id: "a", skills: ["s1"] }, { id: "b", skills: [] }, { id: "c" }] as unknown as PlatformAgent[];
    expect(agentsUsingSkill({ id: "s1" }, agents).map(agent => agent.id)).toEqual(["a", "c"]);
    expect(agentsUsingSkill({ id: "s2", builtin_required: true }, agents).map(agent => agent.id)).toEqual(["a", "b", "c"]);
  });
});
