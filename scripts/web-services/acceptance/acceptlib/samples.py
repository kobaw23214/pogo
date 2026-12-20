"""The five sample projects and the variations the acceptance items need.

Every sample follows the same protocol (testdata/web-services/README.md), so
one function can check any of them once it is running.
"""
from __future__ import annotations

import json
from dataclasses import dataclass
from typing import Callable, Optional

from .settings import SAMPLES
from .tarball import Tree

NAMES = ("go", "java", "python", "node", "mixed")
LANGUAGE = {"go": "go", "java": "java", "python": "python", "node": "node", "mixed": "java"}
TITLE = {"go": "Go", "java": "Java", "python": "Python", "node": "JS", "mixed": "Vite + Java"}

# file, the line that names the version, how the second version spells it
_VERSION = {
    "go": ("main.go", 'const Version = "1"', 'const Version = "2"'),
    "java": ("src/main/java/sample/notes/NotesApplication.java", 'VERSION = "1"', 'VERSION = "2"'),
    "python": ("service/__init__.py", 'VERSION = "1"', 'VERSION = "2"'),
    "node": ("src/app.ts", "VERSION = '1'", "VERSION = '2'"),
    "mixed": ("src/main/java/sample/mixed/MixedApplication.java", 'VERSION = "1"', 'VERSION = "2"'),
}

# file, the line to put the mistake after, the mistake (a whole line)
_BROKEN = {
    "go": ("main.go", "func main() {\n", "\tvar broken int = \"not a number\"\n"),
    "java": ("src/main/java/sample/notes/NotesController.java", "    public Map<String, List<Note>> list() throws IOException {\n", "        int broken = \"not a number\";\n"),
    "node": ("src/app.ts", "export function createApp(directory: string): Express {\n", "  const broken: number = 'not a number';\n"),
    "mixed": ("src/main/java/sample/mixed/ApiController.java", "    public Map<String, String> health() {\n", "        int broken = \"not a number\";\n"),
}

_EXIT = {
    "go": ("main.go", "func main() {\n", "\tlog.Print(\"ACCEPT-EXIT\")\n\tos.Exit(3)\n"),
    "java": ("src/main/java/sample/notes/NotesApplication.java", "    public static void main(String[] args) {\n", "        System.out.println(\"ACCEPT-EXIT\");\n        System.exit(3);\n"),
    "python": ("app.py", "def main() -> None:\n", "    print(\"ACCEPT-EXIT\", flush=True)\n    sys.exit(3)\n"),
    "node": ("src/server.ts", "import { createApp, VERSION } from './app.js';\n", "if (process.uptime() >= 0) {\n  console.log('ACCEPT-EXIT');\n  process.exit(3);\n}\n"),
    "mixed": ("src/main/java/sample/mixed/MixedApplication.java", "    public static void main(String[] args) {\n", "        System.out.println(\"ACCEPT-EXIT\");\n        System.exit(3);\n"),
}

# file, what the test expects, what it expects wrongly, the name of the test
_FAILING = {
    "go": ("main_test.go", "if len(list.Notes) != 1 ||", "if len(list.Notes) != 2 ||", "TestNotesAreKept"),
    "java": ("src/test/java/sample/notes/NoteStoreTest.java", 'containsExactly("买牛奶")', 'containsExactly("面包")', "notesSurviveAReopen"),
    "python": ("tests/test_api.py", 'client.get("/health").status_code == 200', 'client.get("/health").status_code == 201', "test_health"),
    "node": ("test/app.test.ts", "(await fetch(`${base}/health`)).status, 200", "(await fetch(`${base}/health`)).status, 201", "health"),
    "mixed": ("src/test/java/sample/mixed/MixedApplicationTest.java", "买牛奶\\\"\");", "面包\\\"\");", "aNoteIsKept"),
}


@dataclass
class Variation:
    tree: Tree
    file: str
    line: int = 0
    name: str = ""


def tree(name: str) -> Tree:
    return Tree.read(SAMPLES / name)


def manifest(project: Tree) -> dict:
    return json.loads(project.text("pogo-web.json"))


def set_manifest(project: Tree, value: dict) -> Tree:
    return project.write("pogo-web.json", json.dumps(value, ensure_ascii=False, indent=2) + "\n")


def _insert(project: Tree, file: str, after: str, line: str) -> tuple[Tree, int]:
    changed = project.copy().replace(file, after, after + line)
    at = changed.text(file).index(after) + len(after)
    return changed, changed.text(file)[:at].count("\n") + 1


def second_version(name: str, project: Optional[Tree] = None) -> Tree:
    file, old, new = _VERSION[name]
    return (project or tree(name)).copy().replace(file, old, new)


def broken_compile(name: str, project: Optional[Tree] = None) -> Variation:
    """Does not compile; the compiler must name this file and line."""
    file, after, line = _BROKEN[name]
    changed, number = _insert(project or tree(name), file, after, line)
    return Variation(changed, file, number)


def exits_at_start(name: str, project: Optional[Tree] = None) -> Variation:
    """Builds, then the program ends with status 3 as soon as it starts."""
    file, after, lines = _EXIT[name]
    changed, number = _insert(project or tree(name), file, after, lines)
    return Variation(changed, file, number)


def failing_test(name: str, project: Optional[Tree] = None) -> Variation:
    file, old, new, test = _FAILING[name]
    return Variation((project or tree(name)).copy().replace(file, old, new), file, name=test)


def compiles(name: str) -> bool:
    """Whether the language has a compiler that can refuse a file (A4)."""
    return name in _BROKEN


Fetch = Callable[..., tuple]


def check_running(fetch: Fetch, name: str, version: str = "1", mode: str = "demo", secret_sha256: str = "", loopback: bool = True) -> list[str]:
    """What is wrong with a running sample; an empty list when nothing is.

    fetch(path, method="GET", body="") returns (status, text).
    """
    wrong: list[str] = []

    def get(path: str, expect: int = 200, method: str = "GET", body: str = ""):
        status, text = fetch(path, method, body)
        if status != expect:
            wrong.append(f"{method} {path} 返回 {status}，应该是 {expect}：{text[:160]}")
            return None
        try:
            return json.loads(text)
        except ValueError:
            return text

    health = get("/health")
    if isinstance(health, dict) and health.get("status") != "ok":
        wrong.append(f"/health 的内容不对：{health}")
    info = get("/api/info")
    if isinstance(info, dict):
        for key, want in (("app", f"sample-{name}"), ("version", version), ("mode", mode)):
            if info.get(key) != want:
                wrong.append(f"/api/info 里 {key} 是 {info.get(key)!r}，应该是 {want!r}")
        got = (info.get("secret") or {}).get("sha256", "")
        if got != secret_sha256:
            wrong.append("程序收到的密钥和给它的不一样" if got else ("程序没有收到密钥" if secret_sha256 else ""))
    if loopback:
        reached = get("/api/self")
        if isinstance(reached, dict) and not reached.get("ok"):
            wrong.append(f"经 127.0.0.1 调自己没有成功：{reached}")
    page = get("/")
    if page is not None and "便签" not in str(page):
        wrong.append("首页的内容不对")
    return [w for w in wrong if w]


def add_note(fetch: Fetch, text: str) -> bool:
    status, _ = fetch("/api/notes", "POST", json.dumps({"text": text}, ensure_ascii=False))
    return status == 201


def notes(fetch: Fetch) -> Optional[list[str]]:
    status, text = fetch("/api/notes", "GET", "")
    if status != 200:
        return None
    return [row["text"] for row in json.loads(text)["notes"]]
