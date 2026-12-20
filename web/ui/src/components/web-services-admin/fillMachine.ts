// What machine a fill is for, as the page says it (ui-details 64): "x86-64、
// Python 3.11". The platform and Python of this one are what the runner's
// images say, as the server writes them into the head of the list of misses.
import type { FillTarget } from "@/api/webDependencies";
import type { CapabilityView } from "@/api/webServicesAdmin";
import { sayNames, type Words } from "./amounts";

/** The machine that builds here run on, as far as the runner says; "" where it does not. */
export function thisMachine(types: CapabilityView | null | undefined): { arch: "" | FillTarget["arch"]; python: string } {
  const arches = new Set((types?.profiles ?? []).map((row) => row.arch).filter(Boolean));
  const pythons = new Set((types?.profiles ?? []).filter((row) => row.profile.startsWith("python")).map((row) => /^(3\.\d{1,2})/.exec(row.version)?.[1]).filter(Boolean));
  const [arch] = arches.size === 1 ? [...arches] : [""];
  return { arch: arch === "amd64" || arch === "arm64" ? arch : "", python: pythons.size === 1 ? [...pythons][0]! : "" };
}

/** "x86-64、Python 3.11", of what is known of it. */
export function sayMachine(t: Words, locale: string, machine: { arch?: string; python?: string }): string {
  const parts: string[] = [];
  if (machine.arch) parts.push(t(`webServiceSettings.fill.dialog.arch.${machine.arch}`, {}, 1));
  if (machine.python) parts.push(`Python ${machine.python}`);
  return sayNames(parts, locale, 2);
}
