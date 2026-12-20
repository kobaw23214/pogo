#!/usr/bin/env python3
"""See a service's live usage curves in a real browser, on an isolated acceptance product stack (stack.up first):
a standing service's 资源 tab and a conversation's website's 资源 tab, with readings from real containers.

    ACCEPT_PREFIX=claude-… ACCEPT_OUT=… web-service-usage.py <screenshots folder>
"""
import json
import re
import secrets
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlsplit

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
sys.path.insert(0, str(HERE.parent / "web-services" / "acceptance"))
from acceptlib import offline, stack, units  # noqa: E402
from acceptlib.settings import PREFIX  # noqa: E402


def main():
    if len(sys.argv) != 2:
        raise SystemExit(__doc__)
    shots = Path(sys.argv[1]).resolve()
    shots.mkdir(parents=True, exist_ok=True)
    env = stack.product()
    address = urlsplit(env.origin)
    if not PREFIX.startswith("claude-") or address.hostname != "127.0.0.1" or address.port in (19770, 19771):
        raise SystemExit("requires an isolated local acceptance product stack")
    owner = units.Client(env, "admin", "usage-owner")
    try:
        unit = owner.import_project(offline.project("python"), "usage-python", True)
        running = owner.wait_running(unit, 360)
        if not running.ok:
            raise RuntimeError(f"the sample did not start: {running.why}")
        talk = owner.conversation()
        app = (REPO / "pogo/testdata/web-services/fixtures/legacy-python/app.py").read_text()
        talk.send([{"tool": "write", "args": {"path": "usage-site/app.py", "content": app}},
                   {"tool": "web_service", "args": {"action": "start", "operation_id": "op-" + secrets.token_hex(8), "name": "usage-site", "project_root": "usage-site",
                                                    "profile": "python-web", "start_argv": ["python3", "app.py"], "health_path": "/health"}}])
        talk.wait()
        said = talk.results()
        found = [re.search(r'"service_id":\s*"([^"]+)"', text) for text in reversed(said)]
        site = next((match[1] for match in found if match), None)
        if not site:
            raise RuntimeError(f"the conversation's website did not start: {said[-1][:300] if said else 'no answer'}")
        setup = {"origin": env.origin, "token": env.tokens["accounts"][owner.account], "agent": owner.agent(), "session": talk.id,
                 "unit": unit, "unitAddress": owner.address(unit), "site": site, "shots": str(shots)}
        subprocess.run(["node", str(HERE / "web-service-usage.cjs")], input=json.dumps(setup).encode(), check=True)
    finally:
        owner.cleanup()


if __name__ == "__main__":
    main()
