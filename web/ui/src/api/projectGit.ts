import { projectGitRequest } from "./client";

export type ProjectGitScope = "combined" | "staged" | "working" | "commit";
export interface ProjectGitStat { added: number; removed: number }
export interface ProjectGitChange {
  path: string;
  index: string;
  worktree: string;
  combined?: string;
  stats?: Partial<Record<ProjectGitScope, ProjectGitStat>>;
}
export interface ProjectGitCommit { hash: string; subject: string; author: string; date: string }
export interface ProjectGitState {
  enabled: boolean;
  existing: boolean;
  canWrite: boolean;
  protectedTracked?: boolean;
  trackedSystemFiles?: string[];
  possibleLegacyUploads?: string[];
  ignoreDotDirectories?: boolean;
  hasConflicts?: boolean;
  folder: string;
  parent?: string;
  unavailable?: "parent_outside" | "unsupported" | "reserved" | "too_large";
  branch?: string;
  head?: string;
  committedHash?: string;
  warning?: "index_refresh_failed";
  revision?: string;
  truncated?: boolean;
  changes?: ProjectGitChange[];
  history?: ProjectGitCommit[];
}
export interface ProjectGitDiff { patch: string; binary?: boolean; truncated?: boolean }

export function projectGitCommitHash(details: unknown): string | undefined {
  if (!details || typeof details !== "object" || !("committedHash" in details)) return undefined;
  const hash = details.committedHash;
  return typeof hash === "string" && /^[0-9a-f]{40}$/.test(hash) ? hash : undefined;
}

const queryFor = (dir: string) => new URLSearchParams({ dir: dir || "." });
export function projectGitFolder(sid: string, dir: string, signal?: AbortSignal) {
  const query = queryFor(dir);
  query.set("summary", "1");
  return projectGitRequest<ProjectGitState>("GET", sid, "", query, undefined, signal);
}
export const projectGitState = (sid: string, dir: string, signal?: AbortSignal) =>
  projectGitRequest<ProjectGitState>("GET", sid, "", queryFor(dir), undefined, signal);
export const setProjectGitEnabled = (sid: string, dir: string, enabled: boolean) =>
  projectGitRequest<ProjectGitState>("PUT", sid, "", queryFor(dir), { enabled });
export const setProjectGitIgnoreDots = (sid: string, dir: string, ignoreDotDirectories: boolean) =>
  projectGitRequest<ProjectGitState>("PUT", sid, "", queryFor(dir), { ignoreDotDirectories });
export const projectGitDiff = (sid: string, dir: string, path: string, scope: ProjectGitScope, signal?: AbortSignal, revision?: string, hash?: string) => {
  const query = queryFor(dir);
  query.set("path", path);
  query.set("scope", scope);
  if (revision) query.set("revision", revision);
  if (hash) query.set("hash", hash);
  return projectGitRequest<ProjectGitDiff>("GET", sid, "diff", query, undefined, signal);
};
export const commitProjectGit = (sid: string, dir: string, paths: string[], message: string, revision: string) =>
  projectGitRequest<ProjectGitState>("POST", sid, "commit", queryFor(dir), { paths, message, revision });

export const projectGitCommitFiles = (sid: string, dir: string, hash: string, signal?: AbortSignal) => {
  const query = queryFor(dir);
  query.set("hash", hash);
  return projectGitRequest<{changes: ProjectGitChange[] | null; truncated: boolean}>("GET", sid, "history", query, undefined, signal);
};
export const projectGitHistory = (sid: string, dir: string, signal?: AbortSignal) =>
  projectGitRequest<ProjectGitCommit[]>("GET", sid, "history", queryFor(dir), undefined, signal);
