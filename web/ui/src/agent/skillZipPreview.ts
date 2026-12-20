// What a skill ZIP says about itself, read in the browser before anything is
// uploaded (ui-details 39): its name, its description, and its tools — and
// whether any of them run commands — so the person adding it decides with
// that in front of them, and nothing is installed until they press "Add".
//
// This is a preview, not a check. The server unpacks and verifies the archive
// when it is actually uploaded, by the same rules as ever; anything this
// reader cannot follow (ZIP64, an encryption flag, an unusual compression
// method) is reported as "could not read it", and the upload stays possible.
//
// The bundle shapes are the server's (skillruntime/core/skillzip.go):
// SKILL.md at the root or inside one wrapper folder; a tools.json beside it
// declares tools that each run a command (`x-pogo-exec`); a pogo-skill.json
// makes it a runtime package whose providers run the package's own code.
import { firstSentence, type SkillToolKind } from "./skillTools";

export interface SkillZipTool {
  name: string;
  does: string;
  kind: SkillToolKind;
}

export interface SkillZipPreview {
  name: string;
  description: string;
  version?: string;
  tools: SkillZipTool[];
  /** Something in it runs commands on the server. */
  runsCode: boolean;
}

interface Entry {
  name: string;
  method: number;
  flags: number;
  compressedSize: number;
  size: number;
  localOffset: number;
}

const EOCD = 0x06054b50;
const CENTRAL = 0x02014b50;
const LOCAL = 0x04034b50;
/** The most this reader inflates of any one file it looks at. */
const MAX_FILE = 512 * 1024;

async function bytesOf(blob: Blob, start: number, end: number): Promise<DataView> {
  return new DataView(await blob.slice(start, end).arrayBuffer());
}

async function centralDirectory(file: Blob): Promise<Entry[]> {
  const tailStart = Math.max(0, file.size - 22 - 0xffff);
  const tail = await bytesOf(file, tailStart, file.size);
  let at = -1;
  for (let i = tail.byteLength - 22; i >= 0; i--) {
    if (tail.getUint32(i, true) === EOCD) { at = i; break; }
  }
  if (at < 0) throw new Error("not a ZIP file");
  const count = tail.getUint16(at + 10, true);
  const size = tail.getUint32(at + 12, true);
  const offset = tail.getUint32(at + 16, true);
  if (count === 0xffff || size === 0xffffffff || offset === 0xffffffff) throw new Error("ZIP64 archives are not read here");
  const dir = await bytesOf(file, offset, offset + size);
  const decoder = new TextDecoder();
  const entries: Entry[] = [];
  let p = 0;
  for (let i = 0; i < count; i++) {
    if (p + 46 > dir.byteLength || dir.getUint32(p, true) !== CENTRAL) throw new Error("the ZIP directory is damaged");
    const nameLength = dir.getUint16(p + 28, true);
    const extraLength = dir.getUint16(p + 30, true);
    const commentLength = dir.getUint16(p + 32, true);
    entries.push({
      name: decoder.decode(new Uint8Array(dir.buffer, dir.byteOffset + p + 46, nameLength)).replace(/\/$/, ""),
      flags: dir.getUint16(p + 8, true),
      method: dir.getUint16(p + 10, true),
      compressedSize: dir.getUint32(p + 20, true),
      size: dir.getUint32(p + 24, true),
      localOffset: dir.getUint32(p + 42, true),
    });
    p += 46 + nameLength + extraLength + commentLength;
  }
  return entries;
}

