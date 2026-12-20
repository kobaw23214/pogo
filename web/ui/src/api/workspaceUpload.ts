import { authHeaders, roomScoped } from "./client";
import { hostAPIError } from "./hostErrorCopy";
import { getLocale, gt } from "@/i18n";

/** A file put into a workspace folder from the file panel (ui-details 41). */
export interface WorkspaceUpload {
  /** Workspace-relative path of the new file. */
  path: string;
  /** Its name as saved: a taken name gets -2, -3. */
  name: string;
  size: number;
  mtime_ms: number;
}

/**
 * Uploads one file into a workspace folder ("" is the root), reporting
 * progress and stopping when the signal aborts. XMLHttpRequest rather than
 * fetch, which cannot report how much of a body has gone.
 */
export function uploadToWorkspace(folder: string, file: File, opts: { onProgress?: (loaded: number, total: number) => void; signal?: AbortSignal } = {}): Promise<WorkspaceUpload> {
  if (opts.signal?.aborted) return Promise.reject(new DOMException("aborted", "AbortError"));
  return new Promise<WorkspaceUpload>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const abort = () => xhr.abort();
    const done = (settle: () => void) => { opts.signal?.removeEventListener("abort", abort); settle(); };
    xhr.open("POST", roomScoped("/api/files/upload"));
    const headers = new Headers(authHeaders());
    headers.set("Accept-Language", getLocale());
    headers.forEach((value, key) => xhr.setRequestHeader(key, value));
    xhr.upload.onprogress = (event) => { if (event.lengthComputable) opts.onProgress?.(event.loaded, event.total); };
    xhr.onload = () => {
      let data: unknown;
      try { data = JSON.parse(xhr.responseText); } catch { /* a plain-text error */ }
      if (xhr.status >= 200 && xhr.status < 300 && data && typeof data === "object") done(() => resolve(data as WorkspaceUpload));
      else {
        const message = data && typeof data === "object" && "error" in data ? String((data as { error: unknown }).error) : xhr.responseText.trim() || gt("apiErrors.uploadFailed", { status: xhr.status });
        done(() => reject(Object.assign(hostAPIError(message), { status: xhr.status })));
      }
    };
    xhr.onerror = () => done(() => reject(new Error(gt("apiErrors.uploadNetwork"))));
    xhr.onabort = () => done(() => reject(new DOMException("aborted", "AbortError")));
    opts.signal?.addEventListener("abort", abort, { once: true });
    const form = new FormData();
    form.append("file", file, file.name);
    if (folder) form.append("dir", folder);
    xhr.send(form);
  });
}
