#!/usr/bin/env python3
"""内网里构建缺了依赖（F2）的走查：真的依赖代理、真的 runner、真的 pogo -web，脚本化的假模型。

在验收脚本的 product 一套上跑（pogo/scripts/web-services/acceptance），名字前缀 claude-l7-，端口 6040–6047：

    web-deps-missing.py up      起依赖代理（sealed：不填仓库、出不去），把一份缓存并入基础库，再起 product 一套接上它
    web-deps-missing.py run     走一遍：写 walk.json，截图（要先在 pogo/web/ui 里 npm run build，up 才编得进页面）
    web-deps-missing.py down    删掉这套环境建的一切（容器、卷、网络、镜像）

走的几步：
  1. 代理只有基础库：验收脚本留下的代理缓存（.localagent/accept-cache/proxy-<架构>.tar）并入基础库，四类仓库都没填；
  2. bob（普通账号）导入一个 Java 服务，要 commons-lang3 3.17.0（基础库只有 3.12.0、3.14.0）：换上时构建没过，
     构建记录里有 missing，写着能用 3.14.0、3.12.0；
  3. bob 的 Agent 取出副本构建：工具结果里有 missing、可用的版本和一句提示；改成 3.14.0 再构建：过；
  4. admin（管理员）导入一个 Python 服务，钉 fastapi==0.115.0（基础库只有 0.165.0）：pip 说没有合要求的版本，
     记录里同样有 missing；Agent 改成 0.165.0 再构建：过；
  5. 页面（web-deps-missing.cjs），两个人、桌面和手机宽度：版本页顶上写缺几个依赖，“看缺了哪些”进构建详情（59 号稿），
     没过的那一步自动展开；两个人都能下载缺失清单（带 # platform、Python 服务带 # python）；点一个可用的版本、
     “让 Agent 改用…”把话放进输入框，不发；普通账号复制清单；管理员点“去补齐依赖”到设置页那张卡片。都截图。

用的是假模型，不连任何模型服务。
"""
from __future__ import annotations

import json
import os
import subprocess
import tempfile
import sys
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
SUITE = HERE.parent / "web-services"
for name, value in {"ACCEPT_PREFIX": "claude-l7-", "ACCEPT_SHIFT": "1", "ACCEPT_PORT": "6040", "ACCEPT_PRODUCT_PORT": "6042",
                    "ACCEPT_UPGRADE_PORT": "6044", "ACCEPT_CANARY_PORT": "6046", "ACCEPT_DELIVERY_PORT": "6047"}.items():
    os.environ.setdefault(name, value)
sys.path.insert(0, str(SUITE / "acceptance"))
sys.path.insert(0, str(SUITE / "walkthrough"))

from acceptlib import dock, proxy, samples, stack as stacks, units  # noqa: E402
from acceptlib.tarball import Tree  # noqa: E402
from walklib.bench import cache_copy  # noqa: E402

JAVA, PYTHON = "订单服务", "报表服务"
LANG3 = """    <dependency>
      <groupId>org.apache.commons</groupId>
      <artifactId>commons-lang3</artifactId>
      <version>{version}</version>
    </dependency>
"""


def log(text: str) -> None:
    print(time.strftime("%H:%M:%S ") + text, flush=True)


def python_toolchain() -> None:
    """Python 的构建镜像不联网：用本机已有的正式构建镜像，只用不改。"""
    if os.environ.get("ACCEPT_BUILD_PYTHON_IMAGE"):
        return
    found = sorted((row["CreatedAt"], f"{row['Repository']}:{row['Tag']}") for row in dock.images()
                   if row["Repository"].endswith("-build-python") and not row["Repository"].startswith("claude-") and row["Tag"] != "<none>")
    if not found:
        sys.exit("本机没有 Python 的构建镜像（*-build-python）；用 ACCEPT_BUILD_PYTHON_IMAGE 指定一个")
    os.environ["ACCEPT_BUILD_PYTHON_IMAGE"] = found[-1][1]


def without_secrets(tree: Tree) -> Tree:
    manifest = samples.manifest(tree)
    manifest["env"] = [entry for entry in manifest.get("env", []) if not entry.get("secret")]
    manifest["test"] = []
    return samples.set_manifest(tree, manifest)


def java_project(version: str) -> Tree:
    tree = samples.tree("java")
    tree.replace("pom.xml", "  <dependencies>\n", "  <dependencies>\n" + LANG3.format(version=version))
    return without_secrets(tree)


def python_project(version: str) -> Tree:
    tree = samples.tree("python")
    tree.write("requirements.txt", f"fastapi=={version}\nuvicorn==0.54.0\n")
    return without_secrets(tree)


