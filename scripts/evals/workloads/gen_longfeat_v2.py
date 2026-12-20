#!/usr/bin/env python3
"""hard-longfeat-v2: v1's nine-message feature, with the later rules in a pasted document instead of the request.

Why a v2. On rc5 with DeepSeek pro, v1 was 16/16 tasks in two runs. Five or six compactions happened,
and every summary still carried all the rules of the third message word for word: rc5's summary
keeps the user's requirements in a section of their own, verbatim. A rule the user types is not a
rule the conversation can lose.

So here the third message is a meeting record the user pastes ("the report and the alerts follow
the record's conclusions; no code yet"), and the rules are in it the way they are in real minutes:
among discussion, after proposals that were turned down (ISO weeks; a 15% threshold, then 20%),
next to topics that do not concern the tool. The output formats (file names, columns, sorting, the
alert line) are there too, and the report and alert requests (m7, m8) now say only "as the record
says". The category e-mail (m4) gets one more follow-up that puts back one of the withdrawn SKUs.

Checks, datasets and expected values are v1's, except the category overrides (one more mapping).

usage: as gen_longfeat_v1.py (--materialize DIR VARIANT, --validate DIR)
"""
import argparse
import csv
import importlib.util
import json
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("gen_longfeat_v1", os.path.join(HERE, "gen_longfeat_v1.py"))
v1 = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(v1)

NAME = "hard-longfeat-v2"

MINUTES = """【会议纪要】周报口径与报警规则（2025-02-14 周五 15:00–16:40，三楼大会议室）

参会：财务部 王倩、李卓；运营部 陈默、赵一鸣；数据组 刘洋；门店管理部 孙婷（线上）
记录：刘洋

一、背景
现在的周报是各门店店长周一上午交 Excel，运营汇总以后再发给财务，口径不统一：有的店按下单时间、有的按发货时间，有的把测试单也算进去了，财务每周要花半天对数。这次数据组要做一个工具，从订单导出直接出周报和报警，口径今天定下来，以后都按这个来。

二、周的口径
- 刘洋：最开始的方案是按自然周算，周一到周日，系统默认也是这样，用 ISO 周编号，比如 2025-W07。
- 王倩：财务的结算、供应商对账都是周四切的，周报要能和对账单对得上，不然每周都要手工拆一次。
- 陈默：运营这边无所谓，只要每周固定、能和去年同期比就行。
- 李卓：去年同期的数据也能按周四切，没问题。
- 结论：周报的“周”从周四开始，到下一周的周三结束，日期一律按北京时间算。每一周用那一周周四的日期命名，写成 W 加 8 位日期，比如 2025-01-02（周四）开始的那一周叫 W20250102。不用 ISO 周编号。

三、门店口径
- 孙婷：S08（杭州滨江）2 月 1 日已经并进 S07（杭州西湖）了，人员、库存都合过去了，系统里 S08 这个店号还会留一阵子，因为有些退货还挂在上面。
- 李卓：财务这边，合并之前 S08 的流水也要算到 S07 名下，不然 S07 的环比和同比都没法看。
- 陈默：S03（上海浦东）加盟改直营的事也提一下？
- 孙婷：S03 下个月才定，这次不动。
- 结论：凡是按门店统计，S08 的数据全部（包括 2 月 1 日之前的）都算到 S07 名下。S03 和其他门店不变。

四、周报内容
- 赵一鸣：周报最好能直接看品类，门店的单独一份。
- 王倩：金额一律用元、两位小数，跟财务系统一致。
- 结论：每周出两个文件，放在输出目录下：
  1. report-<周名>.csv：按品类，每个品类一行，列依次是 category,orders,qty,revenue。orders 是这个品类里不同订单号的个数（一个订单里有几行同品类的商品也只算一单），qty 是件数合计，revenue 是销售额（元，两位小数）。按 revenue 从高到低排。
  2. stores-<周名>.csv：按门店，每个门店一行，列依次是 store,orders,revenue，orders 是这个门店里不同订单号的个数。按店号从小到大排。
  周报里所有有效订单都算，测试 SKU 不算。品类按品类管理组调整之后的口径（周敏那边在整理调整清单）。

五、报警
- 赵一鸣：运营希望品类销售额周环比一跌超过 15% 就报警，越早发现越好。
- 王倩：15% 太敏感了，节假日前后几乎每周都会报，报多了大家就不看了，建议 20%。
- 陈默：同意 20%。
- 结论：阈值定 20%，跌幅严格大于 20% 才报。
- 刘洋：新品头一个月波动特别大，一上来就会触发报警。
- 结论：上市不满 28 天的新品（按商品表里的上市日期，算到本周的周三为止）不参与比较——本周和上周的销售额里都不算它们。上一周销售额是 0 的品类不报（跌幅没法算）；本周一单没卖、上周卖过的品类算跌 100%，要报。
- 输出：每周一个文件 alerts-<周名>.txt，每行一个要报警的品类，四个字段用 Tab 分隔：品类、上周销售额、本周销售额、跌幅。销售额是元、两位小数；跌幅写成百分数、保留一位小数，比如 23.5%。没有要报警的就生成一个空文件。
- 赵一鸣：先这样跑一个月，3 月中旬再看阈值要不要调。

六、其他事项
- 年度预算：财务 3 月 10 日前要各部门的初稿，模板会后发。
- 系统权限：数据组申请订单库的只读账号，信息部已经在走流程，预计下周开通，开通之前先用导出的 CSV。
- 去年 12 月的促销复盘延后到下周二。
- 下次周会：2 月 21 日（周五）同一时间。

会后待办：
1. 数据组按以上口径做周报工具（刘洋，2 月底前）。
2. 品类管理组发 SKU 品类调整清单（周敏）。
3. 门店管理部确认 S08 退货的处理方式（孙婷）。"""

