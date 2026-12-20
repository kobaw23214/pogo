#!/usr/bin/env python3
"""The whole way of a standing service told in words, with the scripted model: what an Agent
asks its owner for, on the owner's cards, in the real page (pogo/webunit/asks.go).

    1 “做一个请假服务，用 Go”          create      → the card to make it; the owner names it otherwise on it
    2 “加一个接口…构建、跑测试”         checkout, write, edit, build, test
    3 “先让我看看效果”                  preview     (when the platform has Agent previews)
    4 “上线吧”                          propose     → the card to put it into use
    5 “重启一下”                        restart     → the card to restart it: “重启，以后不用问”
    6 “回到上一版”                      activate    → the card to go back to version 1
    7 “加个环境变量 LOG_LEVEL=debug”    configure   → the card with the setting before and after
    8 “数据库密码设置一下”               secret      → the card with the box for the value
    9 a scheduled run, nobody there      restart (allowed before), configure, activate → kept as requests:
                                         above the composer, in the panel, on the versions tab; decided there

Needs the walkthrough's isolated stack, with this lane's names (a machine without a
*-build-python:3.11 image names the one it has, as the walkthrough's README says):

    cd pogo/scripts/web-services/walkthrough
    export ACCEPT_PREFIX=claude-l10- ACCEPT_SHIFT=3 ACCEPT_PRODUCT_PORT=6340
    export ACCEPT_BUILD_PYTHON_IMAGE=pogo-web-build-python:20261126-e02d9bc0 WALK_BROWSER_ROUTE_VERIFIED=1
    python3 walk.py up
    python3 ../../trial/web-service-asks.py --out DIR
    python3 walk.py down

Every card is answered in the page the way a person answers it, after a picture of it at a
desktop's width and at a phone's; the pictures and walk.json go to --out.
"""
import argparse
import json
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlsplit

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "web-services" / "acceptance"))
sys.path.insert(0, str(HERE.parent / "web-services" / "walkthrough"))
from acceptlib.settings import PREFIX  # noqa: E402
from walklib import bench as benches, pogo  # noqa: E402

UNIT = "${l.standing_services.0.service_id}"
COPY = "${c.project_root}"

MAIN_GO = '''package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
)

type leave struct {
	Who  string `json:"who"`
	Days int    `json:"days"`
}

func leaves(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode([]leave{{Who: "张三", Days: 2}})
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"ok"}`)
	})
	mux.HandleFunc("GET /api/leaves", leaves)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>请假</title><h1>请假</h1><p><a href="./api/leaves">请假记录</a></p>`)
	})
	address := setting("HOST", "127.0.0.1") + ":" + setting("PORT", "8080")
	log.Print("listening on ", address)
	log.Fatal(http.ListenAndServe(address, mux))
}

func setting(name, otherwise string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return otherwise
}
'''

TEST_GO = '''package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLeaves(t *testing.T) {
	recorder := httptest.NewRecorder()
	leaves(recorder, httptest.NewRequest("GET", "/api/leaves", nil))
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "张三") {
		t.Fatalf("%d %s", recorder.Code, recorder.Body.String())
	}
}
'''


def ws(action, label="", **args):
    step = {"tool": "web_service", "args": {"action": action, **args}}
    if label:
        step["as"] = label
    return step


LIST = ws("list", "l")


