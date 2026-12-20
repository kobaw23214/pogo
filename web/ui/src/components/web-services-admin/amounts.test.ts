import { describe, expect, it } from "vitest";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";
import { POLICY_FIELDS } from "./policyDraft";
import { sayAmount, sayNames } from "./amounts";

const say = (field: string, value: number, locale = "zh-CN") =>
  sayAmount((key, params, plural) => i18n.global.t(key, params, { plural, locale }), locale, field, value);

describe("amounts", () => {
  it("are written as the board writes them", () => {
    expect([say("cpus", 1), say("max_cpus", 0.5), say("build_cpus", 8)]).toEqual(["1 核", "0.5 核", "8 核"]);
    expect([say("memory_mib", 512), say("max_memory_mib", 2048), say("build_disk_mib", 32768)]).toEqual(["512 MB", "2 GB", "32 GB"]);
    expect([say("build_seconds", 600), say("build_seconds", 3600)]).toEqual(["10 分钟", "60 分钟"]);
    expect([say("max_start_timeout_seconds", 300), say("start_timeout_seconds", 60)]).toEqual(["300 秒", "60 秒"]);
    expect([say("max_pids_limit", 512), say("max_pids_limit", 32768), say("internal_port", 8080)]).toEqual(["512", "32768", "8080"]);
    expect([say("max_services_per_user", 10), say("max_builds_per_user", 4)]).toEqual(["10 个", "4 个"]);
    expect([say("default_lease_seconds", 7200), say("default_lease_seconds", 86400), say("max_service_lease_seconds", 30 * 86400), say("max_service_lease_seconds", 0)])
      .toEqual(["2 小时", "1 天", "30 天", "不过期"]);
  });

  it("round nothing away: an uneven number is said in a smaller unit", () => {
    expect([say("memory_mib", 1536), say("memory_mib", 1100), say("memory_mib", 1280)]).toEqual(["1.5 GB", "1100 MB", "1.25 GB"]);
    expect([say("build_seconds", 90), say("default_lease_seconds", 5400), say("default_lease_seconds", 43210)]).toEqual(["90 秒", "90 分钟", "43210 秒"]);
    expect(say("cpus", 1.25)).toBe("1.25 核");
  });

  it("agree with their number in the languages that inflect", () => {
    expect([say("cpus", 1, "en"), say("cpus", 0.5, "en"), say("cpus", 2, "en")]).toEqual(["1 core", "0.5 cores", "2 cores"]);
    expect([say("build_seconds", 60, "de"), say("build_seconds", 600, "de")]).toEqual(["1 Minute", "10 Minuten"]);
    expect([say("default_lease_seconds", 86400, "fr"), say("default_lease_seconds", 3 * 86400, "fr")]).toEqual(["1 jour", "3 jours"]);
    expect(say("memory_mib", 1536, "de")).toBe("1,5 GB");
  });

  it("have a form for every field, in every language", () => {
    for (const locale of SUPPORTED_LOCALES) for (const field of POLICY_FIELDS) {
      const text = say(field, 3, locale);
      expect(text, `${locale} ${field}`).toMatch(/3/);
      expect(text, `${locale} ${field}`).not.toMatch(/webServiceSettings|\||\{/);
    }
  });
});

describe("a row of names", () => {
  it("is cut short after three", () => {
    expect(sayNames(["工作台", "报表"], "zh-CN")).toBe("工作台、报表");
    expect(sayNames(["a", "b", "c", "d"], "en")).toBe("a, b, c…");
    expect(sayNames(["a", "b", "c", "d"], "ja", 4)).toBe("a、b、c、d");
  });
});
