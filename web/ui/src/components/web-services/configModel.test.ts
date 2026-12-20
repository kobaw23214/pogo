import { describe, expect, it } from "vitest";
import type { UnitConfig } from "@/api/webUnits";
import { nameProblem, platformWord, resourceChoices, resourceDefault, valueTooLong } from "./configModel";

const config = (resources: Partial<UnitConfig["resources"]>) => ({ resources: { own: {}, requested: {}, defaults: { cpus: 1, memory_mib: 512, pids: 128, start_timeout_seconds: 60 }, effective: {}, running: {}, limits: { cpus: 2, memory_mib: 2048, pids: 512, start_timeout_seconds: 300 }, ignored: [], ...resources } }) as unknown as UnitConfig;

describe("what a service may use", () => {
  it("offers round values up to the administrator's ceiling, never above it", () => {
    expect(resourceChoices("pids", 512)).toEqual([32, 64, 128, 256, 512]);
    expect(resourceChoices("memory_mib", 700)).toEqual([128, 256, 384, 512, 700]);
    expect(resourceChoices("cpus", 2, 0.3)).toEqual([0.25, 0.3, 0.5, 1, 1.5, 2]);
    expect(resourceChoices("cpus", 2, 4)).not.toContain(4);
  });
  it("takes what the manifest asks for as the default, unless it asks in vain", () => {
    expect(resourceDefault(config({ requested: { memory_mib: 768 } }), "memory_mib")).toBe(768);
    expect(resourceDefault(config({ requested: { memory_mib: 4096 } }), "memory_mib")).toBe(512);
    expect(resourceDefault(config({ requested: { cpus: 0.05 }, ignored: [{ field: "cpus", requested: 0.05, limit: 2, message: "" }] }), "cpus")).toBe(1);
  });
});

describe("variables", () => {
  it("refuses what the server would", () => {
    expect(nameProblem("GEO_KEY", [], [])).toBe("");
    expect(nameProblem("1ST", [], [])).toBe("nameInvalid");
    expect(nameProblem("A-B", [], [])).toBe("nameInvalid");
    expect(nameProblem("GEO_KEY", ["GEO_KEY"], [])).toBe("nameTaken");
    expect(nameProblem("SERVER_PORT", [], ["SERVER_PORT"])).toBe("namePlatform");
    for (const name of ["POGO_DATA_DIR", "PORT", "HOST", "HOME", "PATH", "LD_PRELOAD", "PYTHONUNBUFFERED"]) expect(nameProblem(name, [], []), name).toBe("namePlatform");
  });
  it("counts a value in bytes, as the server does", () => {
    expect(valueTooLong("a".repeat(8192))).toBe(false);
    expect(valueTooLong("中".repeat(2731))).toBe(true);
  });
  it("says what the platform puts in its own", () => {
    expect([platformWord("HOST"), platformWord("POGO_DATA_DIR"), platformWord("SERVER_PORT"), platformWord("PORT")]).toEqual(["platformAddress", "platformData", "platformPort", "platformPort"]);
  });
});
