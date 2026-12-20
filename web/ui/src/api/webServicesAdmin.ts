// The administrator's side of Web services (web/web_services.go): the policy,
// what saving one would do, and which kinds of service this platform has. Only
// an administrator is answered; everyone else gets 403.
//
// Shapes follow webservice/policy.go and docs/design/web-services.md §4.4.
// A field marked optional is left out by a runner, a gateway or a server that
// does not know it, and the page does without.
import { studioRequest } from "./platform";

/**
 * The policy. A PUT replaces it whole. From max_cpus on a field is absent until
 * an administrator sets it; absent or zero means "not set", which is the
 * default of a ceiling, and the runner's own number for a build_*.
 */
export interface WebServicePolicy {
  default_lease_seconds: number;
  max_per_session: number;
  max_per_user: number;
  max_total: number;
  internal_port: number;
  cpus: number;
  memory_mib: number;
  max_cpus?: number;
  max_memory_mib?: number;
  max_pids_limit?: number;
  max_start_timeout_seconds?: number;
  max_services_per_user?: number;
  max_service_lease_seconds?: number;
  max_builds_per_user?: number;
  max_previews_per_user?: number;
  build_cpus?: number;
  build_memory_mib?: number;
  build_seconds?: number;
  build_disk_mib?: number;
}

export type PolicyField = keyof WebServicePolicy;

/** The ceilings with every default filled in. */
export interface ServiceLimits {
  max_cpus: number;
  max_memory_mib: number;
  max_pids_limit: number;
  max_start_timeout_seconds: number;
  max_services_per_user: number;
  /** Zero: a standing service does not expire. */
  max_service_lease_seconds: number;
  max_builds_per_user?: number;
  max_previews_per_user?: number;
}

export interface BuildLimits {
  cpus: number;
  memory_mib: number;
  seconds: number;
  disk_mib: number;
}

interface ServiceProblem {
  code: string;
  message: string;
}

/** A service the last save restarted, and how far it has come. */
export interface SettingsRestart {
  service_id: string;
  name: string;
  state: string;
  operation_id?: string;
  error?: ServiceProblem;
}

export interface WebServicesState {
  settings: WebServicePolicy;
  limits?: ServiceLimits;
  /** What the next build may use; absent where the runner does not build. */
  build_limits?: BuildLimits;
  build_concurrency?: number;
  usage: { total: number; users: Record<string, number>; sessions: Record<string, number>; services?: Record<string, number> };
  profiles: string[];
  restarting: SettingsRestart[];
}

export interface WebServicesSaved {
  settings: WebServicePolicy;
  effects: { immediate: string[]; restart_required: string[] };
  restarted: SettingsRestart[];
}

/** A service a preview names. A conversation's has session, a standing one unit. */
export interface PreviewService {
  service_id: string;
  name: string;
  /** The account's key, not a name to show. */
  owner: string;
  /** The account's name, where the server gives one. */
  account?: string;
  session?: string;
  unit?: string;
  state: string;
}

export interface PreviewRestart extends PreviewService {
  /** field is internal_port, cpus or memory_mib. */
  changes: { field: string; from: number; to: number }[];
  /** Set when the save could not restart it: it would go on as it is. */
  error?: ServiceProblem;
}

export interface PreviewOverLimit extends PreviewService {
  /** field is cpus, memory_mib, pids_limit or start_timeout_seconds. own is
   *  what the service asks for, running what it has now; zero is neither. */
  excess: { field: string; own: number; running: number; limit: number }[];
  /** The save restarts it, so the ceiling holds at once. */
  restarted: boolean;
}

export interface SettingsPreview {
  settings: WebServicePolicy;
  limits: ServiceLimits;
  build_limits?: BuildLimits;
  effects: { immediate: string[]; restart_required: string[] };
  restarts: PreviewRestart[];
  over_limit: PreviewOverLimit[];
}

/** One version of one kind of service, usable or not. */
export interface ProfileInfo {
  profile: string;
  version: string;
  run: boolean;
  build: boolean;
  /** Why it does not run or, if it does, why it does not build. */
  reason?: string;
  default_start?: string[];
  /** The platform of its images, as amd64 or arm64. */
  arch?: string;
}

export interface CapabilityView {
  profiles: ProfileInfo[];
  features: string[];
  /** The runner and the gateway both know Web services. */
  negotiated: boolean;
  /** The runner's own numbers, whatever the policy says. */
  build_limits?: BuildLimits;
  /** How many builds the runner does at the same time. */
  build_concurrency?: number;
  notes?: string[];
}

/** A service on the network of Web services, which an older gateway or runner
 *  cannot manage. */
export interface NetworkService {
  service_id: string;
  name: string;
  /** The account's key, not a name to show. */
  owner: string;
  /** The account's name, where the server gives one. */
  account?: string;
  /** Set for a standing service. */
  unit?: string;
  state: string;
  started_at?: string;
}

export interface NetworkStopped {
  stopped: number;
  failed: { service_id: string; name: string; owner: string; account?: string; code: string; message: string }[];
}

const SETTINGS = "/api/web-services/settings";
const NETWORK = "/api/web-services/network";

export const webServicesAdminApi = {
  settings: (signal?: AbortSignal) => studioRequest<{ state: WebServicesState }>("GET", SETTINGS, undefined, signal),
  save: (policy: WebServicePolicy) => studioRequest<WebServicesSaved>("PUT", SETTINGS, policy),
  /** What saving this policy would do. Nothing is saved. */
  preview: (policy: WebServicePolicy, signal?: AbortSignal) => studioRequest<SettingsPreview>("POST", `${SETTINGS}/preview`, policy, signal),
  capabilities: (signal?: AbortSignal) => studioRequest<CapabilityView>("GET", "/api/web-services/capabilities", undefined, signal),
  network: () => studioRequest<{ services: NetworkService[] }>("GET", NETWORK),
  stopNetwork: () => studioRequest<NetworkStopped>("POST", `${NETWORK}/stop`),
};

export type WebServicesAdminApi = typeof webServicesAdminApi;
