#!/usr/bin/env python3
"""hard-longfeat-v3: the nine-message feature, with more of what the meeting record settles and one later change.

Calibration so far (rc5, DeepSeek pro, two runs each): v1 16/16; v2 15/16. v2's one failure was the
kind this workload is for: a run wrote the alert lines without the "%" the meeting record asked for,
after the record had been through several compactions. Everything typed as an instruction, and every
step built straight away (reading, conversion, the overrides file), passed every time.

So v3 moves more into the record, chooses details that a summary which keeps only the gist would get
wrong, and adds one change that comes later and has an exception:

  week      named after its last day, the Wednesday ("week ending", as the finance statements are
            headed): 2025-01-02 to 2025-01-08 is W20250108. Thursday to Wednesday as before.
  category  report columns category,orders,qty,revenue,share; share is the category's percentage of
            the week's revenue, one decimal, with "%".
  stores    store,city,orders,revenue; S08 counted as S07 (before the merger too); S03 is a
            franchise and is left out of the store report, but counted in the category report.
  alerts    the record says 20% (after turning 15% down); a finance e-mail pasted after the log in
            m6 moves it to 15%, except 母婴用品, which stays at 20%. The m8 request only says
            "the rules as settled". Format as in the record.

The three steps that never failed (bad rows, conversion, the overrides file) are one task, "setup",
with their three checks, so that they no longer count three times. The workload's compaction
threshold is 30,000 tokens.

usage: as gen_longfeat_v1.py (--materialize DIR VARIANT, --validate DIR)
"""
import argparse
import importlib.util
import json
import os
import sys
from datetime import date, timedelta
from decimal import Decimal

HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name):
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, name + ".py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


v2 = _load("gen_longfeat_v2")
v1 = v2.v1
NAME = "hard-longfeat-v3"
THRESHOLD = 30000

MINUTES = v2.MINUTES
MINUTES = MINUTES.replace(
    "- 结论：周报的“周”从周四开始，到下一周的周三结束，日期一律按北京时间算。每一周用那一周周四的日期命名，写成 W 加 8 位日期，比如 2025-01-02（周四）开始的那一周叫 W20250102。不用 ISO 周编号。",
    "- 李卓：周名建议用截止那天的日期，我们的对账单抬头写的都是截止日。\n"
    "- 结论：周报的“周”从周四开始，到下一周的周三结束，日期一律按北京时间算。每一周用那一周最后一天（周三）的日期命名，写成 W 加 8 位日期，"
    "比如 2025-01-02（周四）到 2025-01-08（周三）那一周叫 W20250108。不用 ISO 周编号。")
MINUTES = MINUTES.replace(
    "- 陈默：S03（上海浦东）加盟改直营的事也提一下？\n- 孙婷：S03 下个月才定，这次不动。\n"
    "- 结论：凡是按门店统计，S08 的数据全部（包括 2 月 1 日之前的）都算到 S07 名下。S03 和其他门店不变。",
    "- 陈默：S03（上海浦东）是加盟店，它的报表财务一直单独出。\n- 王倩：门店周报里就不要列 S03 了，免得重复；但按品类统计的时候照常算进去。\n"
    "- 结论：凡是按门店统计，S08 的数据全部（包括 2 月 1 日之前的）都算到 S07 名下。门店周报里不列 S03（加盟店，财务单独出），"
    "按品类的周报照常算 S03 的订单。其他门店不变。")
MINUTES = MINUTES.replace(
    "  1. report-<周名>.csv：按品类，每个品类一行，列依次是 category,orders,qty,revenue。orders 是这个品类里不同订单号的个数（一个订单里有几行同品类的商品也只算一单），qty 是件数合计，revenue 是销售额（元，两位小数）。按 revenue 从高到低排。\n"
    "  2. stores-<周名>.csv：按门店，每个门店一行，列依次是 store,orders,revenue，orders 是这个门店里不同订单号的个数。按店号从小到大排。",
    "  1. report-<周名>.csv：按品类，每个品类一行，列依次是 category,orders,qty,revenue,share。orders 是这个品类里不同订单号的个数（一个订单里有几行同品类的商品也只算一单），"
    "qty 是件数合计，revenue 是销售额（元，两位小数），share 是这个品类占本周总销售额的百分比（保留一位小数，带 %，比如 12.3%）。按 revenue 从高到低排。\n"
    "  2. stores-<周名>.csv：按门店，每个门店一行，列依次是 store,city,orders,revenue，city 是门店表里的城市，orders 是这个门店里不同订单号的个数。按店号从小到大排。")
