import { describe, expect, it } from "vitest";
import type { UnitFile } from "@/api/webUnits";
import { fileRows, foldersOf, foundFiles } from "./fileTree";

const file = (path: string): UnitFile => ({ path, size: 1, executable: false, text: true, sha256: "", modified_at: "" });
const files = ["web/src/A.java", "README.md", "docs/x.md", "pogo-web.json", "web/pom.xml", ".env.example"].map(file);
const shape = (open: string[] = []) => fileRows(files, new Set(open)).map(row => `${"  ".repeat(row.level - 1)}${row.kind === "dir" ? `${row.name}/${row.files}` : row.name}`);

describe("the files of a version", () => {
  it("puts the manifest first, then files, then folders with how many are in them", () => {
    expect(shape()).toEqual(["pogo-web.json", ".env.example", "README.md", "docs/1", "web/2"]);
  });
  it("opens a folder in place, a level further in", () => {
    expect(shape(["web", "web/src"])).toEqual(["pogo-web.json", ".env.example", "README.md", "docs/1", "web/2", "  pom.xml", "  src/1", "    A.java"]);
    // One that is open inside one that is not shows nothing.
    expect(shape(["web/src"])).toEqual(shape());
  });
  it("knows each row's folder, for going back to it", () => {
    expect(fileRows(files, new Set(["web"])).find(row => row.path === "web/pom.xml")?.parent).toBe("web");
    expect(foldersOf("web/src/A.java")).toEqual(["web", "web/src"]);
    expect(foldersOf("README.md")).toEqual([]);
  });
  it("finds by path", () => {
    expect(foundFiles(files, "SRC").map(found => found.path)).toEqual(["web/src/A.java"]);
    expect(foundFiles(files, "  ")).toEqual([]);
  });
});
