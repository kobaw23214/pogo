import { afterEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref } from "vue";
import type { ProjectGitState } from "@/api/projectGit";
import { projectGitFolder, setProjectGitEnabled } from "@/api/projectGit";
import { useWorkspaceGit } from "./useWorkspaceGit";

vi.mock("@/api/projectGit", () => ({ projectGitFolder: vi.fn(), setProjectGitEnabled: vi.fn() }));
vi.mock("vue", async original => ({
  ...await original<typeof import("vue")>(),
  onMounted: (fn: () => void) => fn(),
  onBeforeUnmount: () => {},
}));

const scopes: ReturnType<typeof effectScope>[] = [];
const folder = (name: string, enabled = false): ProjectGitState => ({ folder: name, enabled, existing: enabled, canWrite: true });
function mount() {
  const sid = ref("first"), show = vi.fn();
  const scope = effectScope();
  scopes.push(scope);
  const git = scope.run(() => useWorkspaceGit(() => sid.value, () => "workspace", show, vi.fn()))!;
  return { git, sid, show };
}
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
  vi.resetAllMocks();
});

describe("workspace Git opt-in", () => {
  it("browses the enclosing repo without initializing either folder until confirmed", async () => {
    vi.mocked(projectGitFolder).mockImplementation(async (_, name) => (
      name === "project/src" ? { ...folder(name), parent: "project" } : { ...folder(name), existing: name === "project" }
    ));
    vi.mocked(setProjectGitEnabled).mockResolvedValue(folder("project", true));
    const { git, show } = mount();
    await git.lookup("project/src", "enable");
    await git.confirm();
    expect(git.choice.value?.dir).toBe("project");
    expect(setProjectGitEnabled).not.toHaveBeenCalled();
    await git.confirm();
    expect(setProjectGitEnabled).toHaveBeenCalledExactlyOnceWith("first", "project", true);
    expect(git.dir.value).toBe("project");
    expect(show).toHaveBeenCalledOnce();
  });

  it("discards an old folder response when the user switches conversations", async () => {
    let reply!: (s: ProjectGitState) => void;
    vi.mocked(projectGitFolder).mockImplementation(async (_, name) => name === "." ? folder(name) : new Promise(resolve => { reply = resolve; }));
    const { git, sid, show } = mount();
    const pending = git.lookup("previous-project", "enable");
    sid.value = "second";
    reply(folder("previous-project", true));
    await pending;
    expect(git.choice.value).toBeUndefined();
    expect(git.dir.value).toBe(".");
    expect(show).not.toHaveBeenCalled();
    expect(setProjectGitEnabled).not.toHaveBeenCalled();
  });
});