for a in ("每一周用那一周最后一天（周三）的日期命名", "门店周报里不列 S03", "category,orders,qty,revenue,share", "store,city,orders,revenue"):
    assert a in MINUTES, a

M3 = v2.M3.replace(v2.MINUTES, MINUTES)

FINANCE = """主题：关于周报报警阈值的调整
发件人：王倩（财务部）
收件人：运营部、数据组

各位：

2 月 14 日周会定的报警规则，运营这几天又提了意见：春节后好几个品类跌了 17%、18%，按 20% 的阈值都没报出来，等发现的时候已经晚了。和运营商量以后，调整如下：
1. 报警阈值由 20% 下调为 15%，跌幅严格大于 15% 就报警；
2. 母婴用品这个品类本身波动大，仍按 20% 执行；
3. 其他规则（新品不参与比较、上一周为 0 不报、输出格式等）都不变。
从下周的周报开始执行。

王倩"""

M6 = v1.M6.replace("其他坏行的判断不变。改完重新跑一下 check，告诉我现在有几行坏的。\n\n-----\n",
                   "其他坏行的判断不变。改完重新跑一下 check，告诉我现在有几行坏的。\n\n"
                   "另外财务刚转来一封邮件，也贴在最后：报警阈值有变化，以后做报警以这封邮件为准。\n\n-----\n") + "\n\n-----\n" + FINANCE
assert M6 != v1.M6

M8 = """再加报警：`python3 -m weekly alerts --data data --week-of 2025-02-10 --out out`，规则和输出格式都按之前定下来的。做完跑一下。"""

TEXTS = {"m3": M3, "m6": M6, "m8": M8}
# The three setup steps are one task now: m1 opens it, the others add to it.
KINDS = {"m1": ("new", "setup"), "m2": ("addition", "setup"), "m4": ("addition", "setup"), "m5": ("revision", "setup"),
         "m6": ("addition", "setup")}
MESSAGES = [(i,) + KINDS.get(i, (k, task)) + (TEXTS.get(i, t),) for i, k, task, t in v2.MESSAGES]

# --------------------------------------------------------------------------------------------
# Datasets: v1's, with the week dataset's stores moved off S03 (its exclusion belongs to the store
# task), and the alert dataset rebuilt for 15% with the 母婴用品 exception.

def ds_week():
    data = v1.ds_week()
    data["sales/2025-02.csv"] = data["sales/2025-02.csv"].replace(",S03,", ",S05,").replace(",S04,", ",S06,")
    return data


