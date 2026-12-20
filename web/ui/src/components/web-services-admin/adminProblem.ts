import { gt } from "@/i18n";

/** Why a request of the Web services settings page was not answered as asked. */
export interface AdminProblem {
  code: string;
  status: number;
  message: string;
}

export function adminProblem(cause: unknown): AdminProblem {
  const error = cause as Partial<Error> & { code?: string; status?: number };
  return { code: error?.code ?? "", status: error?.status ?? 0, message: error?.message ?? String(cause) };
}

/** What to say of a request that was about the dependency proxy. */
export function dependencyReason(problem: { code?: string; message?: string }): string {
  return problem.code === "DEPENDENCIES_UNAVAILABLE" ? gt("webServiceSettings.cache.unavailable") : problem.message ?? "";
}

const OF_SERVICES = ["WORKSPACE_UNAVAILABLE", "FEATURE_UNAVAILABLE", "SETTINGS_RESTART_FAILED", "STOP_UNCONFIRMED"];

/** Why a service was not restarted or stopped, in the page's words where it has some. */
export function serviceReason(problem: { code: string; message: string }): string {
  return OF_SERVICES.includes(problem.code) ? gt(`webServiceSettings.problem.${problem.code}`) : problem.message;
}
