import { gt } from "@/i18n";
import type { ImportProblem, ServiceError, ServiceFailure } from "./webUnits";
import { versionName } from "@/components/web-services/versionLabel";

// What went wrong with a service, in the reader's language. The server words
// its errors in English for an Agent to read, with a code beside them: the
// page goes by the code. Only a code it does not know is shown as it came.

/** The code of a refused request, "" for a failure the server had no part in. */
export const failureCode = (cause: unknown): string => {
  const code = (cause as ServiceFailure | undefined)?.code;
  return typeof code === "string" ? code : "";
};
/** The details of a refused request. The transport keeps the whole body under `details`. */
export function failureDetails(cause: unknown): Record<string, unknown> {
  const body = (cause as ServiceFailure | undefined)?.details;
  const inner = body && typeof body === "object" ? (body as { details?: unknown }).details : undefined;
  return inner && typeof inner === "object" ? inner as Record<string, unknown> : {};
}

/** Codes that say the same thing wherever they turn up: a phrase, for a row or after "出错了：". */
const REASONS: Record<string, string> = {
  SERVICE_OUT_OF_MEMORY: "outOfMemory",
  // A service's data (the unit line's 2.2).
  NO_DATA: "noData",
  DATA_BUSY: "dataBusy",
  BACKUP_NOT_FOUND: "backupGone",
  DATA_TIMEOUT: "dataTimeout",
  RESTORE_INTERRUPTED: "restoreInterrupted",
  SERVICE_RESTART_GAVE_UP: "keptExiting",
  SERVICE_EXITED: "exited",
  SERVICE_RESTARTING: "restarting",
  START_FAILED: "notStarted",
  RUNTIME_INIT_FAILED: "notStarted",
  START_INTERRUPTED: "interrupted",
  HEALTH_CHECK_FAILED: "unhealthy",
  BUILD_FAILED: "buildFailed",
  BUILD_TIMEOUT: "buildTimeout",
  BUILD_UNAVAILABLE: "buildUnavailable",
  BUILD_NOT_FOUND: "buildGone",
  TESTS_FAILED: "testsFailed",
  ARTIFACT_INVALID: "resultInvalid",
  DEPENDENCY_UNSUPPORTED: "dependencies",
  PROFILE_UNAVAILABLE: "kindUnavailable",
  FEATURE_UNAVAILABLE: "olderPlatform",
  FEATURE_DISABLED: "disabled",
  RUNNER_UNAVAILABLE: "unreachable",
  GATEWAY_UNAVAILABLE: "unreachable",
  UNITS_UNAVAILABLE: "storeUnavailable",
  STORE_DAMAGED: "storeDamaged",
  RUNNER_CAPACITY: "buildPlaces",
  STORAGE_LIMIT_EXCEEDED: "storageLimit",
  STORAGE_QUOTA_EXCEEDED: "storageQuota",
  SNAPSHOT_LIMIT_EXCEEDED: "sourceTooLarge",
  INVALID_PROJECT_ROOT: "sourceUnreadable",
  WORKSPACE_UNAVAILABLE: "sourceUnreadable",
  SOURCE_CHANGED: "sourceChanged",
  INVALID_ROUTE: "addressOutside",
  NETWORK_POOL_EXHAUSTED: "noAddress",
  SECRETS_UNAVAILABLE: "secretsUnavailable",
  STOP_UNCONFIRMED: "stopUnconfirmed",
  LEASE_EXPIRED: "timeOver",
  LEASE_UPDATE_FAILED: "timeNotChanged",
  NO_SOURCE: "noSource",
  SERVICE_NOT_READY: "notReady",
  SERVICE_DELETE_PENDING: "deletePending",
  SERVICE_ALREADY_EXISTS: "alreadyRuns",
  UNIT_DELETING: "deleting",
  UNIT_BUSY: "busy",
  REQUEST_DECIDED: "requestDecided",
  CONFIRMATION_UNAVAILABLE: "nobodyToAsk",
  CHECKOUT_CONFLICT: "checkoutConflict",
  MANIFEST_INVALID: "manifestInvalid",
  NOT_FOUND: "gone",
  SERVICE_NOT_FOUND: "gone",
  PERMISSION_DENIED: "gone",
  ROOM_SERVICE: "room",
  NETWORK: "network",
  IDEMPOTENCY_CONFLICT: "stateChanged",
  STALE_GENERATION: "stateChanged",
  STALE_OPERATION: "stateChanged",
  CONTROL_SUPERSEDED: "stateChanged",
  OPERATION_RESULT_EXPIRED: "stateChanged",
  GRANT_EXPIRED: "stateChanged",
  BUILD_NOT_CANCELLABLE: "notCancellable",
  LOG_UNAVAILABLE: "logUnavailable",
  INVALID_LOG_CURSOR: "logUnavailable",
  NO_CHANGES: "noChanges",
  VERSION_STALE: "versionStale",
  IMPORT_EXPIRED: "importExpired",
  IMPORT_BUSY: "importBusy",
  UPLOAD_INTERRUPTED: "uploadInterrupted",
  NOT_AN_UPDATE: "notAnUpdate",
  SECRET_IN_SOURCE: "secretInSource",
  PACKAGE_REJECTED: "packageRejected",
  PACKAGE_TOO_LARGE: "packageTooLarge",
  DELIVERY_UNAVAILABLE: "deliveryUnavailable",
};