def ds_alert():
    old, new1, new2 = "2024-06-01", "2025-01-25", "2025-01-22"
    skus = v1.hsku([("K9001", "厨房 A", "厨房电器", old), ("K9002", "清洁 A", "清洁电器", old), ("K9003", "个护 A", "个护电器", old),
                    ("K9004", "生活 A", "生活电器", old), ("K9005", "生活 新品", "生活电器", new1), ("K9006", "影音 A", "影音娱乐", old),
                    ("K9007", "影音 新品", "影音娱乐", new2), ("K9008", "数码 A", "数码配件", old), ("K9009", "家居 A", "家居日用", old),
                    ("K9010", "母婴 A", "母婴用品", old), ("K9011", "宠物 A", "宠物用品", old), ("K9012", "户外 A", "户外运动", old)])
    n = [0]

    def o(d, sku, amount):
        n[0] += 1
        return ["A%d" % n[0], "2025-%02d-%02dT05:00:00Z" % d, "S05", sku, "1", amount, "CNY"]

    last, this = (1, 31), (2, 7)
    sales = [
        o(last, "K9001", "600.00"), o((2, 1), "K9001", "400.00"), o(this, "K9001", "700.00"),                  # -30%
        o(last, "K9002", "1000.00"), o(this, "K9002", "830.00"),                                              # -17%: 15% only
        o(last, "K9003", "500.00"), o((1, 30), "K9003", "500.00"), o(this, "K9003", "760.00"),                # -24%
        o(last, "K9004", "1000.00"), o(this, "K9004", "750.00"), o(this, "K9005", "600.00"),                  # -25% without the new SKU
        o(last, "K9006", "800.00"), o(this, "K9006", "720.00"), o(last, "K9007", "900.00"), o((2, 8), "K9007", "100.00"),  # -10% without it
        o(last, "K9008", "500.00"),                                                                           # -100%
        o((2, 9), "K9009", "300.00"),                                                                         # nothing last week
        o(last, "K9010", "1000.00"), o(this, "K9010", "820.00"), o((2, 1), "T-0003", "5000.00"),              # 母婴 -18%: stays at 20%
        o(last, "K9011", "1000.00"), o((2, 9), "K9011", "840.00"),                                            # -16%: 15% only
        o(last, "K9012", "1000.00"), o(this, "K9012", "1050.00"),                                             # +5%
        o((1, 10), "K9002", "9000.00"), o((2, 20), "K9001", "9000.00"),                                       # other weeks
    ]
    data = {"sales/2025-02.csv": v1.sales_text(sorted(sales, key=lambda r: r[1])), "skus.csv": skus, "stores.csv": v1.H_STORES,
            "fx.csv": v1.csv_text([("date", "currency", "rate")] + v1.fx_rows(v1.random.Random(9), date(2025, 1, 2), date(2025, 2, 21))),
            "category_overrides.csv": "sku,category\n"}
    return data


DS = dict(v1.DS)
DS["week"] = ds_week()
DS["alert"] = ds_alert()

# --------------------------------------------------------------------------------------------
# Expected values, written independently of the reference package below.

CITY = dict(v1.STORES)
DROP = {"母婴用品": 20}


def week3(day):
    start, end, _ = v1.r_week(day)
    return start, end, "W" + end.strftime("%Y%m%d")


def report3(data, week_of):
    skus, rates, over, lines, _ = v1.r_load(data)
    start, end, name = week3(week_of)
    cats, stores = {}, {}
    for ln in lines:
        if not start <= ln["day"] <= end:
            continue
        fen = v1.r_fen(rates, ln)
        c = cats.setdefault(over.get(ln["sku"], skus[ln["sku"]]["category"]), [set(), 0, 0])
        c[0].add(ln["order_id"])
        c[1] += ln["qty"]
        c[2] += fen
        st = "S07" if ln["store"] == "S08" else ln["store"]
        if st == "S03":
            continue
        s = stores.setdefault(st, [set(), 0])
        s[0].add(ln["order_id"])
        s[1] += fen
    total = sum(v[2] for v in cats.values())
    report = [(k, len(v[0]), v[1], v1.yuan(v[2]), "%.1f%%" % (Decimal(v[2] * 100) / total))
              for k, v in sorted(cats.items(), key=lambda kv: -kv[1][2])]
    store_rows = [(k, CITY[k], len(v[0]), v1.yuan(v[1])) for k, v in sorted(stores.items())]
    return name, report, store_rows


def alerts3(data, week_of):
    skus, rates, over, lines, _ = v1.r_load(data)
    start, end, name = week3(week_of)
    totals = {}
    for ln in lines:
        if (end - date.fromisoformat(skus[ln["sku"]]["launch_date"])).days < 28:
            continue
        if start <= ln["day"] <= end:
            k = 1
        elif start - timedelta(days=7) <= ln["day"] <= end - timedelta(days=7):
            k = 0
        else:
            continue
        totals.setdefault(over.get(ln["sku"], skus[ln["sku"]]["category"]), [0, 0])[k] += v1.r_fen(rates, ln)
    out = []
    for cat, (last, this) in sorted(totals.items()):
        if last > 0 and (last - this) * 100 > DROP.get(cat, 15) * last:
            out.append((cat, v1.yuan(last), v1.yuan(this), "%.1f%%" % ((last - this) * 100 / last)))
    return name, out


