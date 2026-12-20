import { describe, expect, it } from "vitest";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";

// The wording table (ui-details 34), as far as a machine can hold it. Each
// rule here was a slip found on the pages; the catalog of server errors
// (hostErrors) repeats the server's own text and is not judged.
type Tree = { [key: string]: string | Tree };
function strings(locale: string): [string, string][] {
  const out: [string, string][] = [];
  (function walk(tree: Tree, path: string) {
    for (const [key, value] of Object.entries(tree)) {
      const at = path ? `${path}.${key}` : key;
      if (typeof value === "string") out.push([at, value]);
      else if (value && typeof value === "object") walk(value, at);
    }
  })(i18n.global.getLocaleMessage(locale) as unknown as Tree, "");
  return out.filter(([key]) => !key.startsWith("hostErrors."));
}
const offenders = (locale: string, pattern: RegExp, allow: (key: string) => boolean = () => false) =>
  strings(locale).filter(([key, text]) => pattern.test(text) && !allow(key)).map(([key, text]) => `${key} = ${text.slice(0, 60)}`);

describe("the wording table", () => {
  it("has every language loaded", () => {
    for (const locale of SUPPORTED_LOCALES) expect(strings(locale).length, locale).toBeGreaterThan(5000);
  });

  it("says 技能 in Chinese, スキル in Japanese and 스킬 in Korean, not Skill in the middle of a sentence", () => {
    const skill = /(?<![A-Za-z./\-_])Skills?(?![A-Za-z\-_.:])/;
    // Two workflow hints are English sentences in every language.
    const english = (key: string) => key.startsWith("workflowDiagnostics.hints.");
    for (const locale of ["zh-CN", "zh-TW", "ja", "ko"]) expect(offenders(locale, skill, english), locale).toEqual([]);
  });

  it("uses the one word for loading, retrying and a lost connection in Chinese", () => {
    expect(offenders("zh-CN", /加载中|^加载…$/)).toEqual([]);
    expect(offenders("zh-CN", /再试(?!跑)/)).toEqual([]);
    expect(offenders("zh-CN", /连接(已|暂时)?中断/)).toEqual([]);
    expect(offenders("zh-CN", /工具审批|审批闸门|放行/)).toEqual([]);
  });

  it("writes a state as 正在…, and a button as what it does", () => {
    // A button's label while it works. 思考中 and 上传中 stay: the boards write them so (15, 21).
    expect(offenders("zh-CN", /(保存|删除|清空|添加|创建|修改|生成|连接|处理|恢复)中…/)).toEqual([]);
    expect(offenders("zh-CN", /^运行中$/)).toEqual([]);
    // "确认移除", "确认删除" on a button say "confirm"; the button says the action.
    expect(offenders("zh-CN", /^确认移除$/)).toEqual([]);
  });

  it("deletes what is gone afterwards and removes what only leaves a place", () => {
    // The card's menu says 删除 for an Agent; its confirmation said 移除.
    for (const [locale, word] of [["zh-CN", /移除这(位|个) Agent/], ["en", /Remove this Agent/]] as const) expect(offenders(locale, word), locale).toEqual([]);
    expect(offenders("zh-CN", /移除头像|记忆已移除|移除字段|移除选项/)).toEqual([]);
  });

  it("never replaces a word inside another: uploading and downloading keep their own words", () => {
    // A blanket "ロード中 → 読み込み中" once turned アップロード中 into アップ読み込み中.
    expect(offenders("ja", /アップ読み込み|ダウン読み込み|[゠-ヿ]読み込み中|[゠-ヿ]再試行/)).toEqual([]);
    expect(offenders("ko", /업불러|다운불러|[가-힣]불러오는 중/)).toEqual([]);
    expect(offenders("ja", /アップロード中/).length).toBeGreaterThan(0);
    expect(offenders("ko", /업로드 중/).length).toBeGreaterThan(0);
  });
});
