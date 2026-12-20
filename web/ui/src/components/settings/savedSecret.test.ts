import { describe, expect, it } from "vitest";
import { SAVED_SECRET, holdsSavedSecret, isSavedSecret, renamedFrom, secretVariable } from "./savedSecret";

describe("the stand-in for a saved secret", () => {
  it("is the text the server sends (web/secretmask.go: savedSecret)", () => {
    expect(SAVED_SECRET).toBe("********");
  });

  it("is recognised only as a whole value", () => {
    expect(isSavedSecret(SAVED_SECRET)).toBe(true);
    for (const value of ["", "*******", "*********", ` ${SAVED_SECRET}`, "Bearer ********", null, undefined]) {
      expect(isSavedSecret(value)).toBe(false);
    }
  });

  it("is found inside an address, an argument or a block of JSON", () => {
    expect(holdsSavedSecret("https://user:********@h.example/v1?api_key=********")).toBe(true);
    expect(holdsSavedSecret("--token=********")).toBe(true);
    expect(holdsSavedSecret('{"api_key":"********"}')).toBe(true);
    for (const value of ["https://h.example/v1", "", null, undefined, "***"]) {
      expect(holdsSavedSecret(value)).toBe(false);
    }
  });
});

describe("secretVariable", () => {
  it("names a variable after a header or a flag", () => {
    expect(secretVariable("X-Api-Key")).toBe("X_API_KEY");
    expect(secretVariable("Authorization")).toBe("AUTHORIZATION");
    expect(secretVariable("  x-auth.token ")).toBe("X_AUTH_TOKEN");
  });

  it("never starts with a digit, and falls back when there is nothing to name it by", () => {
    expect(secretVariable("2fa-token")).toBe("_2FA_TOKEN");
    expect(secretVariable("令牌")).toBe("SECRET");
    expect(secretVariable("", "TOKEN")).toBe("TOKEN");
  });
});

describe("renamedFrom", () => {
  it("lists only the rows whose name differs from the one they are saved under", () => {
    expect(
      renamedFrom([
        { name: "gateway", savedName: "gw" },
        { name: " kept ", savedName: "kept" },
        { name: "fresh", savedName: "" },
        { name: "", savedName: "nameless" },
      ]),
    ).toEqual({ gateway: "gw" });
  });

  it("is empty when nothing was renamed", () => {
    expect(renamedFrom([{ name: "a", savedName: "a" }])).toEqual({});
  });
});
