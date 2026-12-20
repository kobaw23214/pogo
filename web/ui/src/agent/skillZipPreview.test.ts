import { describe, expect, it } from "vitest";
import { previewSkillZip, skillFrontMatter } from "./skillZipPreview";

/** A ZIP built in memory: stored or deflated entries, the way packaging tools write them. */
async function zip(files: Record<string, string>, deflate = false): Promise<Blob> {
  const encoder = new TextEncoder();
  const locals: Uint8Array[] = [];
  const centrals: Uint8Array[] = [];
  let offset = 0;
  for (const [name, text] of Object.entries(files)) {
    const plain = encoder.encode(text);
    const data = deflate ? new Uint8Array(await new Response(new Blob([plain]).stream().pipeThrough(new CompressionStream("deflate-raw"))).arrayBuffer()) : plain;
    const nameBytes = encoder.encode(name);
    const local = new DataView(new ArrayBuffer(30));
    local.setUint32(0, 0x04034b50, true);
    local.setUint16(8, deflate ? 8 : 0, true);
    local.setUint32(18, data.length, true);
    local.setUint32(22, plain.length, true);
    local.setUint16(26, nameBytes.length, true);
    const central = new DataView(new ArrayBuffer(46));
    central.setUint32(0, 0x02014b50, true);
    central.setUint16(10, deflate ? 8 : 0, true);
    central.setUint32(20, data.length, true);
    central.setUint32(24, plain.length, true);
    central.setUint16(28, nameBytes.length, true);
    central.setUint32(42, offset, true);
    locals.push(new Uint8Array(local.buffer), nameBytes, data);
    centrals.push(new Uint8Array(central.buffer), nameBytes);
    offset += 30 + nameBytes.length + data.length;
  }
  const dirSize = centrals.reduce((sum, part) => sum + part.length, 0);
  const end = new DataView(new ArrayBuffer(22));
  end.setUint32(0, 0x06054b50, true);
  end.setUint16(8, Object.keys(files).length, true);
  end.setUint16(10, Object.keys(files).length, true);
  end.setUint32(12, dirSize, true);
  end.setUint32(16, offset, true);
  return new Blob([...locals, ...centrals, new Uint8Array(end.buffer)] as BlobPart[]);
}

const skillMd = (name: string, description: string) => `---\nname: ${name}\ndescription: ${description}\n---\n\n# ${name}\n`;

describe("reading a skill ZIP before it is uploaded", () => {
  it("reads the name, description and declared tools of a bundle in a wrapper folder", async () => {
    const tools = { tools: [
      { name: "report.read", title: "读上周的记录", description: "x", annotations: { readOnlyHint: true }, "x-pogo-exec": { argv: ["cat"] } },
      { name: "report.list", description: "Lists the entries. Then more.", annotations: { readOnlyHint: true }, "x-pogo-exec": { argv: ["ls"] } },
      { name: "report.build", title: "生成周报", description: "y", "x-pogo-exec": { argv: ["python3", "build.py"] } },
    ] };
    const file = await zip({ "weekly-report/SKILL.md": skillMd("weekly-report", "按固定的栏目整理周报。"), "weekly-report/tools.json": JSON.stringify(tools) }, true);
    const preview = await previewSkillZip(file);
    expect(preview).toEqual({
      name: "weekly-report",
      description: "按固定的栏目整理周报。",
      tools: [
        { name: "report.read", does: "读上周的记录", kind: "readOnly" },
        { name: "report.list", does: "Lists the entries", kind: "readOnly" },
        { name: "report.build", does: "生成周报", kind: "changes" },
      ],
      runsCode: true,
    });
  });

  it("reads a knowledge-only skill at the root, stored without compression", async () => {
    const preview = await previewSkillZip(await zip({ "SKILL.md": skillMd("style-guide", "\"Our writing rules\"") }));
    expect(preview).toEqual({ name: "style-guide", description: "Our writing rules", tools: [], runsCode: false });
  });

  it("takes a runtime package's name, version and providers", async () => {
    const pkg = { displayName: "Weekly report", version: "1.2.0", runtimes: [{ id: "py" }], providers: [{ id: "report.build", operation: "build" }] };
    const preview = await previewSkillZip(await zip({ "SKILL.md": skillMd("weekly", "Builds it."), "pogo-skill.json": JSON.stringify(pkg) }));
    expect(preview).toMatchObject({ name: "Weekly report", version: "1.2.0", runsCode: true, tools: [{ name: "report.build", does: "build", kind: "runsCode" }] });
  });

  it("says plainly when it cannot read the file", async () => {
    await expect(previewSkillZip(new Blob(["not a zip"]))).rejects.toThrow("not a ZIP file");
    await expect(previewSkillZip(await zip({ "a/SKILL.md": "x", "b/README.md": "y" }))).rejects.toThrow("no SKILL.md");
  });
});

describe("SKILL.md front matter", () => {
  it("joins a folded description", () => {
    expect(skillFrontMatter("---\nname: a\ndescription: >\n  first line\n  second line\n---\n")).toEqual({ name: "a", description: "first line second line" });
    expect(skillFrontMatter("# no front matter")).toEqual({ name: "", description: "" });
  });
});
