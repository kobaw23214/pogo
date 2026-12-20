import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { ATTACH_GROUPS, DEFAULT_ATTACH_EXTS, allowedKinds, groupOf, refusal } from "./attachKinds";

// The server's groups, read from its source: web/attachments.go attachGroups.
function serverGroups(): { id: string; exts: string[] }[] {
  const source = readFileSync(new URL("../../../attachments.go", import.meta.url), "utf8");
  const block = /var attachGroups = \[\]AttachGroup\{([\s\S]*?)\n\}/.exec(source);
  expect(block, "attachGroups in web/attachments.go").toBeTruthy();
  return [...block![1].matchAll(/\{"(\w+)",\s*\[\]string\{([\s\S]*?)\}\}/g)].map((m) => ({
    id: m[1],
    exts: [...m[2].matchAll(/"(\.[^"]+)"/g)].map((e) => e[1]),
  }));
}

describe("the attachment groups", () => {
  it("are the server's, group for group and extension for extension", () => {
    expect(ATTACH_GROUPS.map((g) => ({ id: g.id, exts: [...g.exts] }))).toEqual(serverGroups());
  });

  it("take every group but the binaries when nothing is saved, as the server does", () => {
    const source = readFileSync(new URL("../../../attachments.go", import.meta.url), "utf8");
    expect(source).toMatch(/if g\.ID != "binary" \{\s*out = append\(out, g\.Exts\.\.\.\)/);
    expect(DEFAULT_ATTACH_EXTS).toContain(".md");
    expect(DEFAULT_ATTACH_EXTS).toContain(".py");
    expect(DEFAULT_ATTACH_EXTS).toContain(".png");
    expect(DEFAULT_ATTACH_EXTS).not.toContain(".exe");
  });
});

describe("what a list takes", () => {
  it("names whole groups, in the groups' order", () => {
    expect(allowedKinds(new Set(DEFAULT_ATTACH_EXTS))).toEqual([{ group: "image" }, { group: "office" }, { group: "media" }, { group: "text" }]);
  });

  it("lists the extensions of a group it takes in part, and those no group knows", () => {
    const set = all("image");
    set.add(".md");
    set.add(".txt");
    set.add(".weird");
    expect(allowedKinds(set)).toEqual([{ group: "image" }, { group: "text", exts: [".txt", ".md"] }, { group: "", exts: [".weird"] }]);
  });
});

describe("why a file is refused", () => {
  it("is its group being off, when the list takes none of that group", () => {
    expect(refusal(".md", all("image", "office"))).toEqual({ groupOff: "text" });
    expect(refusal(".EXE", new Set(DEFAULT_ATTACH_EXTS))).toEqual({ groupOff: "binary" });
  });

  it("is the file itself, when its group is partly on or no group knows it", () => {
    const some = all("image");
    some.add(".txt");
    expect(refusal(".md", some)).toEqual({ unknown: true });
    expect(refusal(".xyz", new Set(DEFAULT_ATTACH_EXTS))).toEqual({ unknown: true });
  });

  it("knows the group of an extension, whatever its case", () => {
    expect(groupOf(".PY")).toBe("text");
    expect(groupOf(".nope")).toBe("");
  });
});

/** Every extension of the named groups. */
function all(...ids: string[]) {
  return new Set(ATTACH_GROUPS.filter((g) => ids.includes(g.id)).flatMap((g) => g.exts));
}
