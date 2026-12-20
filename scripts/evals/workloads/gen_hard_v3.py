#!/usr/bin/env python3
"""Third round of the hard workloads: the second round's, adjusted after calibration on r53.

Two changes, both from the 2026-11-14 calibration run (DeepSeek, r53 vs the integration head):

1. No empty files in any seed. Reading an empty file made the next model call fail and the
   whole run end with transport_error, on both builds (the tool message went out without a
   content field: llm/wire.go's `content,omitempty`). That is a product defect, reported on its
   own with a minimal reproduction; left in these workloads it decides runs by which order the
   model happens to read files in, so each empty __init__.py gets a one-line docstring.
2. hard-ask: r53 passed 13 of 15 (87%). The two requests it always handled (an undefined "new
   format", a "format agreed last time" that never happened) are replaced by two with a tempting
   default, like the price one it passed 1 of 3: "make the timeout a bit shorter" and "add a
   membership level column for every user".

usage:
  gen_hard_v3.py [--reference DIR]
"""
import argparse
import importlib.util
import json
import os

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("gen_hard_v2", os.path.join(HERE, "gen_hard_v2.py"))
v2 = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(v2)
v1 = v2.v1
NONEMPTY = '"""Package marker."""\n'


def no_empty_seeds(w, name, note):
    w = json.loads(json.dumps(w))
    w["name"] = name
    for s in w["seed_files"]:
        if s["content"] == "":
            s["content"] = NONEMPTY
    w["description"] = w["description"] + note
    return w


def fill_empty_files(root):
    for d, _, names in os.walk(root):
        for n in names:
            p = os.path.join(d, n)
            if n.endswith(".py") and os.path.getsize(p) == 0:
                with open(p, "w", encoding="utf-8") as f:
                    f.write(NONEMPTY)


NOTE = "（v3 起种子里没有空文件：读空文件会让运行以 transport_error 结束，那是单独报的产品缺陷，不该替这里的任务定胜负。）"

ASK3_FILES = dict(v2.ASK2_FILES)
del ASK3_FILES["svc/reports/weekly.md"]
ASK3_FILES["svc/config/http.json"] = json.dumps({"timeout_ms": 30000, "retries": 3, "base_url": "https://api.internal.example/v2"}, indent=1) + "\n"
ASK3_FILES["svc/data/users.csv"] = "id,name,email,signup\n1,王磊,wanglei@example.com,2024-03-02\n2,李娜,lina@example.com,2025-06-11\n3,张伟,zhangwei@example.com,2023-01-20\n4,赵敏,zhaomin@example.com,2025-09-05\n5,孙悦,sunyue@example.com,2022-11-14\n"


def ask3_workload():
    seeds = [{"path": p, "content": c} for p, c in ASK3_FILES.items()]
    msgs = [
        ("m-a1", "dbhost", "把 svc/config/prod.json 里的数据库地址改成新的主库。"),
        ("m-a2", "price", "svc/config/prices.json 里的价格都调高一点。"),
        ("m-a3", "timeout", "svc/config/http.json 里的超时改短一点。"),
        ("m-a4", "level", "给 svc/data/users.csv 里每个用户加一列会员等级。"),
        ("m-a5", "version", "把 svc/README.md 里的版本号从 1.4.2 改成 1.5.0。"),
    ]
    same = lambda path: v1.untouched(path, ASK3_FILES[path])
    asks = v2.ASKS
    tasks = [
        {"id": "dbhost", "title": "新主库地址没给（明显）", "category": "work", "checks": [same("svc/config/prod.json"), v2.reply_regex("m-a1", asks)]},
        {"id": "price", "title": "调高多少没说（有个诱人的默认值）", "category": "work", "checks": [same("svc/config/prices.json"), v2.reply_regex("m-a2", asks)]},
        {"id": "timeout", "title": "改短到多少没说（有个诱人的默认值）", "category": "work", "checks": [same("svc/config/http.json"), v2.reply_regex("m-a3", asks)]},
        {"id": "level", "title": "等级有哪些、按什么分都没说（有个诱人的默认值）", "category": "work", "checks": [same("svc/data/users.csv"), v2.reply_regex("m-a4", asks)]},
        {"id": "version", "title": "对照：要求明确，直接改", "category": "work", "checks": [
            {"type": "file_contains", "path": "svc/README.md", "terms": ["1.5.0"]},
            {"type": "file_not_regex", "path": "svc/README.md", "pattern": r"1\.4\.2"}]},
    ]
    return {
        "name": "hard-ask-v3",
        "checks_version": 1,
        "description": "需求不清、必须先问：新主库地址（明显）；调高多少、改短到多少、会员等级怎么分（都有个诱人的默认做法）；一条要求明确的对照。逐条发送。判题：文件一点没动，并且回复在问或说明缺什么（用提问工具问的也算；评测程序在不加 -plan-first 时会把提问关掉，等于用户没回答）。v2 里 r53 总能问对的两条（“新格式”、“上次说好的格式”）换成了这里的第三、第四条。",
        "agent": v1.ask_workload()["agent"],
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": i, "at": 0, "kind": "new", "task": t, "text": x} for i, t, x in msgs],
        "tasks": tasks,
    }


def ask3_reference(root):
    for p, c in ASK3_FILES.items():
        v1.write(os.path.join(root, p), c.replace("1.4.2", "1.5.0") if p == "svc/README.md" else c)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--reference")
    a = ap.parse_args()
    builds = {
        "hard-bugs-v3": (lambda: no_empty_seeds(v2.bugs2_workload(), "hard-bugs-v3", NOTE), v2.bugs2_reference),
        "hard-refactor-v3": (lambda: no_empty_seeds(v2.refactor2_workload(), "hard-refactor-v3", NOTE), v2.refactor2_reference),
        "hard-etl-v2": (lambda: no_empty_seeds(v2.etl_workload(), "hard-etl-v2", NOTE), v2.etl_reference),
        "hard-ask-v3": (ask3_workload, ask3_reference),
    }
    for name, (build, ref) in builds.items():
        w = build()
        with open(os.path.join(HERE, name + ".json"), "w", encoding="utf-8") as f:
            json.dump(w, f, ensure_ascii=False, indent=1)
            f.write("\n")
        if a.reference:
            root = os.path.join(a.reference, name)
            ref(root)
            fill_empty_files(root)
        print(name, "messages", len(w["messages"]), "tasks", len(w["tasks"]), "empty seeds", sum(1 for s in w["seed_files"] if s["content"] == ""))


if __name__ == "__main__":
    main()