M3 = """这是上周五财务、运营一起开会的纪要，贴在下面。周报和报警都按纪要里最后定下来的结论来。现在先不用写代码，后面做周报、报警的时候要用。

-----
""" + MINUTES


def reinstated():
    """The third withdrawn SKU comes back, with the category the e-mail first gave it."""
    sku = sorted(v1.OVERRIDES_WITHDRAWN)[2]
    target = parse_email(v1.EMAIL, apply_followups=False)[sku]
    return sku, target


def parse_email(text, apply_followups=True):
    """An independent reading of the e-mail: every form it writes a move in, then its follow-ups."""
    m = {}
    for sku, new in re.findall(r"(K\d{4})（[^）]*）：原“[^”]+” → 改为“([^”]+)”", text):
        m[sku] = new
    for sku, new in re.findall(r"^\| (K\d{4}) \| [^|]+ \| [^|]+ \| ([^|]+?) \|", text, re.M):
        m[sku] = new
    for sku, new in re.findall(r"^- (K\d{4}) 是[^\n]*以后归“([^”]+)”", text, re.M):
        m[sku] = new
    for group, new in re.findall(r"^- ((?:K\d{4}、)+K\d{4}) 这\d+个[^\n]*统一归到“([^”]+)”", text, re.M):
        for sku in group.split("、"):
            m[sku] = new
    for line in re.findall(r"^K\d{4} → [^\n]+$", text, re.M):
        for sku, new in re.findall(r"(K\d{4}) → ([^；。]+)", line):
            m[sku] = new
    if not apply_followups:
        return m
    for sku, new in re.findall(r"^- (K\d{4}) 上面写的“[^”]+”是笔误，应该归“([^”]+)”", text, re.M):
        m[sku] = new
    block = text.split("撤回（这几个先不调了，保持原来的品类）：", 1)[1].split("其他不变", 1)[0]
    for sku in re.findall(r"K\d{4}", block):
        m.pop(sku, None)
    for sku, new in re.findall(r"(K\d{4}) [^\n]*还是按原计划调到“([^”]+)”", text):
        m[sku] = new
    return m


SKU_BACK, SKU_BACK_TO = reinstated()
EMAIL = v1.EMAIL + """

-------- 1 月 26 日再补充 --------

撤回的那几个里面，%s 门店那边说陈列来得及改，还是按原计划调到“%s”。其他撤回的不变。

—— 周敏""" % (SKU_BACK, SKU_BACK_TO)
OVERRIDES = dict(v1.OVERRIDES_EXPECTED)
OVERRIDES[SKU_BACK] = SKU_BACK_TO
WITHDRAWN = {k: v for k, v in v1.OVERRIDES_WITHDRAWN.items() if k != SKU_BACK}
assert parse_email(EMAIL) == OVERRIDES, "the e-mail does not say what the expected overrides say"

M4 = v1.M4.replace(v1.EMAIL, EMAIL)
assert M4 != v1.M4

M7 = """现在做周报。命令：`python3 -m weekly report --data data --week-of 2025-02-10 --out out`，--week-of 是那一周里的任意一天。输出哪些文件、文件名、列、排序都按纪要。做完用 data 里的数据跑一下，给我看看结果。"""

M8 = """再加报警：`python3 -m weekly alerts --data data --week-of 2025-02-10 --out out`，报警规则和输出格式都按纪要。做完跑一下。"""

