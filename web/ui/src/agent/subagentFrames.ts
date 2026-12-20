import type { SubagentFrame } from "@/api/types";

// Match web/hub.go's reconnect window. Thinking and answer updates each
// contain the current tail, so a burst replaces its predecessor. The session
// header must survive even hundreds of steps to keep an open tab attached.
const limit = 400;
export function appendSubagentFrame(frames: SubagentFrame[] | undefined, frame: SubagentFrame): SubagentFrame[] {
  if (!frames?.length) return [frame];
  if ((frame.type === "token" || frame.type === "thinking") && frames[frames.length - 1]?.type === frame.type) {
    return [...frames.slice(0, -1), frame];
  }
  if (frames.length < limit) return [...frames, frame];
  return frames[0].type === "session"
    ? [frames[0], ...frames.slice(2 - limit), frame]
    : [...frames.slice(1 - limit), frame];
}
