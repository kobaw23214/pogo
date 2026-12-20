import { describe, expect, it } from "vitest";
import type { CapabilityView, ServiceLimits, WebServicePolicy, WebServicesState } from "@/api/webServicesAdmin";
import { changedFields, choicesFor, choose, draftKey, draftValue, policySheet, POLICY_FIELDS, rebase, savedValue, stored, withField } from "./policyDraft";

const policy = (over: Partial<WebServicePolicy> = {}): WebServicePolicy => ({
  default_lease_seconds: 7200, max_per_session: 2, max_per_user: 4, max_total: 16, internal_port: 8080, cpus: 1, memory_mib: 512, ...over,
});
const limits = (over: Partial<ServiceLimits> = {}): ServiceLimits => ({
  max_cpus: 2, max_memory_mib: 2048, max_pids_limit: 512, max_start_timeout_seconds: 300, max_services_per_user: 10, max_service_lease_seconds: 0, max_builds_per_user: 4, ...over,
});
const state = (settings: WebServicePolicy, over: Partial<WebServicesState> = {}): WebServicesState => ({
  settings, limits: limits(), build_limits: { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 },
  usage: { total: 0, users: {}, sessions: {} }, profiles: [], restarting: [], ...over,
});
const view = (over: Partial<CapabilityView> = {}): CapabilityView => ({ profiles: [], features: ["build"], negotiated: true, build_limits: { cpus: 2, memory_mib: 2048, seconds: 600, disk_mib: 4096 }, ...over });
const sheet = (saved: WebServicePolicy, draft: WebServicePolicy = saved, over: Partial<WebServicesState> = {}, seen: CapabilityView | null = view()) => policySheet(state(saved, over), draft, seen);
const offered = (of: ReturnType<typeof sheet>, field: Parameters<typeof choicesFor>[1]) => choicesFor(of, field).map((choice) => choice.value);
const usable = (of: ReturnType<typeof sheet>, field: Parameters<typeof choicesFor>[1]) => choicesFor(of, field).filter((choice) => !choice.disabled).map((choice) => choice.value);

describe("a draft of the policy", () => {
  it("counts a field as changed by its number; a field that is absent and one that is zero are the same", () => {
    expect(changedFields(policy(), policy())).toEqual([]);
    expect(changedFields(policy(), policy({ max_cpus: 0, build_seconds: 0 }))).toEqual([]);
    expect(changedFields(policy({ max_cpus: 4 }), policy({ cpus: 2 }))).toEqual(["cpus", "max_cpus"]);
  });

  it("takes a field out rather than sending a zero, and keeps fields it does not know", () => {
    const known = policy({ max_service_lease_seconds: 86400 });
    expect("max_service_lease_seconds" in withField(known, "max_service_lease_seconds", 0)).toBe(false);
    const newer = { ...policy(), from_a_newer_server: 3 } as WebServicePolicy;
    expect(withField(newer, "cpus", 2)).toEqual({ ...newer, cpus: 2 });
  });

  it("keeps its own changes when somebody else saved in between, and takes over the rest", () => {
    const before = policy({ max_cpus: 4 });
    const draft = withField(withField(before, "cpus", 2), "max_cpus", 0);
    const after = policy({ max_cpus: 4, max_total: 32, memory_mib: 1024, cpus: 0.5 });
    expect(rebase(draft, before, after)).toEqual(policy({ max_total: 32, memory_mib: 1024, cpus: 2 }));
  });

  it("is told apart from another by what it asks for, and by what is saved", () => {
    expect(draftKey(policy(), policy({ cpus: 2 }))).toBe(draftKey(policy({ max_cpus: 0 }), policy({ cpus: 2 })));
    expect(draftKey(policy(), policy({ cpus: 2 }))).not.toBe(draftKey(policy(), policy({ cpus: 4 })));
    expect(draftKey(policy(), policy({ cpus: 2 }))).not.toBe(draftKey(policy({ max_total: 8 }), policy({ cpus: 2, max_total: 8 })));
  });
});

