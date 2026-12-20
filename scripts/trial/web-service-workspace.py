#!/usr/bin/env python3
"""Drive the A+B browser test on an already running isolated acceptance product stack."""
import json
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlsplit

HERE = Path(__file__).resolve().parent
SUITE = HERE.parent / "web-services"
sys.path.insert(0, str(SUITE / "acceptance"))
sys.path.insert(0, str(SUITE / "walkthrough"))
from acceptlib import stack, units
from acceptlib.settings import PREFIX
from walklib import services


def main():
    env = stack.product()
    address = urlsplit(env.origin)
    if not PREFIX.startswith("claude-") or address.hostname != "127.0.0.1" or address.port in (19770, 19771):
        raise SystemExit("需要本机独立的验收 product 实例")
    owner = units.Client(env, "admin", "workspace-owner")
    editor = units.Client(env, "bob", "workspace-editor")
    try:
        unit = owner.import_project(services.orders(), "工作区验收", True)
        running = owner.wait_running(unit)
        if not running.ok:
            raise RuntimeError(running.why)
        people = {}
        for key, client in (("owner", owner), ("editor", editor)):
            people[key] = {"agent": client.agent(), "session": client.conversation().id,
                           "token": env.tokens["accounts"][client.account], "account": client.account}
        setup = {"origin": env.origin, "unit": unit, "people": people, "otherSession": editor.conversation().id}
        return subprocess.run(["node", str(HERE / "web-service-workspace.cjs")],
                              input=json.dumps(setup).encode()).returncode
    finally:
        editor.cleanup()
        owner.cleanup()


if __name__ == "__main__":
    sys.exit(main())