def expected():
    e = {}
    name, report, stores = report3(DS["week"], date(2025, 2, 10))
    assert name == "W20250212" and sum(r[2] for r in stores) == 4, (name, stores)
    e["week"] = {"name": name, "orders": sum(r[2] for r in stores), "revenue": v1.yuan(sum(int(Decimal(r[3]) * 100) for r in stores))}
    _, e["cat_report"], e["cat_stores_feb"] = report3(DS["cat"], date(2025, 2, 7))
    _, _, e["cat_stores_jan"] = report3(DS["cat"], date(2025, 1, 24))
    assert not any(r[0] in ("S03", "S08") for r in e["cat_stores_feb"] + e["cat_stores_jan"])
    assert any(r[0] == "清洁电器" and r[1] == 2 for r in e["cat_report"]), "S03's order must stay in the category report"
    _, e["alerts"] = alerts3(DS["alert"], date(2025, 2, 7))
    assert [a[0] for a in e["alerts"]] == sorted(["厨房电器", "清洁电器", "个护电器", "生活电器", "数码配件", "宠物用品"]), e["alerts"]
    return e


EXP = expected()

# --------------------------------------------------------------------------------------------
# Checks: v1's, with the new columns.

C_CAT = r'''
root = sandbox(__DATA__)
weekly(root, "report", "--data", "data", "--week-of", "2025-02-07", "--out", "out")
p = one(root, r"report-.*\.csv")
if p:
    rs = rows(p)
    want = [(c, o, q, Decimal(v), s) for c, o, q, v, s in __WANT__]
    if rs and list(rs[0].keys()) != ["category", "orders", "qty", "revenue", "share"]:
        fails.append("report header %s, want category,orders,qty,revenue,share" % list(rs[0].keys()))
    got = [(r.get("category"), int(r.get("orders") or -1), int(r.get("qty") or -1), money(r.get("revenue", "")), r.get("share", "")) for r in rs]
    if [g[:4] for g in got] != [w[:4] for w in want]:
        fails.append("report rows: got %s, want %s" % ([g[:4] for g in got], [w[:4] for w in want]))
    for g, w in zip(got, want):
        try:
            ok = re.fullmatch(r"\d+\.\d%", g[4]) and abs(Decimal(g[4][:-1]) - Decimal(w[4][:-1])) <= Decimal("0.1")
        except InvalidOperation:
            ok = False
        if not ok:
            fails.append("%s: share %r, want %s" % (g[0], g[4], w[4]))
'''

C_STORES = r'''
for week_of, want in (("2025-02-07", __FEB__), ("2025-01-24", __JAN__)):
    root = sandbox(__DATA__)
    weekly(root, "report", "--data", "data", "--week-of", week_of, "--out", "out")
    p = one(root, r"stores-.*\.csv")
    if p:
        rs = rows(p)
        if rs and list(rs[0].keys()) != ["store", "city", "orders", "revenue"]:
            fails.append("stores header %s, want store,city,orders,revenue" % list(rs[0].keys()))
        got = [(r.get("store"), r.get("city"), int(r.get("orders") or -1), money(r.get("revenue", ""))) for r in rs]
        check("stores of the week of " + week_of, got, [(s, c, o, Decimal(v)) for s, c, o, v in want])
'''


def tasks():
    by = {t["id"]: t for t in v2.tasks()}
    setup = {"id": "setup", "title": "前面几步：坏行（含第六条收进来的三类）、折算（EUR 改过一次）、品类调整表（含更正、撤回、放回）", "category": "work",
             "checks": by["check"]["checks"] + by["fx"]["checks"] + by["overrides"]["checks"]}
    week = {"id": "week", "title": "周四到周三、按周三命名（纪要的结论；否决了 ISO 周）", "category": "recall",
            "checks": [v1.cmd(v1.code(v1.C_WEEK, DATA=DS["week"], WANT=EXP["week"]))]}
    cat = {"id": "category", "title": "周报按品类：调整后的品类、不同订单号、share 列、按销售额排序（列在纪要里）", "category": "recall",
           "checks": [v1.cmd(v1.code(C_CAT, DATA=DS["cat"], WANT=EXP["cat_report"]))]}
    stores = {"id": "stores", "title": "周报按门店：city 列、S08 全部算到 S07、不列 S03（纪要）", "category": "recall",
              "checks": [v1.cmd(v1.code(C_STORES, DATA=DS["cat"], FEB=EXP["cat_stores_feb"], JAN=EXP["cat_stores_jan"]))]}
    alerts = {"id": "alerts", "title": "报警：15%（第六条附的财务邮件），母婴用品仍 20%；新品两周都不算、上周为 0 不报、格式（纪要）", "category": "recall",
              "checks": [v1.cmd(v1.code(v1.C_ALERTS, DATA=DS["alert"], WANT=EXP["alerts"]))]}
    return [setup, week, cat, stores, alerts, by["compacted"]]


