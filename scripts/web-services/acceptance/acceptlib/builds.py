"""Building a project on the runner by the wire contract alone (docs/design/web-services.md 4.2)."""
from __future__ import annotations

import time
import uuid
from dataclasses import dataclass, field
from typing import Optional

from . import samples
from .qa import Failed, QA
from .tarball import Tree

OVER = ("succeeded", "failed", "timed-out", "cancelled")
LIMITS = {"cpus": 2, "memory_mib": 2048, "seconds": 600, "disk_mib": 4096}

NO_CAPABILITIES = "runner 还没有 capabilities（404）"
NAMES = {"build": "构建", "artifact-launch": "从构建结果启动", "secrets-file": "启动时注入密钥", "restart-loop": "退出后自动拉起", "loopback-network": "新的网络布局", "usage": "用量"}


def why_not(qa: QA, *features: str, profile: str = "", version: str = "") -> str:
    """Why this runner cannot do what an item needs; empty when it can."""
    capabilities = qa.runner_capabilities()
    if capabilities is None:
        return NO_CAPABILITIES + "，没有做：" + "、".join(NAMES[f] for f in features)
    missing = [f for f in features if f not in (capabilities.get("features") or [])]
    if missing:
        return "runner 没有报告这些功能：" + "、".join(f"{NAMES[f]}（{f}）" for f in missing)
    if profile:
        rows = [r for r in capabilities.get("profiles") or [] if r["profile"] == profile and (not version or r["version"] == version)]
        if not rows:
            return f"runner 的登记表里没有 {profile} {version}".strip()
        usable = [r for r in rows if r.get("run") and (r.get("build") or "build" not in features)]
        if not usable:
            return f"{profile} {version} 不可用：" + "；".join(r.get("reason") or "没有说明原因" for r in rows)
    return ""


@dataclass
class Outcome:
    qa: QA
    build_id: str
    build: dict = field(default_factory=dict)
    receipt: dict = field(default_factory=dict)
    seconds: float = 0

    @property
    def state(self) -> str:
        return self.build.get("state", "")

    @property
    def ok(self) -> bool:
        return self.state == "succeeded"

    @property
    def artifact(self) -> dict:
        return self.build.get("artifact") or {}

    @property
    def error(self) -> dict:
        return self.build.get("error") or {}

    def reference(self) -> dict:
        ref = {"build_id": self.build_id, "digest": self.artifact.get("digest", "")}
        if self.artifact.get("entry"):
            ref["entry"] = self.artifact["entry"]
        return ref

    def logs(self, step: Optional[int] = None) -> str:
        text = ""
        steps = range(len(self.build.get("steps") or [])) if step is None else [step]
        for index in steps:
            cursor = ""
            for _ in range(200):
                page = self.qa.runner("build-logs", {"build_id": self.build_id, "step": index, "cursor": cursor, "limit": 65536})
                text += page["text"]
                if not page["text"] or page["next_cursor"] == cursor:
                    break
                cursor = page["next_cursor"]
        return text

    def reports(self) -> list[dict]:
        return self.qa.runner("build-reports", {"build_id": self.build_id}) or []

    def why(self) -> str:
        """Everything worth printing about a build that did not succeed."""
        parts = [self.state]
        if self.error:
            parts.append(f"{self.error.get('code', '')} {self.error.get('message', '')} {self.error.get('details') or ''}".strip())
        try:
            parts.append(self.logs().strip()[-400:])
        except Failed as error:
            parts.append(f"（取不到日志：{error}）")
        return " | ".join(p for p in parts if p)


def run(qa: QA, project: Tree, purpose: str = "artifact", steps: Optional[list] = None, artifact: Optional[dict] = None, profile: str = "", version: str = "",
        limits: Optional[dict] = None, service_id: str = "", seconds: float = 900, wait: bool = True, scope: str = "") -> Outcome:
    """Create a build, stream the source and wait. The manifest says what is not given."""
    manifest = samples.manifest(project) if "pogo-web.json" in project.files else {}
    steps = steps if steps is not None else manifest.get("test" if purpose == "test" else "build", [])
    request = {
        "build_id": "bld_" + uuid.uuid4().hex, "owner": qa.owner, "scope": scope or qa.session, "service_id": service_id, "purpose": purpose,
        "profile": profile or manifest.get("profile", ""), "version": version or manifest.get("version", ""), "steps": steps,
        "source_digest": project.digest(), "limits": {**LIMITS, **(limits or {})},
    }
    if purpose == "artifact":
        request["artifact"] = artifact or manifest.get("artifact")
    started = time.monotonic()
    outcome = Outcome(qa, request["build_id"])
    outcome.build = qa.runner("build-create", {"build": request})
    if outcome.build.get("state") == "waiting-source":
        outcome.receipt = qa.runner("build-source/" + outcome.build_id, project.tar(root=False), method="PUT", kind="application/x-tar", timeout=600)
    if wait:
        wait_over(outcome, seconds)
        outcome.seconds = time.monotonic() - started
    return outcome


def wait_over(outcome: Outcome, seconds: float = 900) -> Outcome:
    deadline = time.monotonic() + seconds
    while True:
        outcome.build = outcome.qa.runner("build-status", {"build_id": outcome.build_id})
        if outcome.state in OVER or time.monotonic() > deadline:
            return outcome
        time.sleep(0.5)


def wait_state(outcome: Outcome, states: tuple, seconds: float = 120) -> bool:
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        outcome.build = outcome.qa.runner("build-status", {"build_id": outcome.build_id})
        if outcome.state in states:
            return True
        if outcome.state in OVER:
            return False
        time.sleep(0.3)
    return False
