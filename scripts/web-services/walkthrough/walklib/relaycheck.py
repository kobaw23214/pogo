"""The relay, without leaving the machine: a second fake model stands in for the upstream.

Checks what a run with a real model depends on and nothing else can show before it: the relay
passes calls through and back, counts them with the usage the upstream reports, stops calling the
upstream at --max-calls, and the key is in neither its log nor `docker inspect`. Afterwards the
fake model is put back.
"""
from __future__ import annotations

import argparse
import json
import tempfile
from pathlib import Path

from acceptlib import dock, imagery
from acceptlib.settings import octets

from . import bench as benches
from .runner import Walk
from .scenarios import BY_ID

KEY = "walk-relaycheck-key-not-a-secret"


def main(bench: benches.Bench, log) -> int:
    upstream_name = bench.stack.p + "model-up"
    if not dock.network(bench.model_network):
        dock.create_network(bench.model_network, internal=False, subnet=f"{octets(217)}.{bench.stack.number * 8 + 5}.0/24")
    dock.remove_containers([upstream_name] if dock.container(upstream_name) else [])
    dock.guard(upstream_name)
    dock.run("run", "-d", "--name", upstream_name, "--network", bench.model_network, "--user", "1000:1000", "--read-only", "--cap-drop", "ALL",
             "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-u", "-I", "-c", benches.MODEL_PROGRAM.read_text(), "8000", "fake")

    def upstream_call(path: str, body: dict) -> str:
        return dock.run("exec", "-i", upstream_name, "/usr/bin/python3", "-I", "-c", benches.MODEL_CALL, "POST", path, data=json.dumps(body).encode()).stdout.decode()

    failures = []
    try:
        dock.wait_for(lambda: dock.run("exec", upstream_name, "/usr/bin/python3", "-I", "-c", benches.MODEL_CALL, "GET", "/walk/stats", check=False).returncode == 0, 20, 0.5)
        upstream = {"url": f"http://{upstream_name}:8000/v1", "model": "accept-model", "key": KEY}
        bench.install_model("relay", upstream)
        scenario = BY_ID["S1"]
        upstream_call("/walk/script", {"match": scenario.turns[0].text, "steps": [{"tool": "web_service", "args": {"action": "list"}, "as": "l"}],
                                       "answer": "这个 Agent 上有两个常驻服务：报表导出和订单接口。订单接口现在是 ${l.standing_services.1.service_version}。"})
        with tempfile.TemporaryDirectory() as folder:
            for cap, wanted in ((40, "过"), (1, "到上限")):
                options = argparse.Namespace(model="relay", runs=1, max_calls=cap, max_total=0, turn_seconds=300, only="S1", skip="",
                                             tools="web_service,read,ls,find,grep,write,edit", instructions="帮用户维护他们的网站和服务。")
                walk = Walk(bench, options, upstream, Path(folder) / f"cap{cap}", lambda _: None)
                record = walk.one(scenario, cap)
                model = record.get("model") or {}
                log(f"--max-calls {cap}：{record['verdict']}，转发 {model.get('calls')} 次，令牌 {model.get('prompt_tokens')}/{model.get('completion_tokens')}，挡下 {model.get('limit_hits')} 次")
                if record["verdict"] != wanted:
                    failures.append(f"--max-calls {cap} 应当是“{wanted}”，得到“{record['verdict']}”")
                if cap == 40 and not model.get("prompt_tokens"):
                    failures.append("没有记下上游报的令牌数")
        if KEY in dock.logs(bench.model, 5000) or KEY in json.dumps(dock.container(bench.model)):
            failures.append("密钥出现在转发程序的日志或 docker inspect 里")
        else:
            log("密钥不在转发程序的日志里，也不在 docker inspect 里")
    finally:
        bench.install_model("fake")
        dock.remove_containers([upstream_name] if dock.container(upstream_name) else [])
    for failure in failures:
        log("不对：" + failure)
    log("relay 自检" + ("通过" if not failures else "没通过") + "；模型换回了假的")
    return 1 if failures else 0