def steps(preview):
    """What is said, what the scripted model does for it, and what the card is."""
    out = [
        {"say": "做一个请假服务，用 Go", "card": "ask:create", "name": "1-create", "rename": "请假审批",
         "steps": [ws("create", "made", operation_id="l10-create", display_name="请假", profile="go-web", message="用 Go 做请假服务：先建好，再往里写接口")],
         "answer": "请假服务建好了，接下来往里写接口。"},
        {"say": "加一个 /api/leaves 接口，返回一条示例记录；数据库密码用 DB_PASSWORD 这个密钥。改完构建、跑测试。", "name": "2-code",
         "steps": [LIST, ws("checkout", "c", operation_id="l10-checkout", service_id=UNIT),
                   {"tool": "write", "args": {"path": COPY + "/main.go", "content": MAIN_GO}},
                   {"tool": "write", "args": {"path": COPY + "/main_test.go", "content": TEST_GO}},
                   {"tool": "edit", "args": {"path": COPY + "/pogo-web.json", "edits": [{"oldText": '"health": "/health"', "newText": '"health": "/health",\n  "env": [{"name": "DB_PASSWORD", "secret": true}]'}]}},
                   ws("build", "b", operation_id="l10-build", project_root=COPY),
                   ws("test", "t", operation_id="l10-test", project_root=COPY)],
         "answer": "接口加好了，构建和测试都过了。"},
    ]
    if preview:
        out.append({"say": "先让我看看效果", "name": "3-preview",
                    "steps": [LIST, ws("checkout", "c", operation_id="l10-checkout-again", service_id=UNIT),
                              ws("preview", "p", operation_id="l10-preview", project_root=COPY)],
                    "answer": "预览起来了，可以先看看。"})
    out += [
        {"say": "上线吧", "card": "swap", "name": "4-propose",
         "steps": [LIST, ws("checkout", "c", operation_id="l10-checkout-propose", service_id=UNIT),
                   ws("propose", "p", operation_id="l10-propose", project_root=COPY, message="加了 /api/leaves 接口，声明了 DB_PASSWORD")],
         "answer": "新的一版换上了。"},
        {"say": "重启一下", "card": "ask:restart", "name": "5-restart", "always": True,
         "steps": [LIST, ws("restart", "r", operation_id="l10-restart", service_id=UNIT, message="你让我重启一下")],
         "answer": "重启好了。"},
        {"say": "回到上一版", "card": "ask:activate", "name": "6-activate",
         "steps": [LIST, ws("activate", "a", operation_id="l10-activate", service_id=UNIT, service_version=1, message="回到上一版")],
         "answer": "已经回到上一版。"},
        {"say": "加个环境变量 LOG_LEVEL=debug", "card": "ask:configure", "name": "7-configure",
         "steps": [LIST, ws("configure", "s", operation_id="l10-configure", service_id=UNIT, settings={"env": {"LOG_LEVEL": "debug"}, "resources": {"memory_mib": 1024}}, message="日志开到 debug，内存给到 1 GB")],
         "answer": "设置改好了。"},
        {"say": "数据库密码设置一下", "card": "ask:secret", "name": "8-secret", "fill": "l10-test-only-value",
         "steps": [LIST, ws("secret", "k", operation_id="l10-secret", service_id=UNIT, secret="DB_PASSWORD", message="连数据库要用")],
         "answer": "数据库密码已经填好了，我看不到它的值。"},
        {"say": SCHEDULED, "schedule": True, "name": "9-kept",
         "steps": [LIST, ws("restart", "r", operation_id="l10-kept-restart", service_id=UNIT, message="定时检查：接口没有响应，重启一下"),
                   ws("configure", "s", operation_id="l10-kept-configure", service_id=UNIT, settings={"env": {"LOG_LEVEL": "warn"}}, message="日志太多，调回 warn"),
                   ws("activate", "a", operation_id="l10-kept-activate", service_id=UNIT, service_version=2, message="新的那版接口更全，换回去")],
         "answer": "定时检查做完了：重启过了；改日志级别、换回新的那版要你定，已存成申请。"},
    ]
    return out


# What the scheduled run is told: nobody is there to answer a card in it.
SCHEDULED = "定时检查一下请假服务"


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--out", required=True, help="where the pictures and walk.json go")
    parser.add_argument("--no-preview", action="store_true", help="leave out step 3, for a platform without Agent previews")
    parser.add_argument("--keep", action="store_true", help="leave the Agent and its service behind")
    args = parser.parse_args()
    bench = benches.Bench()
    env = bench.stack
    address = urlsplit(env.origin)
    if not PREFIX.startswith("claude-") or address.hostname != "127.0.0.1" or address.port in (19770, 19771):
        parser.error("needs the walkthrough's isolated stack (walk.py up with ACCEPT_PREFIX=claude-…)")
    out = Path(args.out)
    out.mkdir(parents=True, exist_ok=True)
    client = pogo.Client(env, "bob", "l10-asks", ["web_service", "read", "write", "edit", "ls"], "帮用户做和维护常驻服务。")
    agent = client.new_agent("请假助手")
    talk = client.conversation(agent, "auto")
    plan = steps(not args.no_preview)
    for step in plan:
        bench.script(step["say"], step["steps"], None, step["answer"])
    # Step 9 runs as a scheduled task in this conversation: nobody can be asked in it.
    job = client.schedule_once(agent, talk.id, SCHEDULED)
    setup = {"origin": env.origin, "token": env.tokens["accounts"][client.account], "agent": agent, "session": talk.id, "job": job,
             "out": str(out), "steps": [{k: v for k, v in step.items() if k != "steps"} for step in plan]}
    try:
        done = subprocess.run(["node", str(HERE / "web-service-asks.cjs")], input=json.dumps(setup).encode())
        calls, words = talk.calls()
        record = {"setup": {k: v for k, v in setup.items() if k != "token"},
                  "calls": [{"turn": c.turn, "name": c.name, "args": c.args, "error": c.error, "result": c.result[:3000]} for c in calls],
                  "answers": words}
        (out / "walk.json").write_text(json.dumps(record, ensure_ascii=False, indent=1))
        return done.returncode
    finally:
        client.schedule_delete(job)
        if not args.keep:
            for unit in list(client.ask("GET", f"/api/web-units?agent={agent}").get("units") or []):
                client.remove_unit(unit["id"])
            client.remove_agent(agent)


if __name__ == "__main__":
    sys.exit(main())
