import { computerApi } from "@/api/client";

export const previewSizes = { 1: 960, 2: 1440, 3: 2160 } as const;
export const previewRates = [1, 3, 5, 10, 15] as const;
export type PreviewOptions = Parameters<typeof computerApi.preview>[1];

const maxBytes = 2 * 1024 * 1024;

// Transport chunks and JPEG boundaries are independent. Read the unsigned
// network-order size before allocating one bounded, owned frame.
export function previewFramer(accept: (frame: Uint8Array<ArrayBuffer>) => void) {
  const header = new Uint8Array(4);
  let payload: Uint8Array<ArrayBuffer> | undefined;
  let used = 0;
  return (chunk: Uint8Array) => {
    let offset = 0;
    while (offset < chunk.length) {
      const target = payload ?? header;
      const size = Math.min(chunk.length - offset, target.length - used);
      target.set(chunk.subarray(offset, offset + size), used);
      used += size;
      offset += size;
      if (used !== target.length) continue;
      used = 0;
      if (!payload) {
        const bytes = new DataView(header.buffer).getUint32(0);
        if (!bytes || bytes > maxBytes) throw new Error("Invalid frame size");
        payload = new Uint8Array(bytes);
      } else {
        if (payload[0] !== 0xff || payload[1] !== 0xd8 ||
            payload[payload.length - 2] !== 0xff || payload[payload.length - 1] !== 0xd9) {
          throw new Error("Invalid JPEG");
        }
        accept(payload);
        payload = undefined;
      }
    }
  };
}

function reason(error: unknown) {
  switch ((error as { status?: number } | null)?.status) {
    case 401: case 403: return "desktopPreview.denied";
    case 404: case 426: return "desktopPreview.upgrade";
    case 409: case 410: case 502: case 503: case 504: return "desktopPreview.unavailable";
    default: return "desktopPreview.disconnected";
  }
}

// Private to one explicit viewing attempt. Never share a frame with the
// message store, audio capture, model, task selection or a subsequent retry.
export function streamPreview(device: string, options: PreviewOptions, canvas: HTMLCanvasElement,
  painted: (width: number, height: number) => void, failed: (message: string) => void) {
  const controller = new AbortController();
  const { signal } = controller;
  let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
  let watchdog: ReturnType<typeof setTimeout>;
  let pending: Uint8Array<ArrayBuffer> | undefined;
  let decoding = false;

  function close() {
    if (signal.aborted) return;
    controller.abort();
    clearTimeout(watchdog);
    void reader?.cancel().catch(() => {});
    pending = undefined;
    canvas.width = canvas.height = 0;
  }
  function fail(error?: unknown) {
    if (signal.aborted) return;
    close();
    failed(reason(error));
  }
  function expectFrame() {
    clearTimeout(watchdog);
    watchdog = setTimeout(fail, 15_000);
  }
  // Drop superseded frames when decoding falls behind. A decoder may finish
  // after close or a settings change, so re-check ownership before drawing.
  async function decode() {
    decoding = true;
    try {
      while (pending && !signal.aborted) {
        const blob = new Blob([pending], { type: "image/jpeg" });
        pending = undefined;
        const image = await createImageBitmap(blob);
        try {
          if (signal.aborted) return;
          const { width, height } = image;
          if (!width || !height || Math.max(width, height) > previewSizes[options.quality]) throw new Error("Unexpected dimensions");
          if (canvas.width !== width) canvas.width = width;
          if (canvas.height !== height) canvas.height = height;
          const ctx = canvas.getContext("2d", { alpha: false });
          if (!ctx) throw new Error("Missing canvas");
          ctx.drawImage(image, 0, 0);
          expectFrame();
          painted(width, height);
        } finally { image.close(); }
      }
    } catch (error) {
      fail(error);
    } finally { decoding = false; }
  }
  const push = previewFramer(frame => {
    pending = frame;
    if (!decoding) void decode();
  });
  async function read() {
    expectFrame();
    const body = await computerApi.preview(device, options, signal);
    if (signal.aborted) {
      void body.cancel().catch(() => {});
      return;
    }
    reader = body.getReader();
    while (!signal.aborted) {
      const part = await reader.read();
      if (signal.aborted) return;
      if (part.done) return fail();
      push(part.value);
    }
  }
  void read().catch(fail);
  return close;
}
