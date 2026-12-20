import { describe,expect,it } from "vitest";
import { computerEndReason, computerFailureKey, computerStepKey } from "./computerFailure";
import { gt, setLocale, SUPPORTED_LOCALES } from "@/i18n";
describe("desktop failure reasons", () => {
  it.each([
    ["TARGET_CHANGED", "computerWindowChanged"], ["DESKTOP_UNAVAILABLE", "computerCaptureUnavailable"],
    ["DESKTOP_PROTECTED", "computerProtected"], ["LOCKED", "computerLocked"],
    ["STALE_OBSERVATION", "computerStale"], ["TIMEOUT", "computerExpired"],
    ["REVOKED", "computerRevoked"], ["USER_STOP", "computerStopped"], ["LOCAL_FAILURE", "computerLocalFailure"],
  ])("explains %s without blaming the model", (code,key) => {
    expect(computerEndReason("transport_error", code)).toBe("transport_error");
    expect(computerFailureKey("computer_control", code)).toBe(key);
    expect(computerStepKey("[cite:S1 | computer | computer]\n" + code + "\n\n[Stored result: R1]")).toBe(key);
    expect(computerStepKey("provider: " + code)).toBeUndefined();
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      expect(gt("runNotice.reason." + key)).not.toContain("runNotice.reason.");
    }
    setLocale("zh-CN");
  });
});