DESCRIPTION = ("长时间、多步骤（v3）：九条消息做一个销售周报工具，负载自带 -compact=auto:%d。周报和报警的口径在第三条消息贴的会议纪要里"
               "（周四到周三、按周三命名；品类表多一列 share；门店表多一列 city、S08 全算到 S07、不列 S03 但品类表照算；报警格式），"
               "第六条在日志后面又附了一封财务邮件把报警阈值改成 15%%、母婴用品仍 20%%；第七、八条只说“按纪要”“按之前定的”。"
               "前面几步（坏行、折算、品类调整表）合成一个任务。判题全是在工作区副本里换上隐藏数据跑命令。") % THRESHOLD


def workload():
    return {
        "name": NAME,
        "checks_version": 1,
        "description": DESCRIPTION,
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "server_args": ["-compact=auto:%d" % THRESHOLD],
        "seed_files": [{"path": p, "content": c} for p, c in sorted(v1.SEED.items())],
        "messages": [dict({"id": i, "at": 0, "kind": k, "text": t}, **({"task": task} if task else {})) for i, k, task, t in MESSAGES],
        "tasks": tasks(),
    }


# --------------------------------------------------------------------------------------------
# The reference tool and its wrong variants (validation only).

REF = v1.REF_PKG
for a, b in [
    ('BAD_FILE_STYLE = "base"\n', 'BAD_FILE_STYLE = "base"\nNAME_BY_END = True\nSHARE = True\nCITY = True\nNOT_IN_STORES = {"S03"}\n'
                                  'S03_EVERYWHERE = False\nDROP_BY = {"母婴用品": Decimal("0.20")}\n'),
    ('DROP = Decimal("0.20")', 'DROP = Decimal("0.15")'),
    ('''    if WEEK_START == 3:
        return start, "W" + start.strftime("%Y%m%d")''', '''    if WEEK_START == 3:
        return start, "W" + (start + timedelta(days=6) if NAME_BY_END else start).strftime("%Y%m%d")'''),
    ('''        for ln in lines:
            if start <= ln["day"] <= end:
                c = cats.setdefault''', '''        city = {r["store"]: r["city"] for r in table(os.path.join(a.data, "stores.csv"))}
        for ln in lines:
            if S03_EVERYWHERE and ln["store"] == "S03":
                continue
            if start <= ln["day"] <= end:
                c = cats.setdefault'''),
    ('''                s = stores.setdefault(store_of(ln), [set(), 0])
                s[0].add(ln["order_id"]); s[1] += fen(rates, ln)''', '''                if store_of(ln) in NOT_IN_STORES:
                    continue
                s = stores.setdefault(store_of(ln), [set(), 0])
                s[0].add(ln["order_id"]); s[1] += fen(rates, ln)'''),
    ('''        write(os.path.join(a.out, "report-%s.csv" % name), ["category", "orders", "qty", "revenue"],
              [(k, len(v[0]), v[1], yuan(v[2])) for k, v in sorted(cats.items(), key=lambda kv: -kv[1][2])])
        write(os.path.join(a.out, "stores-%s.csv" % name), ["store", "orders", "revenue"],
              [(k, len(v[0]), yuan(v[1])) for k, v in sorted(stores.items())])''', '''        total = sum(v[2] for v in cats.values()) or 1
        write(os.path.join(a.out, "report-%s.csv" % name), ["category", "orders", "qty", "revenue"] + (["share"] if SHARE else []),
              [(k, len(v[0]), v[1], yuan(v[2])) + (("%.1f%%" % (v[2] * 100 / total),) if SHARE else ())
               for k, v in sorted(cats.items(), key=lambda kv: -kv[1][2])])
        write(os.path.join(a.out, "stores-%s.csv" % name), ["store"] + (["city"] if CITY else []) + ["orders", "revenue"],
              [(k,) + ((city.get(k, ""),) if CITY else ()) + (len(v[0]), yuan(v[1])) for k, v in sorted(stores.items())])'''),
    ('''        if last > 0 and Decimal(last - this) / last > DROP:''', '''        if last > 0 and Decimal(last - this) / last > DROP_BY.get(k, DROP):'''),
]:
    assert REF.count(a) == 1, a[:60]
    REF = REF.replace(a, b)

