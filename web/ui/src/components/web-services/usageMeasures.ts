import { formatSize } from "@/agent/fileRows";
import type { UsagePoint } from "@/api/webUnits";

/**
 * What a service's usage is read as, wherever it is shown — the curves of its
 * 资源 page and the line of its overview: CPU in processors, memory in its
 * size, processes counted, each against its limit where it has one.
 */
export type MeasureKey = "cpu" | "memory" | "pids";
export interface Measure {
  key: MeasureKey;
  label: string;
  value: (point: UsagePoint) => number;
  limit?: number;
  /** The least a chart's scale goes up to, so that an idle service is not drawn as a wild line. */
  floor: number;
  text: (value: number) => string;
}
type Say = (key: string, params?: Record<string, unknown>, count?: number) => string;

const MIB = 1024 * 1024;

/** The three measures, the limits of memory and processes being the ones the last reading came with. */
export function usageMeasures(say: Say, locale: string, cpuLimit: number | undefined, last: UsagePoint | undefined): Measure[] {
  const numbers = (digits: number) => new Intl.NumberFormat(locale, { maximumFractionDigits: digits });
  const cores = (value: number) => say("overview.cores", { n: numbers(value > 0 && value < 0.1 ? 3 : 2).format(value) }, value === 1 ? 1 : 2);
  const memory = (mib: number) => formatSize(mib * MIB, locale);
  const count = (value: number) => numbers(0).format(value);
  return [
    { key: "cpu", label: "CPU", value: point => point.cpu_percent / 100, limit: cpuLimit || undefined, floor: 0.05, text: cores },
    { key: "memory", label: say("config.memory"), value: point => point.memory_bytes / MIB, limit: last?.memory_limit_bytes ? last.memory_limit_bytes / MIB : undefined, floor: 16, text: memory },
    { key: "pids", label: say("monitor.pids"), value: point => point.pids, limit: last?.pids_limit || undefined, floor: 10, text: count },
  ];
}

/** "236 / 512 MB": a reading against its limit, the unit written once where both have it. */
export function against(value: string, limit: string): string {
  if (!limit) return value;
  const space = limit.lastIndexOf(" "), unit = space > 0 ? limit.slice(space) : "";
  return `${unit && value.endsWith(unit) ? value.slice(0, -unit.length) : value} / ${limit}`;
}
