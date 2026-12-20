import { describe, expect, it } from "vitest";
import { i18n } from "@/i18n";
import { changePlaces, diffLines } from "./diffLines";
import { sayMachine, thisMachine } from "./fillMachine";
import { fileNames } from "./reviewNames";
import { view } from "./testing";

describe("the names of the files of the cache (63)", () => {
  it("are the file and its folder, not the proxy's key", () => {
    expect([
      fileNames("maven", "maven/com/acme/billing-core/2.3.1/billing-core-2.3.1.pom"),
      fileNames("pypi", "pypi/files/six/six-1.16.0.tar.gz"),
      fileNames("npm", "npm/file/@s/a/-/a-1.0.0.tgz"),
      fileNames("npm", "npm/file/b/b-1.0.0.tgz"),
      fileNames("go", "go/github.com/!burnt!sushi/toml/@v/v1.3.2.zip"),
      fileNames("go", "go/example.com/m/@v/list"),
      fileNames("maven", "maven/x.jar"),
    ]).toEqual([
      { name: "billing-core-2.3.1.pom", folder: "com/acme/billing-core/2.3.1/" },
      { name: "six-1.16.0.tar.gz", folder: "six/" },
      { name: "a-1.0.0.tgz", folder: "@s/a/" },
      { name: "b-1.0.0.tgz", folder: "b/" },
      { name: "v1.3.2.zip", folder: "github.com/BurntSushi/toml/" },
      { name: "list", folder: "example.com/m/" },
      { name: "x.jar", folder: "" },
    ]);
  });
});

describe("the lines of a comparison", () => {
  it("are read as the server renders them, with what is left out between", () => {
    const lines = diffLines(" 17     <dependency>\n-20       <version>2.0.13</version>\n+20       <version>2.0.16</version>\n 21     </dependency>\n   … 9 unchanged line(s)\n 31   <scm>\n-32     <tag>v2.3.1</tag>\n+32     <tag>v2.3.1-r2</tag>\n+33 \n");
    expect(lines.map((line) => [line.kind, line.number, line.text, line.skipped])).toEqual([
      [" ", 17, "    <dependency>", undefined], ["-", 20, "      <version>2.0.13</version>", undefined], ["+", 20, "      <version>2.0.16</version>", undefined],
      [" ", 21, "    </dependency>", undefined], ["gap", 0, "", 9], [" ", 31, "  <scm>", undefined], ["-", 32, "    <tag>v2.3.1</tag>", undefined],
      ["+", 32, "    <tag>v2.3.1-r2</tag>", undefined], ["+", 33, "", undefined],
    ]);
    expect(changePlaces(lines)).toBe(2);
    expect([diffLines(""), changePlaces([])]).toEqual([[], 0]);
  });
});

describe("the machine of a fill (64)", () => {
  const t = i18n.global.t as never;
  it("is what the runner's images say, as far as they agree", () => {
    const one = view({ profiles: [{ profile: "python-web", version: "3.11.9", run: true, build: true, arch: "amd64" }, { profile: "node-web", version: "24", run: true, build: true, arch: "amd64" }] });
    expect(thisMachine(one)).toEqual({ arch: "amd64", python: "3.11" });
    const two = view({ profiles: [{ profile: "python-web", version: "3.11", run: true, build: true, arch: "amd64" }, { profile: "python-web", version: "3.12", run: true, build: true, arch: "arm64" }] });
    expect(thisMachine(two)).toEqual({ arch: "", python: "" });
    expect(thisMachine(null)).toEqual({ arch: "", python: "" });
    expect([sayMachine(t, "zh-CN", { arch: "arm64", python: "3.12" }), sayMachine(t, "zh-CN", { arch: "amd64" }), sayMachine(t, "en", { arch: "amd64", python: "3.11" }), sayMachine(t, "zh-CN", {})]).toEqual(["ARM64、Python 3.12", "x86-64", "x86-64, Python 3.11", ""]);
  });
});
