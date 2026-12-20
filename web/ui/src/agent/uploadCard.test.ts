import { describe, expect, it } from "vitest";
import { UPLOAD_CARDS_SHOWN, shownUploads, uploadCount, uploadLanded, uploadPercent, type UploadCardFile } from "./uploadCard";

const file = (extra: Partial<UploadCardFile> = {}): UploadCardFile => ({ key: "k", name: "report.md", kind: "file", total: 1000, loaded: 0, count: 1, done: 0, ...extra });

describe("how far an upload has got", () => {
  it("is the further of bytes sent and files landed", () => {
    expect(uploadPercent(file({ loaded: 620 }))).toBe(62);
    // Behind a local proxy no byte progress arrives: the files landing still move it.
    expect(uploadPercent(file({ kind: "folder", total: 5000, loaded: 0, count: 5, done: 2 }))).toBe(40);
    expect(uploadPercent(file({ loaded: 1000 }))).toBe(100);
  });

  it("never leaves 0–100, and an empty file is simply done when it has landed", () => {
    expect(uploadPercent(file({ loaded: 5000 }))).toBe(100);
    expect(uploadPercent(file({ loaded: -5 }))).toBe(0);
    expect(uploadPercent(file({ total: 0, count: 1, done: 0 }))).toBe(100);
  });

  it("has landed when every file under it has", () => {
    expect(uploadLanded(file({ done: 1 }))).toBe(true);
    expect(uploadLanded(file({ kind: "folder", count: 5, done: 4 }))).toBe(false);
  });
});

describe("the cards a bubble shows", () => {
  const many = (n: number) => Array.from({ length: n }, (_, i) => file({ key: `k${i}`, name: `f${i}.md` }));

  it("are all of them when there are few", () => {
    expect(shownUploads(many(UPLOAD_CARDS_SHOWN))).toMatchObject({ more: 0, shown: { length: UPLOAD_CARDS_SHOWN } });
  });

  it("are the first few and a count of the rest when there are many", () => {
    const view = shownUploads(many(20));
    expect(view.shown.map((f) => f.key)).toEqual(["k0", "k1", "k2", "k3", "k4"]);
    expect(view.more).toBe(15);
  });

  it("count a folder's files on its card, and nothing on a file's", () => {
    expect(uploadCount(file())).toBeUndefined();
    expect(uploadCount(file({ kind: "folder", count: 5, done: 2 }))).toBe("2/5");
    expect(uploadCount(file({ kind: "folder", count: 5, done: 5 }))).toBe("5");
  });
});
