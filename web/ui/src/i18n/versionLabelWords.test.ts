import { describe, expect, it } from "vitest";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";

// A version of a Web service is called v2.1.0 (components/web-services/versionLabel.ts), the same in
// every language: the words around it no longer count it ("第 8 版", "version 8"). Where German, French
// and Spanish keep their word for a version before it, a pronoun later in the sentence goes back to it.
type Tree = { [key: string]: string | Tree };
const SPACES = ["webServicePanel", "webServiceSteps", "webServiceAsk"];
function strings(locale: string): Map<string, string> {
  const out = new Map<string, string>();
  const messages = i18n.global.getLocaleMessage(locale) as unknown as Tree;
  (function walk(tree: Tree, path: string) {
    for (const [key, value] of Object.entries(tree)) {
      const at = path ? `${path}.${key}` : key;
      if (typeof value === "string") out.set(at, value);
      else if (value && typeof value === "object") walk(value, at);
    }
  })(Object.fromEntries(SPACES.map(space => [space, messages[space]!])), "");
  return out;
}
/** A word for a version right before a placeholder, as each language had it; a count of versions ("버전 {n}개") is not one. */
const COUNTED: Record<string, RegExp> = {
  "zh-CN": /第 ?\{\w+\} ?版/, "zh-TW": /第 ?\{\w+\} ?版/, ja: /バージョン ?\{\w+\}/, ko: /버전 \{\w+\}(?!개)/,
  en: /\b[Vv]ersion \{\w+\}/, de: /\bVersion \{\w+\}/, fr: /\b[Vv]ersion \{\w+\}/, es: /\b[Vv]ersión \{\w+\}/,
};
/** Where the word stays: a pronoun after it goes back to it. */
const KEPT: Record<string, string[]> = {
  de: ["webServicePanel.versions.copied", "webServicePanel.swap.plain", "webServicePanel.build.fixDraftN", "webServicePanel.exporting.noResult", "webServicePanel.importing.originUnknown",
    "webServicePanel.copy.behindPlain", "webServiceSteps.details.changes", "webServiceSteps.card.basedOn"],
  fr: ["webServicePanel.exporting.noResult"],
  es: ["webServicePanel.exporting.noResult", "webServicePanel.build.fixDraftN"],
};

describe("a version of a Web service, in words", () => {
  it("is called by its label: the words around it do not count it", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const counted = [...strings(locale)].filter(([key, text]) => COUNTED[locale].test(text) && !(KEPT[locale] ?? []).includes(key)).map(([key, text]) => `${key} = ${text}`);
      expect(counted, locale).toEqual([]);
    }
    // Counts of versions stay counts.
    expect(strings("zh-CN").get("webServicePanel.versions.total")).toBe("共 {n} 版");
  });
  it("has its field and its refusals in every language, with the same placeholders", () => {
    const keys = ["label.field", "label.hint", "label.invalid", "label.taken", "label.notHigher", "reason.labelInvalid", "reason.labelTaken", "reason.labelNotHigher"].map(key => `webServicePanel.${key}`);
    const placeholders = (text: string | undefined) => [...(text ?? "").matchAll(/\{(\w+)\}/g)].map(match => match[1]).sort();
    const source = strings("zh-CN");
    for (const locale of SUPPORTED_LOCALES) {
      const words = strings(locale);
      for (const key of keys) {
        expect(words.get(key), `${locale} ${key}`).toBeTruthy();
        expect(placeholders(words.get(key)), `${locale} ${key}`).toEqual(placeholders(source.get(key)));
      }
    }
  });
  it("is said in a sentence as it is written, v2.1.0, in every language", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const said = i18n.global.t("webServicePanel.build.rolledBackN", { n: "v2.1.0", back: "v2.0.0" }, { locale });
      expect(said, locale).toContain("v2.1.0"); expect(said, locale).toContain("v2.0.0");
      expect(i18n.global.t("webServicePanel.version", { n: "v2.1.0" }, { locale }), locale).toBe("v2.1.0");
    }
    expect(i18n.global.t("webServicePanel.line.wentBack", { n: "v8.0.0", m: "v7.1.0" }, { locale: "zh-CN" })).toBe("v8.0.0 没起来，已退回 v7.1.0");
    expect(i18n.global.t("webServiceSteps.card.title", { name: "订单", n: "v3.0.0" }, { locale: "zh-CN" })).toBe("把“订单”换成 v3.0.0 吗？");
    expect(i18n.global.t("webServicePanel.versionCurrent", { n: "v3.0.0" }, { locale: "zh-CN" })).toBe("v3.0.0（当前）");
  });
});
