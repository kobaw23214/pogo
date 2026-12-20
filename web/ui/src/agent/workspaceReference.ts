import { workspaceFilePath } from "./officeFiles";

// The files panel names a file from the server's root ("agents/ag_x/docs/a.md");
// a message names its files from the conversation's own workspace ("docs/a.md"),
// which is what the server resolves a file part against. Vue-free and tested.

/**
 * The panel's path as the composer wants it: relative to the conversation's
 * workspace. `workspace` is that workspace from the root, "" when it is the
 * root itself. null when the file is not inside the workspace (the server
 * would refuse it at send), or names the workspace folder itself.
 */
export function workspaceRelativePath(path: string, workspace: string): string | null {
  const file = workspaceFilePath(path).replace(/^\/+/, "");
  const root = workspaceFilePath(workspace).replace(/^\/+/, "");
  if (!file || file.startsWith("..")) return null;
  if (!root) return file;
  if (file === root || !file.startsWith(`${root}/`)) return null;
  return file.slice(root.length + 1);
}

/** A workspace folder, absolute, as a path from the server's root ("" = the root itself or not under it). */
export function workspaceFromRoot(absolute: string, serverRoot: string): string {
  const root = serverRoot.replace(/\/+$/, "");
  const folder = absolute.replace(/\/+$/, "");
  return root && folder.startsWith(`${root}/`) ? folder.slice(root.length + 1) : "";
}
