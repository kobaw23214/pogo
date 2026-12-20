import { describe, expect, it } from "vitest";
import { messageCatalogs } from "@/i18n";
import type { CapabilityView, ProfileInfo } from "@/api/webServicesAdmin";
import { canBuild, isStale, typeName, typeReason, typeRows, upgradeNeeded } from "./runtimeTypes";

const info = (over: Partial<ProfileInfo> = {}): ProfileInfo => ({ profile: "python-web", version: "3.11", run: true, build: true, default_start: ["python3", "app.py"], ...over });
const view = (profiles: ProfileInfo[], over: Partial<CapabilityView> = {}): CapabilityView => ({ profiles, features: ["build", "artifact-launch"], negotiated: true, ...over });
const java = (over: Partial<ProfileInfo> = {}) => info({ profile: "java-web", version: "17", default_start: ["java", "-jar", "{{ARTIFACT}}"], ...over });
const digest = `sha256:${"0123456789abcdef".repeat(4)}`;

describe("the name of a type", () => {
  it("is a language and its version, never the internal name", () => {
    expect([typeName("java-web", "17"), typeName("go-web", "1.26"), typeName("python-web", "3.11"), typeName("node-web", "24")])
      .toEqual(["Java 17", "Go 1.26", "Python 3.11", "Node.js 24"]);
    // A runner from before the registry names no version; a later one may know a type this page does not.
    expect([typeName("python-web", ""), typeName("ruby-web", "3.4")]).toEqual(["Python", "Ruby 3.4"]);
  });
});

describe("what a type has and lacks", () => {
  it("can be used when it runs", () => {
    expect(typeRows(view([info()]))[0]).toMatchObject({ name: "Python 3.11", build: "yes", run: true, usable: true, reason: null });
    expect(typeRows(view([info({ run: false, build: false, reason: "no run image is configured" })]))[0]).toMatchObject({ run: false, usable: false, reason: { about: "run", key: "noRunImage" } });
  });

  it("cannot be used without a build when it starts what a build made", () => {
    const reason = `cannot build: build image pogo-web-build-java17@${digest} is not present on this Docker host`;
    expect(typeRows(view([java({ build: false, reason })]))[0]).toMatchObject({ build: "no", run: true, usable: false, reason: { about: "build", key: "buildImageMissing", params: { image: "pogo-web-build-java17" } } });
    // Python starts its source as it is.
    expect(typeRows(view([info({ build: false, reason: "cannot build: no build_commands are listed" })]))[0]).toMatchObject({ build: "no", usable: true });
  });

  it("is not said to lack a build environment where nothing is built at all", () => {
    const old = view([info({ version: "", build: false })], { negotiated: false, features: [] });
    expect(typeRows(old)[0]).toMatchObject({ name: "Python", build: "unknown", run: true, usable: true });
    expect(typeRows(view([info({ build: false })], { features: ["loopback-network"] }))[0]!.build).toBe("unknown");
  });
});

describe("a reason", () => {
  const cases: [string, string, "build" | "run", Record<string, string>][] = [
    ["no run image is configured", "noRunImage", "run", {}],
    [`run image pogo-web-java17@${digest} is not present on this Docker host`, "runImageMissing", "run", { image: "pogo-web-java17" }],
    [`run image ${digest} is not present on this Docker host`, "runImageMissing", "run", { image: "sha256:0123456789ab" }],
    ["run image is built for amd64, not arm64", "runImageArch", "run", { has: "amd64", needs: "arm64" }],
    ['run image label io.pogo.web.profile is "", expected "java-web"', "runImageLabel", "run", { label: "io.pogo.web.profile", has: '""', needs: '"java-web"' }],
    ["run image does not declare the absolute path of java in label io.pogo.web.java", "runImagePath", "run", { program: "java", label: "io.pogo.web.java" }],
    ["the runner's helper image pogo-web-python:3.11 is not present on this Docker host", "helperImage", "run", { image: "pogo-web-python:3.11" }],
    ["it needs a gateway that supports Web services", "needsGateway", "run", {}],
    ["it is not installed on the runner", "notInstalled", "run", {}],
    [`cannot build: build image ${digest} is not present on this Docker host`, "buildImageMissing", "build", { image: "sha256:0123456789ab" }],
    ["cannot build: build image is built for amd64, not arm64", "buildImageArch", "build", { has: "amd64", needs: "arm64" }],
    ["cannot build: no build_commands are listed", "noBuildCommands", "build", {}],
    ["cannot build: the dependencies volume pogo-deps does not exist on this Docker host", "dependenciesVolume", "build", { volume: "pogo-deps" }],
  ];
  it.each(cases)("%s", (reason, key, about, params) => {
    expect(typeReason(reason)).toEqual({ about, key, params });
  });

  it("has words in the language pack, whichever it is", () => {
    const words = (messageCatalogs["zh-CN"].webServiceSettings as Record<string, Record<string, string>>).reason!;
    expect(Object.keys(words).sort()).toEqual([...new Set(cases.map(([, key]) => key))].sort());
  });

  it("the page does not know is shown as it came", () => {
    expect(typeReason("the image has moved")).toEqual({ about: "run", key: "other", params: { reason: "the image has moved" } });
    expect(typeReason("cannot build: it is Tuesday")).toEqual({ about: "build", key: "other", params: { reason: "it is Tuesday" } });
  });
});

describe("an older platform", () => {
  const runner = "the runner does not report capabilities; only its profile list is used";
  const gateway = "the gateway does not report capabilities; Web services features stay off until it does";
  it("says what to upgrade", () => {
    const old = (notes: string[]) => view([info({ version: "" })], { negotiated: false, features: [], notes });
    expect([upgradeNeeded(old([runner, gateway])), upgradeNeeded(old([runner])), upgradeNeeded(old([gateway])), upgradeNeeded(old([]))]).toEqual(["both", "runner", "gateway", "both"]);
    // New enough to answer, not new enough to build.
    expect(upgradeNeeded(view([info()], { features: ["loopback-network"] }))).toBe("runner");
    expect([upgradeNeeded(view([info()])), canBuild(view([info()]))]).toEqual(["", true]);
  });

  it("is not a platform that failed to answer just now", () => {
    expect(isStale(view([info()], { notes: ["the runner's capabilities could not be read; its last answer is kept"] }))).toBe(true);
    expect(isStale(view([info()], { notes: [gateway] }))).toBe(false);
  });
});