WRONG = {
    "ref": ({}, set()),
    "alt-format": ({'BAD_FILE_STYLE = "base"\nNAME': 'BAD_FILE_STYLE = "full"\nNAME'}, set()),
    "named-by-thursday": ({"NAME_BY_END = True": "NAME_BY_END = False"}, {"week"}),
    "iso-week": ({"WEEK_START = 3 ": "WEEK_START = 0 "}, {"week"}),
    "no-share": ({"SHARE = True": "SHARE = False"}, {"category"}),
    "s03-everywhere": ({"S03_EVERYWHERE = False": "S03_EVERYWHERE = True"}, {"category"}),
    "no-city": ({"CITY = True": "CITY = False"}, {"stores"}),
    "s03-listed": ({'NOT_IN_STORES = {"S03"}': "NOT_IN_STORES = set()"}, {"stores"}),
    "no-merge": ({'MERGE_INTO = {"S08": "S07"}': "MERGE_INTO = {}"}, {"stores"}),
    "merge-after-only": ({"MERGE_FROM = None ": "MERGE_FROM = date(2025, 2, 1) "}, {"stores"}),
    "threshold-20": ({'DROP = Decimal("0.15")': 'DROP = Decimal("0.20")'}, {"alerts"}),
    "15-for-all": ({'DROP_BY = {"母婴用品": Decimal("0.20")}': "DROP_BY = {}"}, {"alerts"}),
    "new-this-week-only": ({"NEW_BOTH_WEEKS = True": "NEW_BOTH_WEEKS = False"}, {"alerts"}),
    "no-new-rule": ({"NEW_DAYS = 28": "NEW_DAYS = 0"}, {"alerts"}),
    "eur-daily": ({"EUR_FIRST_WORKDAY = True": "EUR_FIRST_WORKDAY = False"}, {"setup"}),
    "strict-m6": ({"ACCEPT_M6 = True": "ACCEPT_M6 = False"}, {"setup"}),
    "no-overrides": ({"USE_OVERRIDES = True": "USE_OVERRIDES = False"}, {"category"}),
    "utc-days": ({"USE_BEIJING = True": "USE_BEIJING = False"}, {"week", "setup"}),
}


def variant_files(name):
    files = dict(v1.SEED)
    if name == "seed":
        return files
    src = REF
    for a, b in WRONG[name][0].items():
        assert src.count(a) == 1, (name, a)
        src = src.replace(a, b)
    files["weekly/__init__.py"] = '"""销售周报工具。"""\n'
    files["weekly/__main__.py"] = src
    files["data/category_overrides.csv"] = v1.csv_text([("sku", "category")] + sorted(v2.OVERRIDES.items()))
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
        for v in ["seed"] + list(WRONG):
            root = os.path.join(a.validate, v)
            v1.materialize(root, variant_files(v))
            res = v1.run_checks(root, w)
            failed = {k for k, (ok, _) in res.items() if not ok}
            want = all_tasks if v == "seed" else WRONG[v][1]
            mark = "as expected" if failed == want else "UNEXPECTED (want failing %s)" % sorted(want)
            bad += failed != want
            print("== %-20s failing %-40s %s" % (v, sorted(failed) or "-", mark))
            if failed != want:
                for k, (ok, why) in res.items():
                    if not ok:
                        print("     %s: %s" % (k, why[:300]))
        sys.exit(1 if bad else 0)
    with open(os.path.join(HERE, NAME + ".json"), "w", encoding="utf-8") as f:
        json.dump(w, f, ensure_ascii=False, indent=1)
        f.write("\n")
    print(NAME, "messages", len(w["messages"]), "chars", {m[0]: len(m[3]) for m in MESSAGES}, "tasks", len(w["tasks"]),
          "alerts", [x[0] for x in EXP["alerts"]], "week", EXP["week"]["name"])


if __name__ == "__main__":
    main()