def up() -> None:
    python_toolchain()
    product = stacks.product()
    proxy.start(product, "sealed")
    state = proxy.state()
    if not state["cache"].get("base_entries"):
        kept = cache_copy()
        if kept is None:
            sys.exit("没有找到验收脚本留下的代理缓存（proxy-<架构>.tar），ACCEPT_CACHE 指过去")
        status, answer = proxy.call("POST", "/v1/cache/import?base=1", kept.read_bytes(), "application/x-tar")
        if status != 200:
            sys.exit(f"依赖代理不收这份缓存：{status} {answer[:300]!r}")
        state = proxy.state()
    if any(r["url"] for r in state["repositories"]):
        sys.exit("这个代理填了仓库，不是要走查的样子")
    log(f"依赖代理：四类仓库都没填，基础库 {state['cache']['base_entries']} 个（{proxy.usage(state['cache'])}）")
    stacks.up(product, None, log=log, deps=True)


def down() -> None:
    import shutil
    from acceptlib.settings import out_dir
    from walklib.bench import Bench
    left = Bench(None, log).down()
    shutil.rmtree(out_dir(), ignore_errors=True)
    log("删干净了" if not left else "还留着：" + "、".join(left))


class Check:
    def __init__(self) -> None:
        self.rows: list[dict] = []

    def __call__(self, what: str, ok: bool, detail: str = "") -> bool:
        self.rows.append({"what": what, "ok": bool(ok), "detail": detail[:600]})
        log(("PASS " if ok else "FAIL ") + what + ("：" + detail[:300] if detail and not ok else ""))
        return bool(ok)


def failed_activation(client: units.Client, unit: str) -> dict:
    """The run that putting version 1 into use came to."""
    settled = client.wait_settled(unit, 900)
    outcome = client.outcome(unit, 1)
    build = outcome.get("build_id") or ""
    run = client.ask("GET", f"/api/web-units/{unit}/builds/{build}") if build else {}
    return {"settled": settled, "outcome": outcome, "run": run}


def agent_builds(client: units.Client, unit: str, fixed: Tree, file: str) -> tuple[dict, dict, dict]:
    """The Agent checks out, builds, changes one file to a version that there is, and builds again."""
    folder = units.folder_of(client, unit)
    talk = client.conversation()
    talk.send([units.tool_step("checkout", unit), units.tool_step("build", unit, project_root=folder)])
    talk.wait(900)
    first = talk.results()
    talk.send([{"tool": "write", "args": {"path": f"{folder}/{file}", "content": fixed.text(file)}}, units.tool_step("build", unit, project_root=folder)])
    talk.wait(900)
    second = talk.results()
    return (units.result_json(first[-1]) if first else {}, units.result_json(second[-1]) if second else {},
            {"first": first[-1] if first else "", "second": second[-1] if second else "", "session": talk.id})


def missing_of(run: dict) -> list[dict]:
    return run.get("missing") or []


def brief_bytes(text: str) -> dict:
    """How much the missing dependencies add to what the model reads."""
    value = units.result_json(text)
    build = value.get("build") or {}
    without = {**value, "build": {k: v for k, v in build.items() if k not in ("missing", "missing_more", "missing_hint")}}
    whole, less = len(json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode()), len(json.dumps(without, ensure_ascii=False, separators=(",", ":")).encode())
    return {"result_bytes": whole, "without_missing_bytes": less, "added_bytes": whole - less}


