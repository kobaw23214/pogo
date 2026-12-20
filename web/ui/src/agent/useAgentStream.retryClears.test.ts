import { afterEach, describe, expect, it } from "vitest";
import type { AgentEvent } from "@/api/types";
import { useAgentStream } from "./useAgentStream";

// The retry line under a reply ("连不上模型服务，正在重试 第 5 次，共 7 次")
// stayed until the run ended, so a reply that was already being written read
// as if the model could still not be reached. It goes at the first output.
describe("the retry line once the model answers again", () => {
  const streams: ReturnType<typeof useAgentStream>[] = [];
  afterEach(() => { streams.splice(0).forEach(stream => stream.disconnect()); });
  function retrying() {
    const stream = useAgentStream({ attachments: false });
    streams.push(stream);
    stream.apply({ type: "run_start", seq: 1, ts: 1, run_id: "r" });
    stream.apply({ type: "retry", seq: 2, ts: 2, retry_kind: "connect", attempt: 5, max: 7, delay_ms: 4000 } as AgentEvent);
    expect(stream.retry.value).toMatchObject({ attempt: 5, max: 7 });
    return stream;
  }

  it("goes with the first words of the reply, and the run goes on", () => {
    const stream = retrying();
    stream.apply({ type: "token", seq: 3, ts: 3, text: "最近只做过一件事" });
    expect(stream.retry.value).toBeNull();
    expect(stream.run.value.active).toBe(true);
    expect(stream.live.value.text).toBe("最近只做过一件事");
    // What the run was retrying is still known if it fails later.
    expect(stream.lastRetry.value).toMatchObject({ attempt: 5 });
  });

  it("goes with thinking, tool arguments and a settled reply as well", () => {
    for (const event of [
      { type: "thinking", seq: 3, ts: 3, text: "先看交办的事" },
      { type: "tool_args", seq: 3, ts: 3, call_id: "c1", name: "read", text: "{\"path\":" },
      { type: "message", seq: 3, ts: 3, role: "assistant", text: "好的" },
    ]) {
      const stream = retrying();
      stream.apply(event as AgentEvent);
      expect(stream.retry.value, event.type).toBeNull();
    }
  });

  it("stays while nothing has come back, and comes back with the next retry", () => {
    const stream = retrying();
    stream.apply({ type: "message", seq: 3, ts: 3, role: "user", text: "继续" } as AgentEvent);
    expect(stream.retry.value).toMatchObject({ attempt: 5 });
    stream.apply({ type: "token", seq: 4, ts: 4, text: "好" });
    stream.apply({ type: "retry", seq: 5, ts: 5, retry_kind: "stream", attempt: 1, max: 7, delay_ms: 1000 } as AgentEvent);
    expect(stream.retry.value).toMatchObject({ attempt: 1, kind: "stream" });
  });
});
