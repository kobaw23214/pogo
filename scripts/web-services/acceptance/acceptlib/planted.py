"""A build of a conversation's website, where nothing in the product orders one yet.

The host keeps an account of every build order in its private directory and takes
up the unfinished ones when it starts (webservice/manager_builds.go, loadRuns and
resumeRuns). What is written here is such an account: an order to build, changing
no service. The host then really has the runner build it, and the pages' routes
have something to show. Once the Agent's tool can build, order it there instead.
"""
from __future__ import annotations

import hashlib
import io
import json
import tarfile
import uuid

from . import dock
from .qa import now
from .stack import REGISTRY, Stack


def record(stack: Stack, service_id: str) -> dict:
    """What the host has on record of a service: its scope and where its conversation's files are."""
    dock.guard(stack.host)
    for file in ("services.json", "registry.json"):
        text = dock.run("exec", stack.host, "cat", f"{REGISTRY}/{file}", check=False).stdout
        found = (json.loads(text).get("records") or {}).get(service_id) if text else None
        if found:
            return found
    return {}


def order(stack: Stack, service_id: str, folder: str, steps: list[dict], artifact: dict, profile: str, version: str) -> str:
    """Put an unfinished order there; the host carries it out from its next start on. The build's id."""
    of = record(stack, service_id)
    build_id = "bld_" + uuid.uuid4().hex
    spec = {"name": of["spec"]["name"], "project_root": folder, "profile": profile, "version": version, "start_argv": ["{{ARTIFACT}}"], "health_path": "/health", "build": steps, "artifact": artifact}
    run = {
        "build_id": build_id, "service_id": service_id, "name": spec["name"], "operation_id": "op-" + uuid.uuid4().hex[:20], "purpose": "artifact", "state": "preparing",
        "steps": [{"kind": "source", "name": "source", "state": "pending"}] + [{"kind": "build", "name": " ".join(s["argv"]), "toolchain": s["toolchain"], "argv": s["argv"], "state": "pending"} for s in steps],
        "created_at": now(), "updated_at": now(), "file_version": 1, "owner": of["owner"], "session": of["session"], "workspace": of["workspace"],
        "order": hashlib.sha256(build_id.encode()).hexdigest(), "subject": service_id, "spec": spec, "parts": {},
    }
    data, buffer = json.dumps(run).encode(), io.BytesIO()
    with tarfile.open(fileobj=buffer, mode="w") as archive:
        for name, body in (("builds", None), (f"builds/{build_id}.json", data)):
            info = tarfile.TarInfo(name)
            info.uid = info.gid = 1000
            info.mode = 0o600 if body else 0o700
            info.type = tarfile.REGTYPE if body else tarfile.DIRTYPE
            info.size = len(body or b"")
            archive.addfile(info, io.BytesIO(body) if body else None)
    dock.put_archive(stack.host, REGISTRY, buffer.getvalue())
    return build_id
