/**
 * What a form does not model, kept so a save can write it back.
 *
 * The settings forms write their files wholesale: what a save sends replaces
 * what was on disk. A field the form has no control for — one the file's
 * format gained after the form was written (a provider's timeout_seconds), or
 * one only the raw editor reaches (a model's aliases, its price) — would be
 * dropped by the first save that touched anything else, and the user would
 * find out when a request timed out or a budget stopped applying.
 *
 * So every row keeps, beside its own fields, whatever else it was loaded
 * with, and writes it back untouched. The form states which fields are its
 * own; everything else rides along without the form having to know its name.
 */
export type Unmodeled = Record<string, unknown>;

/** The fields of a saved object that are not in the form's own list. */
export function unmodeled(saved: unknown, modeled: readonly string[]): Unmodeled {
  const rest: Unmodeled = {};
  if (!saved || typeof saved !== "object" || Array.isArray(saved)) return rest;
  for (const [key, value] of Object.entries(saved)) {
    if (!modeled.includes(key) && value !== undefined) rest[key] = value;
  }
  return rest;
}
