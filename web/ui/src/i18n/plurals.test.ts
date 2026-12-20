import { describe, expect, it } from "vitest";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";

// Counted phrases on the work line and the confirmation card. The line of
// every one-step run used to read "1 steps" in English; the languages that
// inflect for number now carry both forms, and the caller passes the count.
const say = (key: string, n: number, locale: string) => i18n.global.t(key, { n }, { plural: n, locale });
const COUNTED = ["workLog.steps", "workLog.stepsDone", "workLog.files", "gateCard.addedLines", "gateCard.removedLines", "gateCard.moreLines"];

describe("counted phrases", () => {
  it("are singular for one and plural for more in English", () => {
    expect([1, 2, 6].map(n => say("workLog.steps", n, "en"))).toEqual(["1 step", "2 steps", "6 steps"]);
    expect([1, 3].map(n => say("workLog.stepsDone", n, "en"))).toEqual(["1 step done", "3 steps done"]);
    expect([1, 2].map(n => say("workLog.files", n, "en"))).toEqual(["1 file changed", "2 files changed"]);
    expect([1, 5].map(n => say("gateCard.addedLines", n, "en"))).toEqual(["+1 line", "+5 lines"]);
    expect([1, 5].map(n => say("gateCard.removedLines", n, "en"))).toEqual(["−1 line", "−5 lines"]);
    expect([1, 40].map(n => say("gateCard.moreLines", n, "en"))).toEqual(["1 more line not shown", "40 more lines not shown"]);
  });

  it("are inflected in German, French and Spanish too", () => {
    expect([1, 2].map(n => say("workLog.steps", n, "de"))).toEqual(["1 Schritt", "2 Schritte"]);
    expect([1, 2].map(n => say("workLog.files", n, "de"))).toEqual(["1 Datei geändert", "2 Dateien geändert"]);
    expect([1, 2].map(n => say("workLog.steps", n, "fr"))).toEqual(["1 étape", "2 étapes"]);
    expect([1, 2].map(n => say("gateCard.addedLines", n, "fr"))).toEqual(["+1 ligne", "+2 lignes"]);
    expect([1, 2].map(n => say("workLog.steps", n, "es"))).toEqual(["1 paso", "2 pasos"]);
    expect([1, 2].map(n => say("workLog.stepsDone", n, "es"))).toEqual(["1 paso completado", "2 pasos completados"]);
  });

  it("never shows the separator between the two forms, in any language", () => {
    for (const locale of SUPPORTED_LOCALES) for (const key of COUNTED) for (const n of [1, 2, 11]) {
      const text = say(key, n, locale);
      expect(text, `${locale} ${key} ${n}`).not.toContain("|");
      expect(text, `${locale} ${key} ${n}`).toContain(String(n));
    }
  });

  it("keeps the one form of the languages that have one", () => {
    expect([1, 6].map(n => say("workLog.steps", n, "zh-CN"))).toEqual(["1 步", "6 步"]);
    expect([1, 6].map(n => say("workLog.stepsDone", n, "zh-CN"))).toEqual(["已完成 1 步", "已完成 6 步"]);
    expect(say("workLog.files", 1, "zh-CN")).toBe("改动 1 个文件");
    expect(say("workLog.steps", 1, "ja")).toBe("1 ステップ");
  });
});

describe("the Storage page's counts", () => {
  const files = (key: string, n: number, locale: string) => i18n.global.t(key, { files: n, n, size: "1 MB", time: "t" }, { plural: n, locale });
  it("say one file and many files in the languages that inflect, never 'file(s)'", () => {
    expect([1, 3].map((n) => files("settingsDialog.storageUsage", n, "en"))).toEqual(["Current usage: 1 file, 1 MB", "Current usage: 3 files, 1 MB"]);
    expect([1, 3].map((n) => files("settingsDialog.pruneDone", n, "de"))).toEqual(["1 Datei entfernt (1 MB)", "3 Dateien entfernt (1 MB)"]);
    for (const locale of SUPPORTED_LOCALES) for (const key of ["settingsDialog.storageUsage", "settingsDialog.storageLastSweep", "settingsDialog.pruneDone"]) for (const n of [1, 2]) {
      const text = files(key, n, locale);
      expect(text, `${locale} ${key} ${n}`).not.toMatch(/\(s\)|\(en\)|\|/);
    }
  });
});
