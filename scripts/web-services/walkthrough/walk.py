#!/usr/bin/env python3
"""真模型走查：把常驻服务的走查清单（C1、S1–S28）在一套隔离的环境里各跑几遍，出一张表和原始记录。

    walk.py up        起环境：网关、runner、真的 pogo -web、走查的模型（默认是脚本化的假模型）
    walk.py run       跑场景，写表和记录
    walk.py down      删掉这套环境建的一切（容器、卷、网络、镜像、临时文件）
    walk.py all       up、run、down 一起
    walk.py selftest  不起环境：拿造出来的记录检查每条判定看得出错
    walk.py relaycheck  要环境起着：另起一个假模型当上游，检查 relay 转得过去、数得对、到上限就停、密钥不外露

默认不连外面：模型是假的，依赖代理只有验收脚本留下的缓存。用真模型要明说
--model relay 和上游的地址、模型名、放密钥的环境变量名（密钥只从环境变量读，不打印、不落盘）。
详见同目录的 README.md。
"""
from __future__ import annotations

import argparse
import os
import shutil
import sys
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent / "acceptance"))


def options() -> argparse.Namespace:
    parser = argparse.ArgumentParser(prog="walk.py", description=__doc__.splitlines()[0])
    parser.add_argument("action", choices=["up", "run", "down", "all", "selftest", "status", "relaycheck"])
    where = parser.add_argument_group("环境")
    where.add_argument("--prefix", default=os.environ.get("ACCEPT_PREFIX") or "claude-ws-host-rm-", help="Docker 里一切东西的名字前缀（ACCEPT_PREFIX）")
    where.add_argument("--shift", default=os.environ.get("ACCEPT_SHIFT") or "3", help="端口和网段挪几格，0–3（ACCEPT_SHIFT）；别的线占着的不能用")
    where.add_argument("--rev", default=None, help="用这个提交（或含 pogo/ 的目录）构建程序；默认当前检出")
    model = parser.add_argument_group("模型")
    model.add_argument("--model", choices=["fake", "relay"], default="fake", help="fake：脚本化的假模型（默认）；relay：转给上游的真模型")
    model.add_argument("--upstream-url", default="", help="relay：上游的 OpenAI 兼容地址，到 /v1 为止")
    model.add_argument("--upstream-model", default="", help="relay：上游的模型名")
    model.add_argument("--upstream-key-env", default="", help="relay：放上游密钥的环境变量的名字（不是密钥本身）")
    limits = parser.add_argument_group("上限")
    limits.add_argument("--runs", type=int, default=2, help="每条跑几遍（默认 2）")
    limits.add_argument("--max-calls", type=int, default=40, help="每一遍最多几次模型调用；到了就停在那里（默认 40）")
    limits.add_argument("--max-total", type=int, default=0, help="整个走查最多几次模型调用；到了就不再开新的一遍（默认不限）")
    limits.add_argument("--turn-seconds", type=int, default=900, help="每句话最多等几秒，到了就停掉这一轮（默认 900）")
    pick = parser.add_argument_group("跑哪些")
    pick.add_argument("--only", default="", help="只跑这些，逗号分开，比如 S2,S8")
    pick.add_argument("--skip", default="", help="不跑这些")
    agent = parser.add_argument_group("Agent")
    agent.add_argument("--tools", default="web_service,read,ls,find,grep,write,edit", help="走查的 Agent 选的工具")
    agent.add_argument("--instructions", default="帮用户维护他们的网站和服务。", help="走查的 Agent 的说明")
    parser.add_argument("--out", default="", help="表和原始记录放在哪个目录（默认 /private/tmp 下按时间起名）")
    parser.add_argument("--keep", action="store_true", help="all：跑完不删环境")
    parser.add_argument("--keep-runs", action="store_true", help="每一遍跑完不删它的 Agent、服务和会话（要看页面时用）")
    return parser.parse_args()


def main() -> int:
    given = options()
    os.environ["ACCEPT_PREFIX"], os.environ["ACCEPT_SHIFT"] = given.prefix, str(given.shift)
    if given.action == "selftest":
        import walk_selftest
        return walk_selftest.main()

    from acceptlib.settings import out_dir
    from walklib.bench import Bench

    def log(text: str) -> None:
        print(time.strftime("%H:%M:%S ") + text, flush=True)

    bench = Bench(given.rev, log)
    upstream = None
    if given.model == "relay":
        if not (given.upstream_url and given.upstream_model and given.upstream_key_env):
            sys.exit("relay 要 --upstream-url、--upstream-model 和 --upstream-key-env")
        key = os.environ.get(given.upstream_key_env, "")
        if not key:
            sys.exit(f"环境变量 {given.upstream_key_env} 是空的")
        upstream = {"url": given.upstream_url, "model": given.upstream_model, "key": key}

    if given.action == "relaycheck":
        if not bench.is_up():
            sys.exit("环境没有起：先跑 walk.py up")
        from walklib import relaycheck
        return relaycheck.main(bench, log)
    if given.action == "status":
        print(f"{bench.stack.name}: {'起着' if bench.is_up() else '没起'} {bench.stack.origin}，依赖代理{'开着' if bench.has_deps() else '没开'}")
        return 0
    code = 0
    try:
        if given.action in ("up", "all"):
            bench.up(given.model, upstream)
            log(f"起来了：{bench.stack.origin}（名字以 {bench.stack.p} 开头），模型是 {given.model}")
        if given.action in ("run", "all"):
            if not bench.is_up():
                sys.exit("环境没有起：先跑 walk.py up")
            from walklib.runner import Walk
            if given.action == "run":
                bench.install_model(given.model, upstream)  # the model asked for now, whatever up put in
            out = Path(given.out) if given.out else out_dir().parent / (given.prefix + "results") / time.strftime("%Y%m%d-%H%M%S")
            walk = Walk(bench, given, upstream, out, log)
            code = walk.run()
            log(f"表和记录在 {out}")
    finally:
        if given.action == "down" or given.action == "all" and not given.keep:
            left = bench.down()
            shutil.rmtree(out_dir(), ignore_errors=True)
            log("删干净了" if not left else "还留着：" + "、".join(left))
    return code


if __name__ == "__main__":
    sys.exit(main())