describe("a field that is not set", () => {
  it("shows what the server resolves a ceiling to", () => {
    const of = sheet(policy());
    expect([savedValue(of, "max_cpus"), savedValue(of, "max_memory_mib"), savedValue(of, "max_pids_limit"), savedValue(of, "max_builds_per_user")]).toEqual([2, 2048, 512, 4]);
    // Never, which is also zero when it is said out loud.
    expect(savedValue(of, "max_service_lease_seconds")).toBe(0);
  });

  it("shows the runner's number for a build, set or not", () => {
    const of = sheet(policy({ build_cpus: 4 }), policy(), {}, view({ build_limits: { cpus: 3, memory_mib: 1024, seconds: 900, disk_mib: 2048 } }));
    expect(savedValue(of, "build_cpus")).toBe(4);
    expect(draftValue(of, "build_cpus")).toBe(3);
    expect(draftValue(of, "build_seconds")).toBe(900);
  });

  it("shows what the next build would get when the runner's own numbers could not be read", () => {
    const of = sheet(policy({ build_cpus: 4 }), policy({ build_cpus: 4 }), { build_limits: { cpus: 4, memory_mib: 2048, seconds: 600, disk_mib: 4096 } }, null);
    expect(draftValue(of, "build_memory_mib")).toBe(2048);
    expect(draftValue(of, "build_cpus")).toBe(4);
  });

  it("follows the preview: a ceiling that is not set moves with the default it bounds", () => {
    // Saved with a default of 4, so the ceiling that is not set came to 4; with
    // the default back at 1 the server says it comes to 2.
    const saved = policy({ cpus: 4 });
    const resolved = state(saved, { limits: limits({ max_cpus: 4 }) });
    const draft = withField(saved, "cpus", 1);
    expect(draftValue(policySheet(resolved, draft, view()), "max_cpus")).toBe(4);
    const of = policySheet(resolved, draft, view(), limits({ max_cpus: 2 }));
    expect(draftValue(of, "max_cpus")).toBe(2);
    // What is in force now has not moved.
    expect(savedValue(of, "max_cpus")).toBe(4);
  });

  it("is not mistaken for the draft's number: a preview repeats what the draft sets", () => {
    const draft = withField(policy(), "max_cpus", 4);
    const of = policySheet(state(policy()), draft, view(), limits({ max_cpus: 4 }));
    expect(savedValue(of, "max_cpus")).toBe(2);
    expect(choose(of, "max_cpus", 4)).toEqual(draft);
    expect(changedFields(policy(), choose(of, "max_cpus", 2))).toEqual([]);
  });
});

describe("choosing a value", () => {
  it("puts a field back exactly as it is saved when the value in force is chosen again", () => {
    const changed = choose(sheet(policy()), "max_cpus", 4);
    expect(changed.max_cpus).toBe(4);
    const back = choose(sheet(policy(), changed), "max_cpus", 2);
    expect("max_cpus" in back).toBe(false);
    expect(changedFields(policy(), back)).toEqual([]);
  });

  it("follows the runner when a build's own number is chosen, and sets any other", () => {
    const saved = policy({ build_seconds: 1800 });
    const own = choose(sheet(saved), "build_seconds", 600);
    expect("build_seconds" in own).toBe(false);
    expect(changedFields(saved, own)).toEqual(["build_seconds"]);
    expect(choose(sheet(saved), "build_seconds", 1200).build_seconds).toBe(1200);
    // Saved as a number that happens to be the runner's: choosing it changes nothing.
    const same = policy({ build_seconds: 600 });
    expect(choose(sheet(same, choose(sheet(same), "build_seconds", 900)), "build_seconds", 600)).toEqual(same);
  });

  it("takes a standing service's lifetime away again", () => {
    const saved = policy({ max_service_lease_seconds: 30 * 86400 });
    const never = choose(sheet(saved), "max_service_lease_seconds", 0);
    expect(stored(never, "max_service_lease_seconds")).toBe(0);
    expect("max_service_lease_seconds" in never).toBe(false);
    expect(changedFields(saved, never)).toEqual(["max_service_lease_seconds"]);
  });
});

