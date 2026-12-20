import { shallowRef } from "vue";

/**
 * "调高内存" and its kind, pressed on a page that is not the 资源 page (the
 * overview's line, a service stopped at its memory limit): the 资源 page opens
 * its limits for changing with focus on that one. One ask, taken once, by the
 * page of that service.
 */
const asked = shallowRef<{ key: string; field: string } | null>(null);

export function askToRaise(key: string, field: string) {
  asked.value = { key, field };
}

/** The field asked to be raised for this service, if one was; "" else. It is not asked again. */
export function takeRaise(key: string): string {
  const ask = asked.value;
  if (!ask || ask.key !== key) return "";
  asked.value = null;
  return ask.field;
}