async function readText(file: Blob, entry: Entry): Promise<string> {
  if (entry.flags & 1) throw new Error("the ZIP is encrypted");
  if (entry.size > MAX_FILE) throw new Error(`${entry.name} is too large to preview`);
  const local = await bytesOf(file, entry.localOffset, entry.localOffset + 30);
  if (local.getUint32(0, true) !== LOCAL) throw new Error("the ZIP is damaged");
  const start = entry.localOffset + 30 + local.getUint16(26, true) + local.getUint16(28, true);
  const raw = file.slice(start, start + entry.compressedSize);
  if (entry.method === 0) return raw.text();
  if (entry.method !== 8) throw new Error(`compression method ${entry.method} is not read here`);
  const inflated = raw.stream().pipeThrough(new DecompressionStream("deflate-raw"));
  return new Response(inflated).text();
}

/** The SKILL.md front matter: `name:` and `description:`, folded lines joined. */
export function skillFrontMatter(markdown: string): { name: string; description: string } {
  const match = /^﻿?---\r?\n([\s\S]*?)\r?\n---/.exec(markdown);
  const fields: Record<string, string> = {};
  if (match) {
    const lines = match[1]!.split(/\r?\n/);
    for (let i = 0; i < lines.length; i++) {
      const field = /^([A-Za-z_-]+):\s*(.*)$/.exec(lines[i]!);
      if (!field) continue;
      let value = field[2]!.trim();
      if (value === "" || value === ">" || value === "|" || value === ">-" || value === "|-") {
        const folded: string[] = [];
        while (i + 1 < lines.length && /^\s+\S/.test(lines[i + 1]!)) folded.push(lines[++i]!.trim());
        value = folded.join(" ");
      }
      fields[field[1]!.toLowerCase()] = value.replace(/^(['"])(.*)\1$/s, "$2");
    }
  }
  return { name: fields.name ?? "", description: fields.description ?? "" };
}

/** Reads a skill ZIP's name, description and tools without uploading it. */
export async function previewSkillZip(file: Blob): Promise<SkillZipPreview> {
  const entries = await centralDirectory(file);
  const byName = new Map(entries.map(entry => [entry.name, entry]));
  let prefix = "";
  if (!byName.has("SKILL.md")) {
    const tops = new Set(entries.map(entry => entry.name.split("/")[0]!));
    const [top] = tops;
    if (tops.size !== 1 || !byName.has(`${top}/SKILL.md`)) throw new Error("there is no SKILL.md at the top of the ZIP");
    prefix = `${top}/`;
  }
  const front = skillFrontMatter(await readText(file, byName.get(`${prefix}SKILL.md`)!));
  const preview: SkillZipPreview = {
    name: front.name || prefix.replace(/\/$/, ""),
    description: front.description,
    tools: [],
    runsCode: false,
  };

  const manifest = byName.get(`${prefix}tools.json`);
  if (manifest) {
    const declared = JSON.parse(await readText(file, manifest)) as { tools?: { name?: string; title?: string; description?: string; annotations?: { readOnlyHint?: boolean }; "x-pogo-exec"?: unknown }[] };
    for (const tool of declared.tools ?? []) {
      const runs = !!tool["x-pogo-exec"];
      preview.runsCode ||= runs;
      preview.tools.push({
        name: tool.name ?? "",
        does: tool.title?.trim() || firstSentence(tool.description ?? "") || (tool.name ?? ""),
        // Tagged as the skills page tags them; that it runs a command at all
        // is said once, for the whole skill (runsCode).
        kind: tool.annotations?.readOnlyHint ? "readOnly" : "changes",
      });
    }
  }

  const packaged = byName.get(`${prefix}pogo-skill.json`);
  if (packaged) {
    const pkg = JSON.parse(await readText(file, packaged)) as { displayName?: string; version?: string; runtimes?: unknown[]; providers?: { id?: string; operation?: string }[] };
    preview.name = pkg.displayName?.trim() || preview.name;
    preview.version = pkg.version;
    preview.runsCode ||= !!pkg.runtimes?.length || !!pkg.providers?.length;
    for (const provider of pkg.providers ?? []) preview.tools.push({ name: provider.id ?? "", does: provider.operation || provider.id || "", kind: "runsCode" });
  }
  return preview;
}
