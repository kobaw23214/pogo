// How the Web services settings page writes a number: "2 核", "512 MB", "10 分钟".
import type { PolicyField } from "@/api/webServicesAdmin";

/** vue-i18n's t, as far as it is used here. */
export type Words = (key: string, params: Record<string, unknown>, plural: number) => string;

export type Unit = "cores" | "size" | "plain" | "seconds" | "minutes" | "lifetime" | "count";

/** The fields of the policy and, in a preview, those of a service. */
const UNIT_OF: Record<PolicyField | "pids_limit" | "start_timeout_seconds", Unit> = {
  cpus: "cores",
  max_cpus: "cores",
  build_cpus: "cores",
  memory_mib: "size",
  max_memory_mib: "size",
  build_memory_mib: "size",
  build_disk_mib: "size",
  pids_limit: "plain",
  max_pids_limit: "plain",
  internal_port: "plain",
  start_timeout_seconds: "seconds",
  max_start_timeout_seconds: "seconds",
  build_seconds: "minutes",
  default_lease_seconds: "lifetime",
  max_service_lease_seconds: "lifetime",
  max_services_per_user: "count",
  max_previews_per_user: "count",
  max_per_session: "count",
  max_per_user: "count",
  max_total: "count",
  max_builds_per_user: "count",
};

const MINUTE = 60;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

/** Says an amount in its unit. A number that does not come out even in a larger
 *  unit is said in a smaller one, so that nothing is rounded away. */
export function sayAmount(t: Words, locale: string, field: string, value: number): string {
  const number = (n: number) => new Intl.NumberFormat(locale, { maximumFractionDigits: 3, useGrouping: false }).format(n);
  const say = (key: string, n: number) => t(`webServiceSettings.${key}`, { n: number(n) }, n === 1 ? 1 : 2);
  switch (UNIT_OF[field as keyof typeof UNIT_OF]) {
    case "cores":
      return say("cores", value);
    case "size":
      return value >= 1024 && value % 256 === 0 ? say("gigabytes", value / 1024) : say("megabytes", value);
    case "seconds":
      return say("seconds", value);
    case "minutes":
      return value % MINUTE === 0 ? say("minutes", value / MINUTE) : say("seconds", value);
    case "lifetime":
      if (value === 0) return t("webServiceSettings.never", {}, 1);
      if (value % DAY === 0) return say("days", value / DAY);
      if (value % HOUR === 0) return say("hours", value / HOUR);
      return value % MINUTE === 0 ? say("minutes", value / MINUTE) : say("seconds", value);
    case "count":
      return say("count", value);
    default:
      return number(value);
  }
}

const KB = 1024;
const MB = 1024 * KB;
const GB = 1024 * MB;

/** Says a number of bytes: a decimal below ten, none above. */
export function sayBytes(t: Words, locale: string, bytes: number): string {
  const [key, unit] = bytes >= GB ? ["gigabytes", GB] as const : bytes >= MB ? ["megabytes", MB] as const : ["cache.kilobytes", KB] as const;
  const amount = bytes / unit;
  const rounded = amount >= 10 ? Math.round(amount) : Math.round(amount * 10) / 10;
  return t(`webServiceSettings.${key}`, { n: new Intl.NumberFormat(locale, { maximumFractionDigits: 1, useGrouping: false }).format(rounded) }, rounded === 1 ? 1 : 2);
}

/** A few names in a row, cut short when there are many. */
export function sayNames(names: readonly string[], locale: string, most = 3): string {
  const separator = /^(zh|ja)/.test(locale) ? "、" : ", ";
  return names.slice(0, most).join(separator) + (names.length > most ? "…" : "");
}
