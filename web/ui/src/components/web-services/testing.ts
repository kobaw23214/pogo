import type { BuildRun, UnitVersion, WebUnit } from "@/api/webUnits";
import type { WebServiceRecord } from "@/api/webServices";

/** Test data for the Web services panel, shaped as the server answers (pogo/web/web_units.go, web_services.go). */
export const NOW = Date.parse("2026-11-25T10:00:00+08:00");
export const at = (ago = 0) => new Date(NOW - ago).toISOString();
export const MINUTE = 60_000, HOUR = 60 * MINUTE, DAY = 24 * HOUR;

export const aUnit = (extra: Partial<WebUnit> = {}): WebUnit => ({
  id: "unit-1", name: "Orders", agent: "ag_1", slot_name: "unit-1", origin: "new", profile: "java-web", profile_version: "17", builds: true, service_id: "ws_1",
  state: "ready", running: true, busy: false, generation: 9, current_version: 7, latest_version: 7, started_at: at(3 * DAY), created_at: at(30 * DAY), updated_at: at(HOUR), ...extra,
});
export const aSite = (extra: Partial<WebServiceRecord> = {}): WebServiceRecord => ({
  service_id: "ws_site", generation: 1, revision: 1, state: "ready", name: "Preview", slot_name: "preview", lease_id: "lease_1", profile: "python-web", project_root: "site",
  lease_expires_at: at(-23 * HOUR - 20 * MINUTE), spec: { name: "preview", project_root: "site", profile: "python-web", version: "3.11", start_argv: ["python3", "app.py"] }, ...extra,
});
export const aVersion = (number: number, extra: Partial<UnitVersion> = {}): UnitVersion => ({
  number, base: number - 1, source: "edit", note: "", digest: "sha256:ab", files: 62, bytes: 1_887_437, added: 0, modified: 1, deleted: 0, created_at: at((9 - number) * DAY), created_by: "", current: false,
  profile: "java-web", profile_version: "17", builds: true, outcome: { state: "ready", at: at() }, ready_at: at(), ...extra,
});
/** A build as far as `steps[running]`; everything before it is done. */
export const aBuild = (running: number, extra: Partial<BuildRun> = {}): BuildRun => ({
  build_id: "build-1", purpose: "deploy", activate: true, state: running === 3 ? "activating" : running === 2 ? "testing" : running === 0 ? "preparing" : "building",
  steps: (["source", "build", "test", "start"] as const).map((kind, index) => ({
    kind, name: kind, state: index < running ? "succeeded" : index === running ? "running" : "pending",
    ...(kind === "build" ? { argv: ["mvn", "-B", "-DskipTests", "package"] } : {}),
    ...(index <= running ? { started_at: at(30_000 - index * 3000) } : {}), ...(index < running ? { finished_at: at(27_000 - index * 3000) } : {}),
  })),
  created_at: at(32_000), updated_at: at(), ...extra,
});