const number = (value: unknown) => typeof value === "number" && Number.isFinite(value) ? value : undefined;
const list = (value: unknown) => Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : [];
const say = (key: string, params: Record<string, unknown> = {}) => gt(`webServicePanel.reason.${key}`, params);

/** "1 GB", "200 MB": a limit as the server counts it, in powers of 1024. */
export function limitSize(bytes: number): string {
  const units = ["B", "KB", "MB", "GB"];
  let value = bytes, unit = 0;
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit++; }
  return `${Number.isInteger(value) ? value : value.toFixed(1)} ${units[unit]}`;
}

/** "512 MB", "2 GB": what the platform counts in MiB. */
export const memorySize = (mib: number) => mib >= 1024 && mib % 512 === 0 ? `${mib / 1024} GB` : `${mib} MB`;

/** What a code means, or "" when the page has no words for it. */
export function reasonOf(code: string, details: Record<string, unknown> = {}): string {
  switch (code) {
    case "SERVICE_OUT_OF_MEMORY": return say("outOfMemory");
    case "BUILD_LIMIT_EXCEEDED": {
      const limit = details.limit;
      return say(limit === "memory" ? "buildMemory" : limit === "disk" ? "buildDisk" : limit === "time" ? "buildTimeout" : "buildFailed");
    }
    case "QUOTA_EXCEEDED": {
      // A service keeps a few backups of its data; the oldest is named.
      if (details.oldest !== undefined) return say("backupsFull");
      const scope = typeof details.scope === "string" ? details.scope : "";
      const key = scope === "session" ? "quotaSession" : scope === "user" ? "quotaUser" : scope === "total" ? "quotaTotal" : scope === "builds" ? "quotaBuilds" : scope === "requests" ? "quotaRequests" : "quotaServices";
      return say(key, { current: number(details.current) ?? "", limit: number(details.limit) ?? "" });
    }
    case "INVALID_SETTINGS": {
      const field = typeof details.field === "string" ? details.field : "";
      const limit = number(details.limit);
      const name = { cpus: "cpu", memory_mib: "memory", pids: "pids", pids_limit: "pids", start_timeout_seconds: "startWait" }[field];
      return name && limit !== undefined ? say("overLimit", { name: gt(`webServicePanel.config.${name}`), limit: name === "memory" ? memorySize(limit) : limit }) : say("badSettings");
    }
    case "PACKAGE_TOO_LARGE": return say("packageTooLarge", { limit: limitSize(number(details.limit) ?? 200 * 2 ** 20) });
    case "SECRET_IN_SOURCE": return say("secretInSource", { secrets: list(details.secrets).join(", "), files: list(details.files).slice(0, 3).join(", ") });
    // Versions by what they are called (components/web-services/versionLabel.ts); a refusal from before labels gives numbers.
    case "VERSION_STALE": return say("versionStale", { latest: typeof details.latest_label === "string" && details.latest_label ? details.latest_label : versionName(undefined, number(details.latest)) });
    // Only its record is kept (pogo/webunit/records.go), or only what it was called.
    case "VERSION_RECORD_ONLY": {
      const label = typeof details.version_label === "string" && details.version_label ? details.version_label : versionName(undefined, number(details.version));
      return say(details.kept === "name" ? "nameOnly" : "recordOnly", { n: label });
    }
    case "VERSION_LABEL_INVALID": return say("labelInvalid");
    case "VERSION_LABEL_TAKEN": return say("labelTaken", { label: typeof details.label === "string" ? details.label : "" });
    case "VERSION_LABEL_NOT_HIGHER": return say("labelNotHigher", { label: typeof details.label === "string" ? details.label : "", latest: typeof details.latest === "string" ? details.latest : "" });
    case "BACKUP_INVALID": return typeof details.path === "string" && details.path ? say("backupInvalidAt", { path: details.path }) : say("backupInvalid");
  }
  const key = REASONS[code];
  return key ? say(key) : "";
}

