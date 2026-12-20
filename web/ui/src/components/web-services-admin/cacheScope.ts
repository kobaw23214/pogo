// The parts of the dependency cache: the base library, which nothing removes to
// make room, and the rest of it. A proxy without a base library has the rest.
import type { CacheScope, CacheUsage, RepositoryKind } from "@/api/webDependencies";

export interface Amount {
  bytes: number;
  entries: number;
}

/** How much there is in a part of the cache. */
export function amountIn(cache: CacheUsage, scope: CacheScope): Amount {
  const base = { bytes: cache.base_bytes ?? 0, entries: cache.base_entries ?? 0 };
  if (scope === "base") return base;
  if (scope === "cache") return { bytes: cache.bytes - base.bytes, entries: cache.entries - base.entries };
  return { bytes: cache.bytes, entries: cache.entries };
}

/** Of each kind, how much there is in a part of the cache. */
export function kindsIn(cache: CacheUsage, scope: CacheScope): (Amount & { kind: RepositoryKind })[] {
  return cache.kinds.map((row) => {
    const base = { bytes: row.base_bytes ?? 0, entries: row.base_entries ?? 0 };
    if (scope === "base") return { kind: row.kind, ...base };
    if (scope === "cache") return { kind: row.kind, bytes: row.bytes - base.bytes, entries: row.entries - base.entries };
    return { kind: row.kind, bytes: row.bytes, entries: row.entries };
  });
}