def run(out: Path) -> int:
    product = stacks.product()
    if not product.is_up() or proxy.mode() != "sealed":
        sys.exit("环境没有起，或者代理不是 sealed：先跑 web-deps-missing.py up")
    out.mkdir(parents=True, exist_ok=True)
    check = Check()
    record: dict = {"origin": product.origin}
    state = proxy.state()
    check("代理没填仓库，只有基础库", not any(r["url"] for r in state["repositories"]) and state["cache"].get("base_entries", 0) > 0 and "versions" in (state.get("features") or []),
          json.dumps({"repositories": [r["url"] for r in state["repositories"]], "cache": state["cache"], "features": state.get("features")})[:400])

    bob, admin = units.account_client(product, "bob", "l7"), units.account_client(product, "admin", "l7a")
    for client in (bob, admin):
        for row in client.list():
            if row.get("name") in (JAVA, PYTHON):
                client.units.append(row["id"])
        client.cleanup()
        client.units.clear()
        client._agent = ""

    # bob, Java: what Maven asked the proxy for
    java = bob.import_project(java_project("3.17.0"), JAVA, start=True)
    activation = failed_activation(bob, java)
    missing = missing_of(activation["run"])
    lang3 = next((m for m in missing if m.get("name") == "org.apache.commons:commons-lang3"), {})
    check("Java：换上时构建没过", activation["run"].get("state") == "failed", json.dumps(activation["outcome"])[:300])
    check("Java：记录里的 missing 是 commons-lang3 3.17.0，基础库和缓存里没有", (lang3.get("kind"), lang3.get("version"), lang3.get("reason")) == ("maven", "3.17.0", "absent") and lang3.get("path", "").endswith("commons-lang3-3.17.0.pom"), json.dumps(missing)[:500])
    check("Java：可用的版本是 3.14.0、3.12.0，都在基础库里", [(v["version"], v.get("base")) for v in lang3.get("available") or []] == [("3.14.0", True), ("3.12.0", True)], json.dumps(lang3)[:300])
    told, fixed, texts = agent_builds(bob, java, java_project("3.14.0"), "pom.xml")
    said = (told.get("build") or {})
    check("Java：Agent 的 build 结果里有 missing、可用的版本和提示", said.get("state") == "failed" and any(m.get("name") == "org.apache.commons:commons-lang3" and m.get("available") == ["3.14.0", "3.12.0"] for m in said.get("missing") or []) and bool(said.get("missing_hint")),
          texts["first"][:600])
    check("Java：改成 3.14.0 以后构建通过", (fixed.get("build") or {}).get("state") == "succeeded", texts["second"][:300])
    record["java"] = {"unit": java, "run": activation["run"], "agent_first": told, "agent_second": fixed, "bytes": brief_bytes(texts["first"]) if texts["first"] else {}}

    # admin, Python: what pip said
    py = admin.import_project(python_project("0.115.0"), PYTHON, start=True)
    activation = failed_activation(admin, py)
    missing = missing_of(activation["run"])
    fastapi = next((m for m in missing if m.get("name") == "fastapi"), {})
    check("Python：换上时构建没过", activation["run"].get("state") == "failed", json.dumps(activation["outcome"])[:300])
    check("Python：记录里的 missing 是 fastapi 0.115.0，没有合要求的版本", (fastapi.get("kind"), fastapi.get("version"), fastapi.get("reason")) == ("pypi", "0.115.0", "no-match"), json.dumps(missing)[:500])
    check("Python：可用的版本是 0.165.0，合这台机器", [(v["version"], v.get("elsewhere", False)) for v in fastapi.get("available") or []] == [("0.165.0", False)], json.dumps(fastapi)[:300])
    told, fixed, texts2 = agent_builds(admin, py, python_project("0.165.0"), "requirements.txt")
    said = (told.get("build") or {})
    check("Python：Agent 的 build 结果里有 missing", said.get("state") == "failed" and any(m.get("name") == "fastapi" and m.get("available") == ["0.165.0"] for m in said.get("missing") or []), texts2["first"][:600])
    check("Python：改成 0.165.0 以后构建通过", (fixed.get("build") or {}).get("state") == "succeeded", texts2["second"][:300])
    record["python"] = {"unit": py, "run": activation["run"], "agent_first": told, "agent_second": fixed, "bytes": brief_bytes(texts2["first"]) if texts2["first"] else {}}

    # what the owner and an administrator see
    people = {}
    for key, client, unit, name in (("bob", bob, java, JAVA), ("admin", admin, py, PYTHON)):
        session = client.ask("POST", f"/api/apps/{client.agent()}/sessions", {"approval_mode": "auto"})["id"]
        people[key] = {"token": product.tokens["accounts"][key], "agent": client.agent(), "session": session, "unit": unit, "name": name}
    shots = out / "shots"
    shot = subprocess.run(["node", str(HERE / "web-deps-missing.cjs")], input=json.dumps({"origin": product.origin, "out": str(shots), "people": people}), text=True, capture_output=True, timeout=900)
    print(shot.stdout + shot.stderr, flush=True)
    for line in shot.stdout.splitlines():
        if line.startswith(("PASS ", "FAIL ")):
            check.rows.append({"what": line[5:], "ok": line.startswith("PASS"), "detail": ""})
    check("截图脚本跑完", shot.returncode == 0, shot.stderr[-600:])
    record["checks"] = check.rows
    (out / "walk.json").write_text(json.dumps(record, ensure_ascii=False, indent=1))
    failed = [row for row in check.rows if not row["ok"]]
    log(f"{len(check.rows) - len(failed)} 项过，{len(failed)} 项没过；记录在 {out / 'walk.json'}")
    return 1 if failed else 0


def main() -> int:
    action = sys.argv[1] if len(sys.argv) > 1 else ""
    if action == "up":
        up()
        return 0
    if action == "run":
        return run(Path(sys.argv[2]) if len(sys.argv) > 2 else Path(tempfile.gettempdir()) / "pogo-l7-walk" / time.strftime("%Y%m%d-%H%M%S"))
    if action == "down":
        down()
        return 0
    print(__doc__)
    return 2


if __name__ == "__main__":
    sys.exit(main())
