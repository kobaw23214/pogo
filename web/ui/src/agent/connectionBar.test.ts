import { describe, expect, it } from "vitest";
import { BACK_MS, createConnectionBar, GRACE_MS, LONG_MS, type ConnectionInput } from "./connectionBar";

const on: ConnectionInput = { connected: true, switching: false, attached: true, gaveUp: false };
const down: ConnectionInput = { ...on, connected: false };

describe("when the connection bar shows", () => {
  it("says nothing of a blip, then that it is reconnecting, then that it has been long", () => {
    const bar = createConnectionBar(true);
    bar.update(down, 0);
    expect(bar.state(down, GRACE_MS - 1)).toBe("none");
    expect(bar.state(down, GRACE_MS)).toBe("reconnecting");
    expect(bar.state(down, LONG_MS)).toBe("long");
    expect(bar.ticking(down, LONG_MS)).toBe(true);
  });

  it("welcomes the connection back only if it had said it was gone", () => {
    const bar = createConnectionBar(true);
    bar.update(down, 0);
    bar.update(on, 500);
    expect(bar.state(on, 600)).toBe("none");
    bar.update(down, 1000);
    bar.update(on, 1000 + GRACE_MS + 10);
    expect(bar.state(on, 1000 + GRACE_MS + 20)).toBe("back");
    expect(bar.state(on, 1000 + GRACE_MS + 10 + BACK_MS)).toBe("none");
  });

  it("says the server refused at once", () => {
    const bar = createConnectionBar(true);
    bar.update(down, 0);
    expect(bar.state({ ...down, gaveUp: true }, 10)).toBe("refused");
  });

  it("says nothing before the page has connected once, or while it switches sessions", () => {
    const fresh = createConnectionBar(false);
    fresh.update(down, 0);
    expect(fresh.state(down, LONG_MS)).toBe("none");
    const bar = createConnectionBar(true);
    bar.update({ ...down, switching: true }, 0);
    expect(bar.state({ ...down, switching: true }, LONG_MS)).toBe("none");
  });

  it("says nothing while no conversation is open: a new conversation's page has no stream", () => {
    const bar = createConnectionBar(true);
    const draft = { ...down, attached: false };
    bar.update(draft, 0);
    expect(bar.state(draft, LONG_MS)).toBe("none");
    expect(bar.ticking(draft, LONG_MS)).toBe(false);
    // A drop that began before the conversation closed is forgotten with it.
    bar.update(down, 0);
    bar.update(draft, 100);
    bar.update(on, LONG_MS);
    expect(bar.state(on, LONG_MS + 1)).toBe("none");
  });
});
