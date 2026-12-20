import type { Resources, UnitConfig } from "@/api/webUnits";

/** The four resources of a service, as the panel and the server name them. */
export type ResourceField = keyof Resources;
export const RESOURCE_FIELDS: readonly ResourceField[] = ["cpus", "memory_mib", "pids", "start_timeout_seconds"];
/** The word each has in the panel (webServicePanel.config.*). */
export const RESOURCE_WORDS: Record<ResourceField, "cpu" | "memory" | "pids" | "startWait"> = { cpus: "cpu", memory_mib: "memory", pids: "pids", start_timeout_seconds: "startWait" };

const LADDERS: Record<ResourceField, readonly number[]> = {
  cpus: [0.25, 0.5, 1, 1.5, 2, 3, 4, 6, 8, 12, 16],
  memory_mib: [128, 256, 384, 512, 768, 1024, 1536, 2048, 3072, 4096, 6144, 8192, 12288, 16384],
  pids: [32, 64, 128, 256, 512, 1024, 2048],
  start_timeout_seconds: [15, 30, 60, 90, 120, 180, 240, 300, 600],
};

/** What can be chosen: round values up to the ceiling, the ceiling itself, and whatever is set now, however odd. */
export function resourceChoices(field: ResourceField, limit: number | undefined, ...now: (number | undefined)[]): number[] {
  const top = limit && limit > 0 ? limit : Infinity;
  const values = new Set(LADDERS[field].filter(value => value <= top));
  if (Number.isFinite(top)) values.add(top);
  for (const value of now) if (value && value > 0 && value <= top) values.add(value);
  return [...values].sort((a, b) => a - b);
}

/** What a service has of a resource that nobody set for it. */
export function resourceDefault(config: UnitConfig, field: ResourceField): number {
  const { requested, defaults, limits, ignored } = config.resources;
  const asked = requested[field], limit = limits[field];
  if (asked && !ignored.some(entry => entry.field === field) && (!limit || asked <= limit)) return asked;
  return defaults[field] ?? 0;
}

const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]{0,127}$/;
/** Names the platform keeps for itself, beside the ones a service's own settings list. */
const reserved = (name: string) => /^(POGO_|LD_)/.test(name) || ["HOST", "PORT", "HOME", "PATH", "PYTHONUNBUFFERED"].includes(name);

export const MAX_VALUE_BYTES = 8192;
export type NameProblem = "nameInvalid" | "nameTaken" | "namePlatform" | "";
export function nameProblem(name: string, taken: Iterable<string>, platform: readonly string[]): NameProblem {
  if (!ENV_NAME.test(name)) return "nameInvalid";
  if (reserved(name) || platform.includes(name)) return "namePlatform";
  return new Set(taken).has(name) ? "nameTaken" : "";
}
export const valueTooLong = (value: string) => new Blob([value]).size > MAX_VALUE_BYTES;

/** What the platform puts into a variable of its own. */
export function platformWord(name: string): "platformAddress" | "platformData" | "platformPort" {
  return name === "HOST" ? "platformAddress" : name === "POGO_DATA_DIR" ? "platformData" : "platformPort";
}
