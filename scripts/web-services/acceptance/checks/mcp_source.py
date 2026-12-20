"""Shared by C1 to C5: the MCP fixture as a service, and as a source in the MCP configuration.

How a source names "my service" is not settled yet (design 4.3, last phase). Once
it is, give the entry as JSON with ACCEPT_MCP_SOURCE; UNIT and PATH are replaced:
  ACCEPT_MCP_SOURCE='{"web_unit": "UNIT", "path": "PATH"}'
"""
import json

from common import *
from acceptlib import units

NOT_SETTLED = "“我的服务”当 MCP 来源的接口还没有定（设计文档 4.3，最后一期）"
NAME = "acceptmine"


def site(item: Item, label: str) -> tuple[QA, dict, str]:
    """The fixture as one of today's websites: the judge of the path through the gateway."""
    identity = scope(item, label)
    identity.write("mcp", fixture("mcp-server"))
    receipt = identity.tool("start", name="mcp", project_root="mcp", profile="python-web", start_argv=["python3", "app.py"], health_path="/health")
    service = identity.wait(receipt["service_id"])
    item.need("MCP 夹具作为网站在跑", service["state"] == "ready", str(service.get("last_error")), "夹具")
    return identity, service, identity.open(service["service_id"])


def project(slow: bool = False) -> Tree:
    tree = fixture("mcp-server")
    return samples.set_manifest(tree, {"schema": 1, "name": "mcp-server", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health", "start_timeout_seconds": 30})


def source(item: Item, label: str) -> tuple[units.Client, units.Client, str, units.Conversation]:
    """A unit running the fixture, a source pointing at it, and a conversation whose Agent may use it."""
    template = env("ACCEPT_MCP_SOURCE")
    if not template:
        item.check("MCP 来源能选“我的服务”", False, NOT_SETTLED, "产品")
        raise Stop()
    admin = units.Client(product(), "admin", label)
    client = units.client(item, product(), label, account="admin")
    unit = client.import_project(project(), name=f"{label}-mcp", start=True)
    running = client.wait_running(unit, 300)
    item.need("MCP 服务在跑", running.ok, running.why, "产品")
    entry = json.loads(template.replace("UNIT", unit).replace("PATH", "/mcp"))
    before = admin.ask("GET", "/api/mcp")
    config = before.get("config", before)
    config.setdefault("servers", {})[NAME] = {"tool_timeout_ms": 600000, **entry}
    admin.ask("PUT", "/api/mcp", config)
    agent = client.ask("GET", f"/api/manage/agents/{client.agent()}")
    client.ask("PUT", f"/api/manage/agents/{client.agent()}", {**{k: agent[k] for k in agent if k in ("name", "description", "instructions", "model", "models", "status", "color", "icon", "category", "starters", "tools")},
                                                             "mcp_servers": [NAME], "revision": agent["revision"]})
    return admin, client, unit, client.conversation()


def use(talk: units.Conversation, tool: str, arguments: dict, seconds: float = 120) -> str:
    talk.send([{"tool": f"mcp_{NAME}_{tool}", "args": arguments}])
    talk.wait(seconds)
    results = talk.results()
    return results[-1] if results else f"没有结果，缺 {talk.missing()}"
