import { describe, expect, it } from "vitest";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";

// What the pages call a Web service and what happens to one (ui-details 56). The words on the left of
// that board are not to be read anywhere on them; nor are the names the platform has for the kinds.
type Tree = { [key: string]: string | Tree };
const SPACES = ["webServicePanel", "webServices", "webServiceSteps"];
function strings(locale: string): [string, string][] {
  const out: [string, string][] = [];
  const messages = i18n.global.getLocaleMessage(locale) as unknown as Tree;
  (function walk(tree: Tree, path: string) {
    for (const [key, value] of Object.entries(tree)) {
      const at = path ? `${path}.${key}` : key;
      if (typeof value === "string") out.push([at, value]);
      else if (value && typeof value === "object") walk(value, at);
    }
  })(Object.fromEntries(SPACES.map(space => [space, messages[space]!])), "");
  return out;
}
const offenders = (locale: string, pattern: RegExp) => strings(locale).filter(([, text]) => pattern.test(text)).map(([key, text]) => `${key} = ${text.slice(0, 60)}`);

describe("what the Web services panel says", () => {
  it("is there in every language", () => {
    const keys = strings("zh-CN").map(([key]) => key);
    expect(keys.length).toBeGreaterThan(500);
    for (const locale of SUPPORTED_LOCALES) expect(strings(locale).map(([key]) => key).sort(), locale).toEqual([...keys].sort());
  });
  it("never uses the words the board puts aside", () => {
    expect(offenders("zh-CN", /网站|项目|单元|部署|发布|回滚|制品|产物|出站|白名单|期限|续期/)).toEqual([]);
    expect(offenders("zh-TW", /網站|專案|單元|部署|發布|發佈|回滾|製品|產物|出站|白名單|期限|續期/)).toEqual([]);
    expect(offenders("en", /\bwebsites?\b|\bprojects?\b|\bunits?\b|\bdeploy|\brelease|\bpublish|\broll(s|ed|ing)? ?back|\bartifact|\begress|\b(allow|white)list|\blease|\brenew/i)).toEqual([]);
  });
  it("never names a kind as the platform does", () => {
    for (const locale of SUPPORTED_LOCALES) expect(offenders(locale, /\b(python|javascript|node|java|go)-web\b|\bws_|\bwu_/), locale).toEqual([]);
  });
  it("calls it a Web service, with that capital, in every language that writes it so", () => {
    for (const locale of ["zh-CN", "zh-TW", "en"]) expect(offenders(locale, /\bweb[ -]?services?\b/), locale).toEqual([]);
  });
  it("puts a record's counts of each kind in brackets as each language writes them", () => {
    const said = (locale: string) => i18n.global.t("webServicePanel.versions.changedParts", { changed: "C", parts: "P" }, { locale });
    expect(said("zh-CN")).toBe("C（P）");
    expect(said("en")).toBe("C (P)");
    for (const locale of ["zh-TW", "ja"]) expect(said(locale), locale).toBe("C（P）");
    for (const locale of ["de", "fr", "es"]) expect(said(locale), locale).toBe("C (P)");
    expect(said("ko")).toBe("C(P)");
  });
});