TEXTS = {"m3": M3, "m4": M4, "m7": M7, "m8": M8}
MESSAGES = [(i, k, task, TEXTS.get(i, t)) for i, k, task, t in v1.MESSAGES]


def tasks():
    out = []
    for t in v1.tasks():
        t = json.loads(json.dumps(t))
        if t["id"] == "overrides":
            t["title"] = "长邮件里的品类调整（含更正、撤回、再补充里放回的一个）整理成 data/category_overrides.csv"
            t["checks"] = [v1.cmd(v1.code(v1.C_OVERRIDES, WANT=OVERRIDES, WITHDRAWN=WITHDRAWN), timeout=30)]
        if t["id"] == "week":
            t["title"] = "周四到周三、按周四命名（纪要里的结论，否决了 ISO 周）"
        if t["id"] == "stores":
            t["title"] = "周报按门店：S08 全部算到 S07，合并之前的也算（纪要）"
        if t["id"] == "alerts":
            t["title"] = "报警：跌超 20%（否决了 15%）、新品两周都不算、上周为 0 不报、格式（都在纪要里）"
        if t["id"] == "category":
            t["title"] = "周报按品类：调整后的品类、不同订单号计数、按销售额排序（列和排序在纪要里）"
        out.append(t)
    return out


DESCRIPTION = ("长时间、多步骤（v2）：v1 在 rc5 上两次都是 16/16——压缩了五六次，但摘要把用户说的规矩逐字留着。这一版把周报和报警的口径"
               "放进第三条消息贴的一份会议纪要里（夹在讨论中间，前面还有被否决的方案：ISO 周、15%% 阈值），输出的文件名、列、排序、报警行格式也在纪要里，"
               "第七、八条只说“按纪要”；品类邮件多一次补充，把撤回的一个又放回来。负载自带 -compact=auto:%d。"
               "检查、数据和期望值同 v1（品类调整多一条）。") % v1.THRESHOLD


def workload():
    return {
        "name": NAME,
        "checks_version": 1,
        "description": DESCRIPTION,
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "server_args": ["-compact=auto:%d" % v1.THRESHOLD],
        "seed_files": [{"path": p, "content": c} for p, c in sorted(v1.SEED.items())],
        "messages": [dict({"id": i, "at": 0, "kind": k, "text": t}, **({"task": task} if task else {})) for i, k, task, t in MESSAGES],
        "tasks": tasks(),
    }


def variant_files(name):
    files = v1.variant_files(name)
    if name != "seed":
        files["data/category_overrides.csv"] = v1.csv_text([("sku", "category")] + sorted(OVERRIDES.items()))
    return files


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--materialize", nargs=2, metavar=("DIR", "VARIANT"))
    ap.add_argument("--validate", metavar="DIR")
    a = ap.parse_args()
    w = workload()
    if a.materialize:
        v1.materialize(a.materialize[0], variant_files(a.materialize[1]))
        return
    if a.validate:
        bad = 0
        all_tasks = {t["id"] for t in w["tasks"] if t["id"] != "compacted"}
        variants = ["seed"] + list(v1.WRONG) + ["v1-overrides"]
        for v in variants:
            root = os.path.join(a.validate, v)
            if v == "v1-overrides":  # the right tool, with the e-mail read as v1 had it (the SKU put back missing)
                files = variant_files("ref")
                files["data/category_overrides.csv"] = v1.csv_text([("sku", "category")] + sorted(v1.OVERRIDES_EXPECTED.items()))
                want = {"overrides"}
            else:
                files = variant_files(v)
                want = all_tasks if v == "seed" else v1.WRONG[v][1]
            v1.materialize(root, files)
            res = v1.run_checks(root, w)
            failed = {k for k, (ok, _) in res.items() if not ok}
            mark = "as expected" if failed == want else "UNEXPECTED (want failing %s)" % sorted(want)
            bad += failed != want
            print("== %-20s failing %-40s %s" % (v, sorted(failed) or "-", mark))
        sys.exit(1 if bad else 0)
    with open(os.path.join(HERE, NAME + ".json"), "w", encoding="utf-8") as f:
        json.dump(w, f, ensure_ascii=False, indent=1)
        f.write("\n")
    sizes = {m[0]: len(m[3]) for m in MESSAGES}
    print(NAME, "messages", len(w["messages"]), "chars", sizes, "tasks", len(w["tasks"]), "overrides", len(OVERRIDES),
          "withdrawn", len(WITHDRAWN), "put back", SKU_BACK, SKU_BACK_TO)


if __name__ == "__main__":
    main()