const withoutCode = (message: string) => message.replace(/^[A-Z][A-Z_]{3,}:\s*/, "");

/** Why a service is as it is. */
export function serviceReason(error: ServiceError | undefined): string {
  if (!error) return "";
  // The one thing of it that can be put right in the manifest. An older server says it in words only.
  if (error.code === "PROFILE_UNAVAILABLE") {
    const commands = list(error.details?.allowed).join(gt("gateCard.listSeparator")) || /\btoolchain runs one of: (.+)$/.exec(error.message ?? "")?.[1];
    if (commands) return say("buildCommands", { commands });
  }
  return reasonOf(error.code, error.details) || withoutCode(error.message) || say("unknown");
}

/** Why a request did not do what it was asked. */
export function failureText(cause: unknown): string {
  const known = reasonOf(failureCode(cause), failureDetails(cause));
  if (known) return known;
  const issue = cause as (Error & { status?: number; code?: string }) | undefined;
  // No status: the request never got an answer.
  if (issue && issue.status === undefined && !issue.code && (issue.name === "TypeError" || /fetch|network/i.test(issue.message ?? ""))) return say("network");
  return withoutCode(issue?.message ?? "") || say("unknown");
}

/** One reason a package cannot be imported, and what it is about. */
export function problemText(problem: ImportProblem): { text: string; about: string } {
  const key = PROBLEMS[problem.code];
  const about = [problem.file ?? "", key ? "" : withoutCode(problem.message)].filter(Boolean).join(" · ");
  if (!key) return { text: gt("webServicePanel.problem.other"), about };
  const limit = problem.limit ? problem.code === "TOO_MANY_FILES" ? String(problem.limit) : limitSize(problem.limit) : "";
  // A manifest's problem is a sentence about one of its fields: the page shows it as it came.
  return { text: gt(`webServicePanel.problem.${key}`, { limit }), about: problem.code.startsWith("MANIFEST_") ? withoutCode(problem.message) : about };
}

const PROBLEMS: Record<string, string> = {
  PATH_INVALID: "pathInvalid", PATH_ABSOLUTE: "pathAbsolute", PATH_OUTSIDE: "pathOutside", PATH_TOO_LONG: "pathTooLong", PATH_TWICE: "pathTwice", PATH_CONFLICT: "pathConflict",
  LINK: "link", SPECIAL_FILE: "specialFile", ENCRYPTED: "encrypted", COMPRESSION_UNSUPPORTED: "compression", CONTENT_DAMAGED: "damaged", SIZE_MISMATCH: "damaged", NOT_A_ZIP: "notZip",
  TOO_MANY_FILES: "tooManyFiles", UNPACKED_TOO_LARGE: "tooLarge", PACKAGE_EMPTY: "empty", KIND_UNKNOWN: "kindUnknown", MANIFEST_INVALID: "manifest", MANIFEST_SECRET_VALUE: "manifestSecret",
};

/** Something about a package that works differently from what it says: shown, never a reason to refuse it. */
export function warningText(problem: ImportProblem): { text: string; about: string } {
  const key = WARNINGS[problem.code];
  return key ? { text: gt(`webServicePanel.warning.${key}`), about: problem.file ?? "" } : { text: withoutCode(problem.message), about: problem.file ?? "" };
}

const WARNINGS: Record<string, string> = {
  BASE_UNKNOWN: "baseUnknown", ORIGIN_UNREADABLE: "originUnreadable", FILE_NAMES_DECODED: "namesDecoded", MANIFEST_FIELD_UNKNOWN: "fieldUnknown", ENV_RESERVED: "envReserved", EGRESS_REQUESTED: "egress",
  TOO_LARGE_TO_RUN: "tooLargeToRun", DEPENDENCIES_NOT_INSTALLED: "dependencies", HIDDEN_AT_RUNTIME: "hidden", NO_SOURCE: "noSource", SOURCE_CHANGED_SINCE_START: "sourceChanged", MANIFEST_REPLACED: "manifestReplaced", LINK: "linkLeftOut",
  GRADLE_UNSUPPORTED: "gradle", FRONTEND_NOT_BUILT: "frontend", POM_UNREADABLE: "fileUnreadable", PACKAGE_JSON_UNREADABLE: "fileUnreadable", PACKAGING_UNSUPPORTED: "packaging", MAIN_UNCLEAR: "mainUnclear",
  FILES_NOT_INCLUDED: "filesNotIncluded", ENTRY_UNCLEAR: "entryUnclear", NO_LOCK_FILE: "noLockFile", DEPENDENCIES_UNCLEAR: "dependenciesUnclear",
};
