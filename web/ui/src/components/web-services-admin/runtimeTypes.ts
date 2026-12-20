// What the "which types" section of the Web services settings page says: one row
// per kind and version the runner knows, with what it has and what it lacks.
import type { CapabilityView, ProfileInfo } from "@/api/webServicesAdmin";

/** A reason in the page's words (webServiceSettings.reason.*), or as the server wrote it. */
export interface TypeReason {
  /** The column it is about. */
  about: "build" | "run";
  key: string;
  params: Record<string, string>;
}

export interface TypeRow {
  id: string;
  name: string;
  /** "unknown": this platform does not build, whatever the type. */
  build: "yes" | "no" | "unknown";
  run: boolean;
  /** A service of this type can be made and started now. */
  usable: boolean;
  reason: TypeReason | null;
}

const NAMES: Record<string, string> = { "java-web": "Java", "go-web": "Go", "python-web": "Python", "node-web": "Node.js" };

/** A language and its version, never the internal name. */
export function typeName(profile: string, version: string): string {
  const plain = profile.replace(/-web$/, "");
  const name = NAMES[profile] ?? plain.charAt(0).toUpperCase() + plain.slice(1);
  return version ? `${name} ${version}` : name;
}

/** An image without the digest it is pinned by; a bare digest is cut short. */
function imageName(reference: string): string {
  const name = reference.replace(/@sha256:[0-9a-f]+$/, "");
  return /^sha256:[0-9a-f]{64}$/.test(name) ? name.slice(0, 19) : name;
}

// The sentences of webservice/docker_runner_profiles.go, registry.go,
// build_toolchain.go and policy.go. One that is not here is shown as it came.
const REASONS: { pattern: RegExp; about: TypeReason["about"]; key: string; params?: (match: RegExpExecArray) => Record<string, string> }[] = [
  { pattern: /^no run image is configured$/, about: "run", key: "noRunImage" },
  { pattern: /^run image (\S+) is not present on this Docker host$/, about: "run", key: "runImageMissing", params: (m) => ({ image: imageName(m[1]!) }) },
  { pattern: /^run image is built for (\S+), not (\S+)$/, about: "run", key: "runImageArch", params: (m) => ({ has: m[1]!, needs: m[2]! }) },
  { pattern: /^run image label (\S+) is (".*"), expected (".*")$/, about: "run", key: "runImageLabel", params: (m) => ({ label: m[1]!, has: m[2]!, needs: m[3]! }) },
  { pattern: /^run image does not declare the absolute path of (\S+) in label (\S+)$/, about: "run", key: "runImagePath", params: (m) => ({ program: m[1]!, label: m[2]! }) },
  { pattern: /^the runner's helper image (\S+) is not present on this Docker host$/, about: "run", key: "helperImage", params: (m) => ({ image: imageName(m[1]!) }) },
  { pattern: /^it needs a gateway that supports Web services$/, about: "run", key: "needsGateway" },
  { pattern: /^it is not installed on the runner$/, about: "run", key: "notInstalled" },
  { pattern: /^cannot build: build image (\S+) is not present on this Docker host$/, about: "build", key: "buildImageMissing", params: (m) => ({ image: imageName(m[1]!) }) },
  { pattern: /^cannot build: build image is built for (\S+), not (\S+)$/, about: "build", key: "buildImageArch", params: (m) => ({ has: m[1]!, needs: m[2]! }) },
  { pattern: /^cannot build: no build_commands are listed$/, about: "build", key: "noBuildCommands" },
  { pattern: /^cannot build: the dependencies volume (\S+) does not exist on this Docker host$/, about: "build", key: "dependenciesVolume", params: (m) => ({ volume: m[1]! }) },
];

export function typeReason(reason: string): TypeReason {
  for (const known of REASONS) {
    const match = known.pattern.exec(reason);
    if (match) return { about: known.about, key: known.key, params: known.params?.(match) ?? {} };
  }
  const build = /^cannot build: /.test(reason);
  return { about: build ? "build" : "run", key: "other", params: { reason: reason.replace(/^cannot build: /, "") } };
}

/** It starts what a build made, so without a build there is nothing to start. */
const startsResults = (info: ProfileInfo) => (info.default_start ?? []).some((argument) => argument.includes("{{ARTIFACT}}"));

export function typeRows(view: CapabilityView): TypeRow[] {
  const builds = canBuild(view);
  return view.profiles.map((info) => ({
    id: `${info.profile} ${info.version}`,
    name: typeName(info.profile, info.version),
    build: !builds ? "unknown" : info.build ? "yes" : "no",
    run: info.run,
    usable: info.run && (info.build || !startsResults(info)),
    reason: info.reason ? typeReason(info.reason) : null,
  }));
}

/** The runner builds, and it and the gateway are both new enough to say so. */
export function canBuild(view: CapabilityView): boolean {
  return view.negotiated && view.features.includes("build");
}

/** Which of the two has to be upgraded before Java, Go and builds can be used. */
export function upgradeNeeded(view: CapabilityView): "" | "both" | "runner" | "gateway" {
  if (canBuild(view)) return "";
  if (view.negotiated) return "runner";
  const old = (peer: string) => (view.notes ?? []).some((note) => note.startsWith(`the ${peer} does not report capabilities`));
  if (old("runner") !== old("gateway")) return old("runner") ? "runner" : "gateway";
  return "both";
}

/** The runner or the gateway did not answer this time; the list is its last answer. */
export function isStale(view: CapabilityView): boolean {
  return (view.notes ?? []).some((note) => note.includes("its last answer is kept"));
}
