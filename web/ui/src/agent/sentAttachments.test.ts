import { describe, expect, it } from "vitest";
import type { Block } from "@/api/types";
import { attachmentsOnTop, sentFiles, wordBlocks } from "./sentAttachments";

const text = (value: string): Block => ({ type: "text", text: value });
const file: Block = { type: "file", file_path: "uploads/report.pdf", file_name: "report.pdf" };
const image = { type: "image", image_ref: "uploads/shot.png" } as Block;

describe("a sent message's attachments", () => {
  it("go over the words, unless the message was written with references inside its text", () => {
    expect(attachmentsOnTop({})).toBe(true);
    expect(attachmentsOnTop({ orderedContent: [file, text("hi")], inputLayout: "top" })).toBe(true);
    expect(attachmentsOnTop({ orderedContent: [text("see "), file], inputLayout: "inline" })).toBe(false);
  });

  it("leave the words behind when they are shown above", () => {
    expect(wordBlocks([file, image, text("对照截图看看报告里漏了什么")])).toEqual([text("对照截图看看报告里漏了什么")]);
    expect(wordBlocks([file])).toEqual([]);
  });

  it("are not drawn as cards before they have a path: the upload cards draw those", () => {
    const landed = [{ path: "uploads/a.pdf", name: "a.pdf" }];
    expect(sentFiles(landed)).toBe(landed); // the same list, so what is remembered per list stays
    expect(sentFiles([{ path: "", name: "a.pdf" }, ...landed])).toEqual(landed);
    expect(sentFiles(undefined)).toEqual([]);
  });
});
