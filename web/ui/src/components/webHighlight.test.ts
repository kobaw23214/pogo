import { describe, expect, it } from "vitest";
import { highlightWebLines } from "./webHighlight";

describe("HTML source highlighting", () => {
  it("uses the matching grammar for tags, attributes, and embedded JavaScript and CSS", () => {
    const source = [
      '<main id="game">',
      '  <style>.board { font-size: 18px; }</style>',
      '  <script type="module">',
      '    function finishClear() { return "clearing"; }',
      '  </script>',
      '</main>',
    ].join("\n");

    const lines = highlightWebLines(source, "html");
    expect(lines[0]).toEqual(expect.arrayContaining([
      { text: "main", kind: "keyword" }, { text: "id", kind: "type" }, { text: '"game"', kind: "string" },
    ]));
    expect(lines[1]).toEqual(expect.arrayContaining([
      { text: "font-size", kind: "func" }, { text: "18", kind: "number" },
    ]));
    expect(lines[3]).toEqual(expect.arrayContaining([
      { text: "function", kind: "keyword" }, { text: "finishClear", kind: "func" },
      { text: "return", kind: "keyword" }, { text: '"clearing"', kind: "string" },
    ]));
    expect(lines.map(line => line.map(token => token.text).join(""))).toEqual(source.split("\n"));
  });

  it.each([
    '<div title="😀 &amp;">\r\n\r\n  <script>\r\n  /* incomplete',
    '<!-- multiline\r\ncomment -->\r\n<img src=x onerror="alert(1)">\r\n<script>alert("😀")</script>\r\n',
    "\r\n\n",
    "",
  ])("keeps source text and line boundaries intact for %j", source => {
    const lines = highlightWebLines(source, "html");
    expect(lines.map(line => line.map(token => token.text).join(""))).toEqual(source.split("\n"));
  });
});

describe("Standalone web source highlighting", () => {
  it.each([
    ["js", '<script type="module">', "</script>", "// Labels\r\nconst label = /game\\d+/;\r\n"],
    ["ts", '<script type="text/typescript">', "</script>", "type Label = { score: number };\r\nfunction show(label: Label): number { return label.score; }\r\n"],
    ["css", "<style>", "</style>", "/* Board */\r\n.board { font-size: 18px; }\r\n"],
  ] as const)("uses the same tokens for standalone and embedded %s", (language, open, close, source) => {
    const standalone = highlightWebLines(source, language);
    const embedded = highlightWebLines(`${open}\n${source}\n${close}`, "html");
    expect(standalone).toEqual(embedded.slice(1, -1));
    expect(standalone.map(line => line.map(token => token.text).join("")).join("\n")).toBe(source);
  });
});
