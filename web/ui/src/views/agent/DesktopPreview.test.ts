import { afterEach, describe, expect, it, vi } from "vitest";
import { createRenderer, markRaw, nextTick, reactive, ssrContextKey, type Ref } from "vue";
import { computerApi } from "@/api/client";
import { renderBase } from "@/components/base/testing";
import DesktopPreview from "./DesktopPreview.vue";

vi.mock("@/api/client", () => ({ computerApi: { preview: vi.fn() } }));
vi.mock("@/agent/page/context", () => ({ useAgentPageContext: () => ({ t: (key: string) => key }) }));

const api = vi.mocked(computerApi.preview);
const wire = new Uint8Array([0, 0, 0, 5, 255, 216, 1, 255, 217]);
const renderer = createRenderer<object, object>({
  createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
  setText() {}, setElementText() {}, insert() {}, remove() {}, patchProp() {},
  parentNode: () => null, nextSibling: () => null,
});
interface Preview {
  canvas: Ref<object>; root: Ref<object>; quality: Ref<number>; fps: Ref<number>;
  dimensions: Ref<string>; actual: Ref<number | undefined>; error: Ref<string>;
  full: Ref<boolean>; fullscreen(): Promise<void>; close(): void;
}
let dispose: (() => void) | undefined;
afterEach(() => {
  dispose?.();
  dispose = undefined;
  api.mockReset();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

function panel(capable = true) {
  vi.useFakeTimers();
  const doc = Object.assign(new EventTarget(), {
    hidden: false, fullscreenElement: null as object | null,
    async exitFullscreen() { this.fullscreenElement = null; doc.dispatchEvent(new Event("fullscreenchange")); },
  });
  const root = markRaw({ async requestFullscreen() { doc.fullscreenElement = this; } });
  const drawImage = vi.fn();
  const canvas = markRaw({ width: 0, height: 0, getContext: () => ({ drawImage }) });
  const image = { width: 800, height: 600, close: vi.fn() };
  const bitmap = vi.fn().mockResolvedValue(image);
  vi.stubGlobal("createImageBitmap", bitmap);
  vi.stubGlobal("document", doc);
  vi.stubGlobal("window", new EventTarget());
  const streams: ReadableStreamDefaultController<Uint8Array>[] = [];
  api.mockImplementation(async () => new ReadableStream({ start(c) { streams.push(c); } }));
  const props = reactive({ agent: "agent", device: "first", capable });
  const emit = vi.fn();
  const component = DesktopPreview as unknown as { setup(props: object, ctx: object): Preview };
  let ui!: Preview;
  const app = renderer.createApp({ setup() {
    ui = component.setup(props, { emit, expose: () => {} });
    ui.canvas.value = canvas;
    ui.root.value = root;
    return () => null;
  } });
  app.provide(ssrContextKey, { modules: new Set() });
  app.mount({});
  dispose = () => app.unmount();
  return { props, ui, doc, emit, canvas, drawImage, streams, bitmap, image };
}

describe("desktop preview", () => {
  it("renders controls without opening the stream while rendering", async () => {
    const { html } = await renderBase(DesktopPreview, { device: "dev", agent: "owner", capable: true });
    for (const testid of ["preview-quality", "preview-fps", "preview-close", "preview-fullscreen", "preview-stats"]) {
      expect(html).toContain('data-testid="' + testid + '"');
    }
    expect(api).not.toHaveBeenCalled();
  });
  it("shows an upgrade notice and makes no request for an older client", () => {
    expect(panel(false).ui.error.value).toBe("desktopPreview.upgrade");
    expect(api).not.toHaveBeenCalled();
  });
  it("measures displayed frames, coalesces settings changes and never retries an ended stream", async () => {
    const { ui, streams, canvas } = panel();
    const signal = api.mock.calls[0][2];
    expect(api).toHaveBeenCalledWith("first", { agent: "agent", quality: 2, fps: 5 }, signal);
    streams[0].enqueue(wire);
    await vi.advanceTimersByTimeAsync(100);
    expect(ui.dimensions.value).toBe("800 × 600");
    streams[0].enqueue(wire);
    await vi.advanceTimersByTimeAsync(900);
    expect(ui.actual.value).toBe(1);
    ui.quality.value = 3;
    ui.fps.value = 15;
    await nextTick();
    expect(signal.aborted).toBe(true);
    expect(canvas.width).toBe(0);
    await vi.advanceTimersByTimeAsync(260);
    expect(api).toHaveBeenCalledTimes(2);
    expect(api.mock.calls[1][1]).toEqual({ agent: "agent", quality: 3, fps: 15 });
    streams[1].enqueue(wire);
    await vi.advanceTimersByTimeAsync(10);
    streams[1].close();
    await vi.advanceTimersByTimeAsync(1);
    expect(ui.error.value).toBe("desktopPreview.disconnected");
    expect(canvas.width).toBe(0);
    ui.fps.value = 1;
    await vi.advanceTimersByTimeAsync(20000);
    expect(api).toHaveBeenCalledTimes(2);
  });
  it("drops stale decodes after switching parameters and releases the bitmap", async () => {
    const { ui, bitmap, streams, image, drawImage } = panel();
    let resolve!: (value: object) => void;
    bitmap.mockReturnValueOnce(new Promise(done => { resolve = done; }));
    streams[0].enqueue(wire);
    await vi.advanceTimersByTimeAsync(5);
    ui.fps.value = 3;
    await nextTick();
    resolve(image);
    await vi.advanceTimersByTimeAsync(5);
    expect(drawImage).not.toHaveBeenCalled();
    expect(image.close).toHaveBeenCalledOnce();
    ui.close();
    await vi.advanceTimersByTimeAsync(500);
    expect(api).toHaveBeenCalledOnce();
  });
  it("toggles native fullscreen on the same panel and exits it on close", async () => {
    const { ui, doc } = panel();
    await ui.fullscreen();
    expect(ui.full.value).toBe(true);
    await ui.fullscreen();
    expect(ui.full.value).toBe(false);
    await ui.fullscreen();
    ui.close();
    expect(doc.fullscreenElement).toBeNull();
    expect(api).toHaveBeenCalledOnce();
  });
  it.each(["visibilitychange", "pagehide", "offline", "pogo:auth-expired", "pogo:auth-changed", "device", "unmount", "timeout", "close"])(
    "aborts and clears the last frame on %s", async event => {
      const { ui, doc, props, streams, canvas } = panel();
      streams[0].enqueue(wire);
      await vi.advanceTimersByTimeAsync(5);
      expect(canvas.width).toBe(800);
      if (event === "visibilitychange") {
        doc.hidden = true;
        doc.dispatchEvent(new Event(event));
        doc.hidden = false;
        doc.dispatchEvent(new Event(event));
      } else if (event === "device") props.device = "second";
      else if (event === "unmount") { dispose!(); dispose = undefined; }
      else if (event === "timeout") await vi.advanceTimersByTimeAsync(16000);
      else if (event === "close") ui.close();
      else window.dispatchEvent(new Event(event));
      expect(canvas.width).toBe(0);
      expect(canvas.height).toBe(0);
      expect(api.mock.calls[0][2].aborted).toBe(true);
      await vi.advanceTimersByTimeAsync(20000);
      expect(api).toHaveBeenCalledOnce();
    });
});
