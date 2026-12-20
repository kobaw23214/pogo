"""What every acceptance script needs. Imported first: it puts acceptlib on the path."""
from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from acceptlib import builds, dock, imagery, probing, qa, report, samples, stack, wire  # noqa: E402,F401
from acceptlib.qa import Direct, Failed, QA, fetcher  # noqa: E402,F401
from acceptlib.report import Item, Skip, Stop, main  # noqa: E402,F401
from acceptlib.settings import FIXTURES, PREFIX, SAMPLES, env, out_dir  # noqa: E402,F401
from acceptlib.tarball import Tree  # noqa: E402,F401

LEGACY = {"legacy-python": ("python-web", ["python3", "app.py"]), "legacy-node": ("node-web", ["node", "app.js"])}
LEGACY_RUNTIME = {"internal_port": 8080, "cpus": 1, "memory_mib": 512}


def core() -> stack.Stack:
    found = stack.core()
    if not found.is_up():
        raise Skip("core 环境没有起：先跑 ./up.sh")
    return found


def product() -> stack.Stack:
    if report.STUB:
        return core()  # the stand-in product runs its services on the core stack
    found = stack.product()
    if not found.is_up():
        raise Skip("product 环境没有起：先跑 ./up.sh --stack product")
    return found


def scope(item: Item, label: str, owner: str = "") -> QA:
    """A fresh QA identity on the core stack, removed with everything it started."""
    identity = QA.fresh(core(), label, owner)
    if report.STUB:
        from acceptlib import stub
        identity = stub.StubQA(identity.stack, identity.owner, identity.session)
        if stub.RUNNER.cleanup not in item.cleanups:
            item.cleanup(stub.RUNNER.cleanup)
    item.cleanup(identity.delete_session)
    return identity


def host_builds(item: Item, label: str, profile: str = "go-web") -> None:
    """Stop a part that needs the Manager to build and deploy."""
    from acceptlib import hosted
    if report.STUB:
        raise Skip("替身没有主进程这一半")
    why = hosted.why_not(scope(item, label), profile)
    item.need("主进程能构建、换版", not why, why, "主进程")


def standing_service(item: Item, name: str) -> "hosted.Service":
    """A service of a unit of its own, not yet there; removed with its data when the item is over."""
    from acceptlib import hosted
    identity = scope(item, name)
    identity.unit = identity.session
    service = hosted.Service(identity, name)
    item.cleanup(service.remove)
    return service


def fixture(name: str) -> Tree:
    return Tree.read(FIXTURES / name)


def start_legacy(identity: QA, name: str, project: str = "", tree: Tree | None = None, **more) -> tuple[dict, str]:
    """Start one of today's websites with the tool; the settled service and its address ('' when not ready)."""
    profile, argv = LEGACY[name]
    project = project or name
    identity.write(project, tree or fixture(name))
    receipt = identity.tool("start", name=project, project_root=project, profile=profile, start_argv=argv, health_path="/health", **more)
    service = identity.wait(receipt["service_id"])
    return service, identity.open(service["service_id"]) if service["state"] == "ready" else ""


def loopback_runtime(identity: QA) -> tuple[dict, str]:
    """The runtime settings of the new network layout, or why it cannot be used yet."""
    runner = identity.runner_capabilities()
    if runner is None:
        return LEGACY_RUNTIME, "runner 还没有 capabilities（404），新的网络布局没有做"
    if "loopback-network" not in (runner.get("features") or []):
        return LEGACY_RUNTIME, "runner 的 features 里没有 loopback-network"
    gateway = identity.gateway_capabilities()
    if gateway is None:
        return LEGACY_RUNTIME, "网关还没有 capabilities"
    if not gateway.get("drops_website_peers"):
        return LEGACY_RUNTIME, "网关没有报告会断开服务网段来的连接"
    if gateway.get("website_pool") != runner.get("website_pool"):
        return LEGACY_RUNTIME, f"runner 和网关报告的网段不一样：{runner.get('website_pool')} 和 {gateway.get('website_pool')}"
    return {**LEGACY_RUNTIME, "network": "loopback"}, ""


def start_built(item: Item, identity: QA, project: Tree, outcome: builds.Outcome, secrets: dict | None = None, runtime: dict | None = None, seconds: float = 0) -> tuple[Direct, str]:
    """Start a build's result on the runner and publish it on the gateway."""
    manifest = samples.manifest(project)
    resources = manifest.get("resources") or {}
    settings = dict(runtime or loopback_runtime(identity)[0])
    settings.update(cpus=resources.get("cpus", 1), memory_mib=resources.get("memory_mib", 512))
    if resources.get("pids") and "pids_limit" not in settings:
        settings["pids_limit"] = resources["pids"]
    spec = {"name": manifest["name"], "project_root": "source", "profile": manifest["profile"], "version": manifest["version"], "start_argv": manifest["start"],
            "health_path": manifest["health"], "artifact": manifest["artifact"], "build": manifest["build"],
            "env": [{"name": e["name"], "value": e["value"]} for e in manifest.get("env", []) if not e.get("secret")],
            "secrets": [e["name"] for e in manifest.get("env", []) if e.get("secret")], "start_timeout_seconds": manifest.get("start_timeout_seconds", 60)}
    if not secrets:
        spec["secrets"] = []
    direct = Direct(identity, {k: v for k, v in spec.items() if v not in ([], None)}, runtime=settings, artifact=outcome.reference(), secrets=secrets)
    item.cleanup(direct.remove)
    direct.start()
    return direct, direct.publish(seconds or manifest.get("start_timeout_seconds", 60))