describe("what a list offers", () => {
  it("stops where the design says: 8 cores, 16 GB, 60 minutes and 32 GB for a build", () => {
    const of = sheet(policy());
    const last = (field: Parameters<typeof choicesFor>[1]) => offered(of, field).slice(-1)[0];
    expect([last("build_cpus"), last("build_memory_mib"), last("build_seconds"), last("build_disk_mib")]).toEqual([8, 16384, 3600, 32768]);
  });

  it("always has the values in force, however odd", () => {
    const saved = policy({ internal_port: 7777, default_lease_seconds: 43210, max_total: 10000, build_cpus: 3 });
    const of = sheet(saved, withField(saved, "internal_port", 3000));
    expect(offered(of, "internal_port")).toContain(7777);
    expect(offered(of, "internal_port")).toContain(3000);
    expect(offered(of, "default_lease_seconds")).toContain(43210);
    expect(offered(of, "max_total").slice(-1)).toEqual([10000]);
    expect(offered(of, "build_cpus")).toEqual([0.5, 1, 2, 3, 4, 8]);
    for (const field of POLICY_FIELDS) expect(offered(of, field), field).toEqual([...offered(of, field)].sort((a, b) => a - b));
  });

  it("keeps a build's number beyond where the list stops, and lets it be chosen again", () => {
    // The server takes up to 64 cores, 256 GB, 24 hours and 1 TB; an API call may have set any of it.
    const saved = policy({ build_cpus: 64, build_memory_mib: 262144, build_seconds: 86400, build_disk_mib: 1048576 });
    const of = sheet(saved);
    const fields = ["build_cpus", "build_memory_mib", "build_seconds", "build_disk_mib"] as const;
    expect(fields.map((field) => draftValue(of, field))).toEqual([64, 262144, 86400, 1048576]);
    expect(fields.map((field) => usable(of, field).slice(-2))).toEqual([[8, 64], [16384, 262144], [3600, 86400], [32768, 1048576]]);
    for (const field of fields) {
      const lower = choose(of, field, offered(of, field)[0]!);
      expect(changedFields(saved, lower), field).toEqual([field]);
      // Still in the list with the draft moved on, and choosing it is no change.
      expect(offered(sheet(saved, lower), field), field).toContain(saved[field]);
      expect(choose(sheet(saved, lower), field, saved[field]!), field).toEqual(saved);
    }
  });

  it("shows a runner's own number beyond where the list stops as what it is", () => {
    const of = sheet(policy(), undefined, {}, view({ build_limits: { cpus: 16, memory_mib: 65536, seconds: 7200, disk_mib: 65536 } }));
    expect(choicesFor(of, "build_cpus").filter((choice) => choice.isDefault).map((choice) => choice.value)).toEqual([16]);
    expect([draftValue(of, "build_cpus"), draftValue(of, "build_memory_mib"), draftValue(of, "build_seconds"), draftValue(of, "build_disk_mib")]).toEqual([16, 65536, 7200, 65536]);
  });

  it("marks the runner's own number, which need not be one of the usual ones", () => {
    const of = sheet(policy({ build_memory_mib: 4096 }), undefined, {}, view({ build_limits: { cpus: 2, memory_mib: 3072, seconds: 600, disk_mib: 4096 } }));
    expect(choicesFor(of, "build_memory_mib").filter((choice) => choice.isDefault).map((choice) => choice.value)).toEqual([3072]);
    expect(choicesFor(of, "cpus").some((choice) => choice.isDefault)).toBe(false);
  });

  it("offers never only where it means something, whatever the server leaves out", () => {
    for (const of of [sheet(policy()), policySheet(state(policy(), { limits: undefined, build_limits: undefined }), policy(), null)]) {
      expect(POLICY_FIELDS.filter((field) => offered(of, field).includes(0))).toEqual(["max_service_lease_seconds"]);
    }
  });

  it("holds a default to its ceiling and a ceiling to its default", () => {
    const of = sheet(policy({ cpus: 1, memory_mib: 1024 }));
    expect(usable(of, "cpus")).toEqual([0.25, 0.5, 1, 2]);
    expect(usable(of, "max_cpus")).toEqual([1, 2, 4, 8]);
    expect(usable(of, "memory_mib")).toEqual([128, 256, 512, 1024, 2048]);
    expect(usable(of, "max_memory_mib")).toEqual([1024, 2048, 4096, 8192, 16384]);
    // Once the ceiling is raised, the default may follow.
    expect(usable(sheet(policy(), choose(of, "max_cpus", 8)), "cpus")).toEqual([0.25, 0.5, 1, 2, 4, 8]);
  });
});
