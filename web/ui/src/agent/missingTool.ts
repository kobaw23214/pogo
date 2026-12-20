// A call to a tool the conversation does not have (tools/missing_tool.go). Kept
// apart, with nothing imported, so the timeline's subagent steps and the tool
// rows read it alike without importing each other.

export type MissingToolReason = "not_enabled" | "unavailable" | "retired" | "unknown";
const MISSING_TOOL_REASONS: ReadonlySet<string> = new Set<MissingToolReason>(["not_enabled", "unavailable", "retired", "unknown"]);

/**
 * Why a call named `name` never ran when the conversation had no tool of that
 * name. The host's receipt says why. A transcript from before it (12-04) has
 * only the host's own exact `Tool "<name>" not found`, which says the tool was
 * not there and not why. Either way the step was skipped, not failed (server
 * 24: an Agent without bash drew `mkdir -p` as a red failed command, which
 * read as a fault).
 */
export function missingToolReasonOf(name: string, result: { is_error?: boolean; text?: string; details?: unknown } | undefined): MissingToolReason | undefined {
  if (!result?.is_error) return undefined;
  const reason = (result.details as { missing_tool?: unknown } | undefined)?.missing_tool;
  if (typeof reason === "string" && MISSING_TOOL_REASONS.has(reason)) return reason as MissingToolReason;
  return (result.text ?? "").trim() === `Tool "${name}" not found` ? "unavailable" : undefined;
}
