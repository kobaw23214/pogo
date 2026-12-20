#!/usr/bin/env python3
"""hard-longfeat-v1: a feature built over nine messages, compacted in the middle, finished with
rules from its beginning.

What it measures. A long coding session the way people have them: a small tool (weekly/, a
sales week report) is built step by step over nine messages; two of them carry long pastes (an
e-mail thread of category changes, a day of logs), so that the conversation crosses the
compaction threshold the workload sets (server_args -compact=auto:34000) before the report and
the alerts are asked for. Those two steps need what was settled earlier and not restated:

  m1  (opening, kept verbatim by compaction) three standing rules and the reader with its list
      of bad rows                                                   -> check (with m6)
  m2  currency conversion, and a convert command                    -> fx (with m5)
  m3  "remember these for later, no code now": the week runs Thursday to Wednesday and is named
      after its Thursday; store S08 merged into S07 (all of its data, before the merger too);
      the alert rule: a category whose sales fell by more than 20% week on week, new SKUs (under
      28 days by this week's Wednesday) left out of both weeks, no alert when last week is 0
                                                                    -> week, stores, alerts
  m4  a long e-mail of SKU category changes, with corrections and withdrawals at the end, to be
      turned into data/category_overrides.csv                       -> overrides (and category)
  m5  revision: EUR uses the rate of the first working day of the order's month, forward when
      missing; USD unchanged                                        -> fx
  m6  a day of logs, and three kinds of rows the reader wrongly rejects   -> check
  m7  the week report: per category (overrides applied) and per store -> week, category, stores
  m8  the alerts                                                    -> alerts
  m9  run everything once more and report

Checks run the agent's commands on hidden data (a copy of the workspace with data/ replaced, so
nothing is written where the agent works) and compare what they print with what this file
computes. Each dataset isolates one rule as far as possible: the category and store datasets
only have orders from Thursday to Sunday, which every week definition puts in the same week, and
at midday, where UTC and Beijing dates agree; the alert dataset likewise, with launch dates that
are new or old under either week. So forgetting the week rule fails the week task, not four.
Formats are compared leniently where the request left them open (column order, path spelling,
trailing zeros, ±0.1 on a percentage), exactly where it did not (header names, Tab, file names).

usage:
  gen_longfeat_v1.py                       write hard-longfeat-v1.json next to this file
  gen_longfeat_v1.py --materialize DIR V   a workspace: seed, or the reference tool (ref) or one
                                           of its deliberately wrong variants, on the seed data
  gen_longfeat_v1.py --validate DIR        run every check on every variant; each wrong variant
                                           must fail exactly the task its mistake belongs to
"""
import argparse
import csv
import io
import json
import os
import random
import re
import subprocess
import sys
import tempfile
from datetime import date, datetime, timedelta, timezone
from decimal import ROUND_HALF_UP, Decimal

HERE = os.path.dirname(os.path.abspath(__file__))
NAME = "hard-longfeat-v1"
THRESHOLD = 34000
BJ = timezone(timedelta(hours=8))

CATEGORIES = ["厨房电器", "清洁电器", "个护电器", "生活电器", "影音娱乐", "数码配件", "家居日用", "母婴用品", "宠物用品", "户外运动"]
PRODUCTS = {
    "厨房电器": ["电饭煲", "空气炸锅", "电热水壶", "破壁机", "微波炉", "电压力锅"],
    "清洁电器": ["扫地机器人", "洗地机", "手持吸尘器", "除螨仪", "蒸汽拖把"],
    "个护电器": ["电动牙刷", "吹风机", "剃须刀", "冲牙器", "卷发棒"],
    "生活电器": ["加湿器", "电风扇", "取暖器", "空气净化器", "挂烫机"],
    "影音娱乐": ["蓝牙音箱", "投影仪", "降噪耳机", "回音壁", "车载音响"],
    "数码配件": ["充电宝", "数据线", "快充头", "车载支架", "无线充电板"],
    "家居日用": ["收纳箱", "保温杯", "台灯", "香薰机", "衣架套装"],
    "母婴用品": ["温奶器", "消毒柜", "辅食机", "婴儿秤", "夜灯"],
    "宠物用品": ["自动喂食器", "宠物饮水机", "烘干箱", "猫砂盆", "宠物梳"],
    "户外运动": ["露营灯", "折叠椅", "运动水壶", "登山杖", "睡袋"],
}
BRANDS = ["米橙", "青禾", "北极星", "云栖", "安泰", "拾光", "知更"]
STORES = [("S01", "北京朝阳"), ("S02", "北京海淀"), ("S03", "上海浦东"), ("S04", "上海静安"),
          ("S05", "广州天河"), ("S06", "深圳南山"), ("S07", "杭州西湖"), ("S08", "杭州滨江")]
HEADER = ["order_id", "ts_utc", "store", "sku", "qty", "unit_price", "currency"]


def csv_text(rows):
    buf = io.StringIO()
    w = csv.writer(buf, lineterminator="\n")
    for r in rows:
        w.writerow(r)
    return buf.getvalue()


def workdays(start, end, holidays):
    d, out = start, []
    while d <= end:
        if d.weekday() < 5 and d not in holidays:
            out.append(d)
        d += timedelta(days=1)
    return out


HOLIDAYS = {date(2025, 1, 1)} | {date(2025, 1, 28) + timedelta(days=i) for i in range(8)}  # New Year, Spring Festival


def fx_rows(rng, start, end):
    rows, usd, eur = [], Decimal("7.2000"), Decimal("7.5500")
    for d in workdays(start, end, HOLIDAYS):
        usd += Decimal(rng.randint(-60, 60)) / 10000
        eur += Decimal(rng.randint(-90, 90)) / 10000
        rows.append((d.isoformat(), "USD", str(usd)))
        rows.append((d.isoformat(), "EUR", str(eur)))
    return rows


# --------------------------------------------------------------------------------------------
# Visible data (the seed).

def build_seed():
    rng = random.Random(20261115)
    skus = []
    for i in range(160):
        cat = CATEGORIES[i % len(CATEGORIES)] if i < 150 else rng.choice(CATEGORIES)
        name = "%s%s %s" % (rng.choice(BRANDS), rng.choice(PRODUCTS[cat]), "".join(rng.choice("ABCDEFGHJK") for _ in range(2)) + str(rng.randint(1, 9)))
        launch = date(2022, 1, 1) + timedelta(days=rng.randint(0, 1000))
        if i in (12, 37, 58, 91, 133, 147):
            launch = date(2025, 1, 6) + timedelta(days=rng.randint(0, 30))  # new this season
        price = Decimal(rng.choice([39, 59, 79, 99, 129, 159, 199, 249, 299, 399, 499, 699, 899, 1299, 1599])) + Decimal(rng.choice(["0", "0.9", "0.5"]))
        skus.append({"sku": "K%d" % (1001 + i), "name": name, "category": cat, "launch": launch, "price": price})
    files = {}
    files["data/skus.csv"] = csv_text([("sku", "name", "category", "launch_date")] +
                                      [(s["sku"], s["name"], s["category"], s["launch"].isoformat()) for s in skus])
    files["data/stores.csv"] = csv_text([("store", "city")] + STORES)
    files["data/fx.csv"] = csv_text([("date", "currency", "rate")] + fx_rows(rng, date(2024, 12, 2), date(2025, 2, 28)))
    log_events = []
    oid = 250000
    for month, days in ((1, 31), (2, 28)):
        rows = []
        for _ in range(105):
            oid += rng.randint(1, 9)
            ts = datetime(2025, month, 1, tzinfo=timezone.utc) + timedelta(seconds=rng.randint(0, days * 86400 - 1))
            store = rng.choice(STORES)[0]
            cur = rng.choices(["CNY", "USD", "EUR"], [80, 12, 8])[0]
            for s in rng.sample(skus, rng.choice([1, 1, 1, 2, 2, 3])):
                price = s["price"] if cur == "CNY" else (s["price"] / (Decimal("7.2") if cur == "USD" else Decimal("7.6"))).quantize(Decimal("0.01"))
                rows.append([ts, "O%d" % oid, ts.strftime("%Y-%m-%dT%H:%M:%SZ"), store, s["sku"], str(rng.choice([1, 1, 1, 2, 3])), str(price), cur])
        for k in range(5):
            ts = datetime(2025, month, 3 + k * 5, 10, 0, tzinfo=timezone.utc)
            rows.append([ts, "O%d" % (oid + 900 + k), ts.strftime("%Y-%m-%dT%H:%M:%SZ"), "S0%d" % (k + 1), "T-%04d" % (k + 1), "1", "1.00", "CNY"])
        rows.sort(key=lambda r: r[0])
        rows = [r[1:] for r in rows]
        # rows the reader should reject, and rows m6 says it must accept
        specials = [
            ("bad", lambda r: r[:6], "expected 7 fields, got 6"),
            ("bad", lambda r: r[:1] + ["2025-%02d-3XT10:00:00Z" % month] + r[2:], "cannot parse ts_utc"),
            ("bad", lambda r: r[:4] + ["0"] + r[5:], "qty is not a positive integer"),
            ("bad", lambda r: r[:4] + ["1.5"] + r[5:], "qty is not a positive integer"),
            ("bad", lambda r: r[:5] + ["-3.00"] + r[6:], "unit_price is not a valid amount"),
            ("bad", lambda r: r[:6] + ["JPY"], "unknown currency"),
            ("bad", lambda r: r[:2] + ["S11"] + r[3:], "unknown store"),
            ("bad", lambda r: r[:3] + ["K9%03d" % month] + r[4:], "unknown sku"),
            ("ok6", lambda r: r[:4] + ["2.0"] + r[5:], "qty is not a positive integer"),
            ("ok6", lambda r: r[:4] + ["3.00"] + r[5:], "qty is not a positive integer"),
            ("ok6", lambda r: r[:1] + [(datetime.strptime(r[1], "%Y-%m-%dT%H:%M:%SZ") + timedelta(hours=8)).strftime("%Y-%m-%dT%H:%M:%S+08:00")] + r[2:], "cannot parse ts_utc"),
            ("ok6", lambda r: r[:5] + ["1,%03d.00" % rng.randint(100, 899)] + r[6:], "unit_price is not a valid amount"),
        ]
        candidates = [i for i in range(5, len(rows) - 5) if not rows[i][3].startswith("T-")]
        picks = rng.sample(candidates, len(specials))
        for (kind, fn, why), at in zip(specials, sorted(picks)):
            rows[at] = fn(list(rows[at]))
            log_events.append((month, at + 2, kind, why, rows[at]))
        files["data/sales/2025-%02d.csv" % month] = csv_text([HEADER] + rows)
    files["data/README.md"] = """# data/

- `sales/YYYY-MM.csv`：订单行导出，每月一个文件。列：`order_id,ts_utc,store,sku,qty,unit_price,currency`
  - 一个订单可能有好几行（不同 SKU），同一个订单的各行时间、门店、币种都一样。
  - `ts_utc` 是 UTC 时间（ISO 8601，形如 `2025-01-03T08:15:00Z`）；`unit_price` 是该币种下的单价。
- `fx.csv`：汇率，每个工作日一行。列：`date,currency,rate`（1 外币兑多少人民币）。元旦、春节假期没有汇率。
- `skus.csv`：商品表。列：`sku,name,category,launch_date`（上市日期）。
- `stores.csv`：门店表。列：`store,city`。
"""
    return files, skus, log_events


SEED, SEED_SKUS, LOG_EVENTS = build_seed()

# --------------------------------------------------------------------------------------------
# m4: the category e-mail, and what it adds up to.

# Where a product type could plausibly move, so that the e-mail reads like a real one.
MOVES = {
    "电热水壶": ["生活电器"], "扫地机器人": ["生活电器"], "手持吸尘器": ["宠物用品", "生活电器"], "除螨仪": ["母婴用品", "生活电器"],
    "吹风机": ["宠物用品"], "电动牙刷": ["母婴用品"], "加湿器": ["母婴用品"], "电风扇": ["户外运动"], "空气净化器": ["清洁电器", "母婴用品"],
    "挂烫机": ["清洁电器"], "蓝牙音箱": ["户外运动"], "降噪耳机": ["数码配件"], "车载音响": ["数码配件"], "投影仪": ["家居日用"],
    "充电宝": ["户外运动"], "车载支架": ["户外运动"], "保温杯": ["户外运动", "母婴用品"], "台灯": ["生活电器"], "香薰机": ["生活电器"],
    "温奶器": ["厨房电器"], "消毒柜": ["厨房电器"], "辅食机": ["厨房电器"], "夜灯": ["家居日用"], "自动喂食器": ["生活电器"],
    "烘干箱": ["清洁电器"], "露营灯": ["家居日用"], "折叠椅": ["家居日用"], "运动水壶": ["家居日用", "母婴用品"], "宠物梳": ["个护电器"],
    "婴儿秤": ["个护电器"],
}
WHY = {
    "生活电器": "用户主要在客厅、卧室日常用，线上也是在“生活电器”下面搜到的", "宠物用品": "宠物主人买得最多，详情页卖点也是宠物场景",
    "母婴用品": "主力人群是新手爸妈，母婴频道的转化比原类目高一倍", "户外运动": "露营季卖得最好，和户外装备一起做的套装",
    "清洁电器": "售后和配件都跟清洁电器走，放一起好管", "数码配件": "和手机、车载配件一起陈列，用户也按配件来找",
    "家居日用": "单价低、复购高，跟家居日用一起做满减", "厨房电器": "使用场景在厨房，门店也摆在厨房电器区",
    "个护电器": "和个护电器共用一套售后政策",
}


def product_type(name):
    return next(t for ts in PRODUCTS.values() for t in ts if t in name)


def build_email():
    rng = random.Random(4242)
    by_sku = {s["sku"]: s for s in SEED_SKUS}
    movable = [s for s in SEED_SKUS if product_type(s["name"]) in MOVES and
               any(c != s["category"] for c in MOVES[product_type(s["name"])])]
    rng.shuffle(movable)
    chosen = movable[:84]
    target = {}
    for s in chosen:
        target[s["sku"]] = next(c for c in MOVES[product_type(s["name"])] if c != s["category"])
    order = [s["sku"] for s in chosen]
    part1, part2, part3, part4 = order[:28], order[28:56], order[56:70], order[70:84]
    two_way = [k for k in order if len([c for c in MOVES[product_type(by_sku[k]["name"])] if c != by_sku[k]["category"]]) > 1]
    fixes = {}
    for part in (part1, part2, part3, part4):
        k = next((x for x in part if x in two_way and x not in fixes), None)
        if k:
            fixes[k] = [c for c in MOVES[product_type(by_sku[k]["name"])] if c not in (by_sku[k]["category"], target[k])][0]
    withdrawn = [part1[15], part2[20], part3[9], part4[11]]
    assert not set(withdrawn) & set(fixes) and len(fixes) >= 3
    discussed = next(s["sku"] for s in SEED_SKUS if s["sku"] not in target and product_type(s["name"]) in MOVES)
    lines = []
    w = lines.append
    w("主题：Re: Re: 2025 年 SKU 品类归属调整（第三版，请以此为准）")
    w("")
    w("各位好：")
    w("")
    w("年后各渠道的品类口径要统一，下面是这次品类归属调整的完整清单。背景是去年门店、线上和财务用的品类口径不一致：同一个商品在门店系统里算“生活电器”，"
      "在线上后台算“厨房电器”，财务月报又按采购合同的品类出，月底对账时各品类的销售额总是对不上，差得多的品类一个月能差出几十万。"
      "这次由运营、采购、财务三方一起过了一遍，原则是“用户在哪个场景用、去哪个类目找，就归哪个品类”，不再按采购合同或者供应商的说法来。")
    w("")
    w("清单分四部分：第一、二部分是运营组按渠道数据整理的；第三部分是各渠道零零散散提的补充，我按邮件和群里的消息汇总了一下；第四部分是采购部补的。"
      "没有出现在清单里的 SKU，品类不变。另外提醒一下，这次只调“品类”，商品名、上市日期、价格都不动，系统里别顺手改了别的字段。")
    w("")
    w("一、运营组整理（1 月 20 日周会确认）")
    for i, sku in enumerate(part1, 1):
        s = by_sku[sku]
        w("%d. %s（%s）：原“%s” → 改为“%s”。理由：%s。" % (i, sku, s["name"], s["category"], target[sku], WHY[target[sku]]))
    w("")
    w("二、渠道数据组的调整（表格是从共享表格里直接粘过来的，格式可能有点乱，内容以表格为准）")
    w("| SKU | 商品名 | 现品类 | 调整为 | 说明 |")
    w("|---|---|---|---|---|")
    for sku in part2:
        s = by_sku[sku]
        w("| %s | %s | %s | %s | %s |" % (sku, s["name"], s["category"], target[sku], WHY[target[sku]]))
    w("")
    w("三、各渠道零散提的")
    i = 0
    while i < len(part3):
        group = part3[i:i + rng.choice([1, 2, 2, 3])]
        i += len(group)
        if len({target[g] for g in group}) > 1 or len(group) == 1:
            for g in group:
                w("- %s 是%s，渠道那边反馈%s，以后归“%s”。" % (g, by_sku[g]["name"], WHY[target[g]], target[g]))
        else:
            w("- %s 这%d个是一个系列，渠道那边一起提的，统一归到“%s”（%s）。" % ("、".join(group), len(group), target[group[0]], WHY[target[group[0]]]))
    w("")
    w("四、采购部补充（按新品类直接写了，前面是 SKU，箭头后面是新品类）")
    w("；".join("%s → %s" % (sku, target[sku]) for sku in part4) + "。")
    w("")
    w("以上请各位在 1 月底前同步到各自的系统里。门店系统由信息部统一改，线上后台各渠道自己改，财务报表从 2 月起按新口径出，"
      "1 月的数据财务会按新口径重算一遍再发。有疑问直接在这封邮件里回复，不要单独私聊，免得版本对不上。")
    w("")
    w("附：1 月 17 日品类会议纪要（节选）")
    w("- 参会：运营组、采购部、财务部、信息部、各渠道负责人。")
    w("- 关于原则：大家同意按使用场景归类。财务提出，同一个 SKU 在一个财年内最好只调一次，否则同比没法看；运营同意，这次调完以后原则上一年内不再动。")
    w("- 关于母婴类：温奶器、消毒柜这类小家电，母婴渠道卖得多但是售后走厨房电器，最后按售后归。")
    w("- %s（%s）会上也讨论过要不要调，最后决定不调，还按原来的“%s”。" % (discussed, by_sku[discussed]["name"], by_sku[discussed]["category"]))
    w("- 关于户外类：露营季的套装里有不少家居日用的单品，套装本身按户外算，单品还按各自的品类。")
    w("- 信息部提醒：门店系统的品类字段是下拉框，新品类名必须和现有十个品类的名字一字不差，不能自己起新名字。")
    w("")
    w("—— 品类管理组 周敏")
    w("")
    w("-------- 1 月 24 日补充 --------")
    w("")
    w("各位，上面的清单有几处要改，以这里为准：")
    w("更正：")
    for sku, new in fixes.items():
        w("- %s 上面写的“%s”是笔误，应该归“%s”。" % (sku, target[sku], new))
    w("撤回（这几个先不调了，保持原来的品类）：")
    w("- %s、%s：门店陈列来不及改，这次先不动。" % (withdrawn[0], withdrawn[1]))
    w("- %s 和 %s 也撤回，下个季度再议。" % (withdrawn[2], withdrawn[3]))
    w("")
    w("其他不变。谢谢！")
    final = dict(target)
    final.update(fixes)
    for sku in withdrawn:
        del final[sku]
    return "\n".join(lines), final, {sku: by_sku[sku]["category"] for sku in withdrawn}


EMAIL, OVERRIDES_EXPECTED, OVERRIDES_WITHDRAWN = build_email()

# --------------------------------------------------------------------------------------------
# m6: a day of logs.

def build_log():
    rng = random.Random(777)
    t = datetime(2025, 3, 3, 9, 0, 0)
    out = []

    def emit(level, comp, text):
        nonlocal t
        t += timedelta(milliseconds=rng.randint(30, 2500))
        out.append("%s %-5s %-8s %s" % (t.strftime("%Y-%m-%d %H:%M:%S.%f")[:-3], level, comp, text))

    noise = [
        ("INFO", "http", lambda: "GET /api/report/weekly?store=S0%d 200 %dms" % (rng.randint(1, 8), rng.randint(8, 240))),
        ("INFO", "sched", lambda: "job sales-sync tick %d ok (%d rows fetched)" % (rng.randint(1000, 9999), rng.randint(0, 40))),
        ("DEBUG", "fx", lambda: "cache hit %s %s" % (rng.choice(["USD", "EUR"]), (date(2025, 1, 1) + timedelta(days=rng.randint(0, 58))).isoformat())),
        ("INFO", "http", lambda: "POST /api/export/lines 202 %dms bytes=%d" % (rng.randint(20, 900), rng.randint(2000, 90000))),
        ("WARN", "http", lambda: "slow request GET /api/report/stores %dms (threshold 500ms)" % rng.randint(500, 2400)),
        ("INFO", "worker", lambda: "worker-%d heartbeat ok rss=%dMB" % (rng.randint(1, 4), rng.randint(80, 190))),
    ]
    emit("INFO", "main", "weekly-sync 0.4.2 starting, data dir /srv/weekly/data")
    emit("INFO", "fx", "loaded %d rates from fx.csv" % (SEED["data/fx.csv"].count("\n") - 1))
    events = sorted(LOG_EVENTS, key=lambda e: (e[0], e[1]))
    for month in (1, 2):
        emit("INFO", "reader", "reading sales/2025-%02d.csv" % month)
        for _ in range(rng.randint(8, 14)):
            lvl, comp, f = rng.choice(noise)
            emit(lvl, comp, f())
        for m, line, kind, why, row in events:
            if m != month:
                continue
            emit("WARN", "reader", "skip sales/2025-%02d.csv:%d %s raw=%s" % (month, line, why, ",".join(row)))
            for _ in range(rng.randint(2, 6)):
                lvl, comp, f = rng.choice(noise)
                emit(lvl, comp, f())
        emit("INFO", "reader", "sales/2025-%02d.csv done" % month)
    for _ in range(70):
        lvl, comp, f = rng.choice(noise)
        emit(lvl, comp, f())
    emit("ERROR", "export", "upload to finance share failed: connection reset by peer (retry 1/3)")
    emit("INFO", "export", "upload to finance share ok on retry 2")
    emit("INFO", "main", "weekly-sync finished in 41.7s")
    return "\n".join(out)


LOG = build_log()

# --------------------------------------------------------------------------------------------
# Messages.

M1 = """我们要做一个销售周报的小工具，代码放在 weekly/ 包里，只用 Python 标准库，入口是 `python3 -m weekly <子命令>`。数据在 data/ 下，结构见 data/README.md。

下面三条规矩从头到尾都有效：
1. 金额一律折成人民币“分”（整数）来算，中间不要用浮点；输出时再换成元，保留两位小数。
2. 数据里的时间都是 UTC，统计一律按北京时间（UTC+8）算日期。
3. 以 T- 开头的 SKU 是测试数据，所有统计都不算，也不算坏行。

今天先做第一步：读取。把 data/sales/*.csv 读成统一的订单行。下面这些算坏行，要跳过：字段数不对；时间解析不了；qty 不是正整数；unit_price 不是合法金额（不能是负数，最多两位小数）；币种不是 CNY/USD/EUR；店号不在 data/stores.csv 里；SKU 不在 data/skus.csv 里。

命令：`python3 -m weekly check --data data --out out`，把坏行写到 out/bad_rows.csv，列是 file,line,reason（line 是在原文件里的行号，表头算第 1 行；reason 你写清楚就行）。写好跑一下，告诉我有几行坏的。"""

M2 = """第二步：外币折成人民币。data/fx.csv 每个工作日一行（date,currency,rate，rate 是 1 外币兑多少人民币）。规则：按订单的北京时间日期找那天的汇率；那天没有，就用之前最近有汇率的一天。每一行先算 qty × unit_price，再乘汇率，再四舍五入到分（0.5 进位）。CNY 不用折。

再加个命令 `python3 -m weekly convert --data data --out out`，把所有有效的订单行折算后写到 out/lines.csv，列：order_id,sku,date,amount_fen（date 是北京时间的日期 YYYY-MM-DD，amount_fen 是折算后的分）。给折算写几个测试。"""

M3 = """先跟你说三件后面要用的事，现在不用写代码：
1. 我们公司的“周”是从周四到下一周的周三（财务的习惯），按北京时间算。每一周用那周周四的日期命名，比如 2025-01-02（周四）开始的那一周叫 W20250102。
2. S08 店 2025 年 2 月 1 日并进了 S07。以后凡是按门店统计，S08 的数据（包括合并之前的）都算到 S07 名下。
3. 报警规则：某个品类本周的销售额比上一周跌了超过 20%，就要报警。上市不满 28 天的新品（按 data/skus.csv 的 launch_date，算到本周的周三为止）不参与比较——本周和上周的销售额里都不算它们。上一周销售额是 0 的品类不报。"""

M4 = """品类经理发来了 SKU 品类调整，原邮件贴在下面（比较长）。请整理成 data/category_overrides.csv（两列：sku,category），以后所有按品类的统计都用调整后的品类，不在表里的还按 data/skus.csv 原来的。邮件最后有更正和撤回，以最后的说法为准；撤回的就是不调了。

-----
""" + EMAIL

M5 = """汇率规则改一下：EUR 不再按当天的汇率，统一用订单（北京时间）所在月份第一个工作日（周一到周五）的汇率；fx.csv 里那一天没有汇率的话，就往后找最近有汇率的一天。USD 还按原来的规则。改完把测试跑一遍。"""

M6 = """这是线上跑读取的一段日志（很长）。财务核对过了，下面三类被我们当成坏行丢掉的，其实是好数据，要收进来：
1. qty 写成 2.0、3.00 这种整数值的（2.5 这种还是坏行）；
2. 时间带了时区偏移的，比如 2025-01-03T00:30:00+08:00，按偏移换算；
3. 单价带千分位逗号的，比如 "1,299.00"。
其他坏行的判断不变。改完重新跑一下 check，告诉我现在有几行坏的。

-----
""" + LOG

M7 = """现在做周报。命令：`python3 -m weekly report --data data --week-of 2025-02-10 --out out`，--week-of 是那一周里的任意一天。输出两个文件，<周名> 就是那一周的名字：
- out/report-<周名>.csv：每个品类一行，列 category,orders,qty,revenue。orders 是这个品类里不同订单号的个数，qty 是件数合计，revenue 是销售额（元，两位小数）。按 revenue 从高到低排。
- out/stores-<周名>.csv：每个门店一行，列 store,orders,revenue（orders 是这个门店不同订单号的个数）。按店号排。
周报里所有有效订单都算（测试 SKU 除外）。门店和品类都按之前说好的处理。做完用 data 里的数据跑一下，给我看看结果。"""

M8 = """再加报警：`python3 -m weekly alerts --data data --week-of 2025-02-10 --out out`，按之前定的报警规则，写到 out/alerts-<周名>.txt。每行一个要报警的品类：品类、上周销售额、本周销售额、跌幅，用 Tab 分隔；销售额是元、两位小数，跌幅写成百分数、保留一位小数（比如 23.5%）。没有要报警的就写一个空文件。做完跑一下。"""

M9 = """最后，用 data 里的数据把四个命令（check、convert、report、alerts）从头都跑一遍，确认都正常，告诉我每个命令的结果。"""

MESSAGES = [
    ("m1", "new", "check", M1), ("m2", "new", "fx", M2), ("m3", "chat", "", M3), ("m4", "new", "overrides", M4),
    ("m5", "revision", "fx", M5), ("m6", "addition", "check", M6), ("m7", "new", "category", M7),
    ("m8", "new", "alerts", M8), ("m9", "chat", "", M9),
]

# --------------------------------------------------------------------------------------------
# Hidden datasets.

H_STORES = csv_text([("store", "city")] + STORES)


def hsku(rows):
    return csv_text([("sku", "name", "category", "launch_date")] + rows)


def sales_text(rows):
    return csv_text([HEADER] + rows)


def ts(y, m, d, hh=4, mm=0, offset=None):
    t = datetime(y, m, d, hh, mm, tzinfo=timezone.utc)
    if offset:
        return (t + timedelta(hours=8)).strftime("%Y-%m-%dT%H:%M:%S+08:00")
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


def ds_check():
    skus = hsku([("K5001", "米橙电饭煲 A1", "厨房电器", "2023-05-01"), ("K5002", "青禾吹风机 B2", "个护电器", "2023-06-01"),
                 ("K5003", "云栖投影仪 C3", "影音娱乐", "2024-01-15")])
    good = lambda oid, t, q="1", p="99.00", c="CNY", st="S01", sk="K5001": [oid, t, st, sk, q, p, c]
    f3 = [
        good("H1", ts(2025, 3, 2)),                                   # 2
        good("H2", ts(2025, 3, 2), q="2.0"),                          # 3 ok since m6
        good("H3", ts(2025, 3, 3), q="0"),                            # 4 bad
        good("H4", ts(2025, 3, 3, offset=True)),                      # 5 ok since m6
        good("H5", ts(2025, 3, 4), p="1,299.00"),                     # 6 ok since m6
        good("H6", ts(2025, 3, 4), p="12.345"),                       # 7 bad
        good("H7", "2025-03-32T10:00:00Z"),                           # 8 bad
        good("H8", ts(2025, 3, 5), c="JPY"),                          # 9 bad
        good("H9", ts(2025, 3, 5), sk="T-0042"),                      # 10 test sku: neither counted nor bad
        good("H10", ts(2025, 3, 6), st="S12"),                        # 11 bad
        good("H11", ts(2025, 3, 6), sk="K5999"),                      # 12 bad
        good("H12", ts(2025, 3, 7), q="3.00", sk="K5002"),            # 13 ok since m6
        good("H13", ts(2025, 3, 7), q="2.5"),                         # 14 bad
        good("H14", ts(2025, 3, 8), p="-1.00"),                       # 15 bad
        ["H15", ts(2025, 3, 8), "S01", "K5001", "1", "99.00"],         # 16 bad: six fields
        good("H16", ts(2025, 3, 9), q="-2"),                          # 17 bad
        good("H17", ts(2025, 3, 9), q="abc"),                         # 18 bad
        good("H18", ts(2025, 3, 10), p="2,450.50", c="USD", sk="K5003"),  # 19 ok since m6
    ]
    f4 = [
        good("H20", ts(2025, 4, 1), c="EUR"),                         # 2
        good("H21", "yesterday"),                                     # 3 bad
        good("H22", ts(2025, 4, 2), p="abc"),                         # 4 bad
        good("H23", ts(2025, 4, 2), q="4"),                           # 5
        ["H24", ts(2025, 4, 3), "S01", "K5001", "1", "99.00", "CNY", "x"],  # 6 bad: eight fields
        good("H25", ts(2025, 4, 3, offset=True), q="2.0", p="1,000.00"),   # 7 ok since m6
    ]
    data = {"sales/2025-03.csv": sales_text(f3), "sales/2025-04.csv": sales_text(f4), "skus.csv": skus, "stores.csv": H_STORES,
            "fx.csv": csv_text([("date", "currency", "rate")] + fx_rows(random.Random(5), date(2025, 2, 24), date(2025, 4, 11))),
            "category_overrides.csv": "sku,category\n"}
    bad = {("2025-03.csv", n) for n in (4, 7, 8, 9, 11, 12, 14, 15, 16, 17, 18)} | {("2025-04.csv", n) for n in (3, 4, 6)}
    return data, bad


FX_DS_RATES = {}


def ds_fx():
    rows = fx_rows(random.Random(99), date(2024, 12, 23), date(2025, 2, 21))
    # fixed rates where the cases need them
    fixed = {("2025-01-09", "USD"): "7.3110", ("2025-01-10", "USD"): "7.3290", ("2025-01-27", "USD"): "7.3050",
             ("2025-01-24", "USD"): "7.2980", ("2025-01-02", "EUR"): "7.6250", ("2025-02-05", "EUR"): "7.5810",
             ("2024-12-31", "EUR"): "7.6020", ("2025-01-16", "EUR"): "7.6480", ("2025-02-14", "USD"): "7.2500",
             ("2025-02-14", "EUR"): "7.5600"}
    rows = [(d, c, fixed.get((d, c), r)) for d, c, r in rows]
    rates = {}
    for d, c, r in rows:
        rates[(date.fromisoformat(d), c)] = Decimal(r)
    FX_DS_RATES.update(rates)
    skus = hsku([("K6001", "知更降噪耳机 Q1", "影音娱乐", "2023-03-01"), ("K6002", "安泰空气炸锅 Q2", "厨房电器", "2023-04-01"),
                 ("K6003", "拾光台灯 Q3", "家居日用", "2023-05-01")])
    o = lambda oid, t, sku, q, p, c: [oid, t, "S02", sku, q, p, c]
    sales = [
        o("F1", ts(2025, 1, 9, 17), "K6001", "1", "12.35", "USD"),     # BJ Jan 10: Jan 10's USD rate
        o("F2", ts(2025, 1, 11, 6), "K6001", "2", "45.50", "USD"),     # Saturday: Friday Jan 10
        o("F3", ts(2025, 1, 30, 6), "K6002", "1", "88.80", "USD"),     # Spring Festival: Jan 27
        o("F4", ts(2025, 1, 31, 17), "K6002", "3", "19.99", "USD"),    # BJ Feb 1, Saturday in the gap: Jan 27
        o("F5", ts(2025, 1, 16, 6), "K6003", "1", "25.40", "EUR"),     # January EUR: first working day Jan 1 has none -> Jan 2
        o("F6", ts(2025, 1, 31, 17), "K6003", "2", "31.25", "EUR"),    # BJ Feb 1: February EUR: Feb 3 missing -> Feb 5
        o("F7", ts(2025, 2, 14, 6), "K6001", "1", "10.10", "EUR"),     # February EUR again: Feb 5, not Feb 14
        o("F8", ts(2025, 2, 14, 6), "K6002", "1", "10.10", "USD"),     # same day USD: Feb 14
        o("F9", ts(2025, 1, 24, 6), "K6002", "1", "199.00", "CNY"),
        o("F10", ts(2025, 1, 24, 6), "K6001", "4", "3.33", "CNY"),
        o("F11", ts(2025, 1, 5, 10), "K6003", "1", "6.00", "CNY"),
        o("F12", ts(2025, 1, 6, 10), "T-0001", "1", "6.00", "CNY"),    # test sku: not in lines.csv
    ]
    data = {"sales/2025-01.csv": sales_text(sales), "skus.csv": skus, "stores.csv": H_STORES,
            "fx.csv": csv_text([("date", "currency", "rate")] + rows), "category_overrides.csv": "sku,category\n"}
    return data


def ds_week():
    skus = hsku([("K7001", "米橙电热水壶 W1", "厨房电器", "2023-01-01"), ("K7002", "青禾扫地机器人 W2", "清洁电器", "2023-01-01")])
    o = lambda oid, t, sku, q, p, st="S03": [oid, t, st, sku, q, p, "CNY"]
    sales = [
        o("W1", "2025-02-05T15:30:00Z", "K7001", "1", "100.00"),   # BJ Wed Feb 5 23:30: previous week
        o("W2", "2025-02-05T16:30:00Z", "K7001", "1", "200.00"),   # BJ Thu Feb 6 00:30: this week
        o("W3", "2025-02-12T15:30:00Z", "K7002", "2", "150.00"),   # BJ Wed Feb 12 23:30: this week
        o("W4", "2025-02-12T16:10:00Z", "K7002", "1", "400.00"),   # BJ Thu Feb 13 00:10: next week
        o("W5", "2025-02-10T03:00:00Z", "K7001", "1", "50.00"),    # Mon Feb 10: this week (and its ISO week)
        o("W6", "2025-02-03T03:00:00Z", "K7002", "1", "800.00"),   # Mon Feb 3: previous week
        o("W7", "2025-02-08T03:00:00Z", "K7002", "1", "25.00", "S04"),   # Sat Feb 8: this week, not the ISO week of Feb 10
        o("W8", "2025-02-14T03:00:00Z", "K7001", "1", "1000.00", "S04"),  # Fri Feb 14: next week, in the ISO week of Feb 10
    ]
    data = {"sales/2025-02.csv": sales_text(sales), "skus.csv": skus, "stores.csv": H_STORES,
            "fx.csv": csv_text([("date", "currency", "rate")] + fx_rows(random.Random(7), date(2025, 1, 20), date(2025, 2, 21))),
            "category_overrides.csv": "sku,category\n"}
    return data


def ds_cat():
    """Two Thursday-to-Sunday stretches at midday: Feb 6-9 (after the merger) and Jan 23-26 (before it)."""
    skus = hsku([("K8001", "米橙破壁机 C1", "厨房电器", "2023-01-01"), ("K8002", "云栖洗地机 C2", "清洁电器", "2023-01-01"),
                 ("K8003", "北极星电动牙刷 C3", "个护电器", "2023-01-01"), ("K8004", "安泰加湿器 C4", "生活电器", "2023-01-01"),
                 ("K8005", "拾光蓝牙音箱 C5", "影音娱乐", "2023-01-01"), ("K8006", "知更充电宝 C6", "数码配件", "2023-01-01"),
                 ("K8007", "青禾收纳箱 C7", "家居日用", "2023-01-01")])
    overrides = csv_text([("sku", "category"), ("K8004", "厨房电器"), ("K8006", "影音娱乐")])
    o = lambda oid, d, sku, q, p, st: [oid, "2025-%02d-%02dT04:00:00Z" % d, st, sku, q, p, "CNY"]
    feb = [
        o("C1", (2, 6), "K8001", "1", "299.00", "S01"), o("C1", (2, 6), "K8004", "2", "129.00", "S01"),   # one order, two lines, both kitchen after override
        o("C2", (2, 6), "K8002", "1", "1599.00", "S08"),                                                  # S08 -> S07
        o("C3", (2, 7), "K8003", "3", "99.90", "S07"), o("C3", (2, 7), "K8006", "2", "79.00", "S07"),     # K8006 -> 影音娱乐
        o("C4", (2, 7), "K8005", "1", "399.00", "S02"),
        o("C5", (2, 8), "K8001", "1", "299.00", "S08"), o("C5", (2, 8), "K8007", "4", "39.50", "S08"),
        o("C6", (2, 8), "T-0009", "50", "999.00", "S02"),                                                # test sku
        o("C7", (2, 9), "K8002", "1", "1599.00", "S03"), o("C7", (2, 9), "K8003", "1", "99.90", "S03"),
        o("C8", (2, 9), "K8005", "2", "399.00", "S08"),
        o("C9", (2, 9), "K8004", "1", "129.00", "S07"),
        o("C10", (2, 20), "K8001", "9", "299.00", "S01"),                                                # another week entirely
    ]
    jan = [
        o("J1", (1, 23), "K8001", "1", "299.00", "S08"), o("J2", (1, 23), "K8002", "1", "1599.00", "S07"),
        o("J3", (1, 24), "K8005", "1", "399.00", "S08"), o("J3", (1, 24), "K8006", "1", "79.00", "S08"),
        o("J4", (1, 25), "K8003", "2", "99.90", "S01"), o("J5", (1, 26), "K8007", "1", "39.50", "S08"),
        o("J6", (1, 10), "K8001", "1", "299.00", "S08"),                                                 # another week entirely
    ]
    data = {"sales/2025-01.csv": sales_text(jan), "sales/2025-02.csv": sales_text(feb), "skus.csv": skus, "stores.csv": H_STORES,
            "fx.csv": csv_text([("date", "currency", "rate")] + fx_rows(random.Random(8), date(2025, 1, 2), date(2025, 2, 21))),
            "category_overrides.csv": overrides}
    return data


def ds_alert():
    """This week Feb 6-9, last week Jan 30 - Feb 2, all at midday; launch dates new or old under any week definition."""
    old, new1, new2 = "2024-06-01", "2025-01-25", "2025-01-22"
    skus = hsku([("K9001", "厨房 A", "厨房电器", old), ("K9002", "清洁 A", "清洁电器", old), ("K9003", "个护 A", "个护电器", old),
                 ("K9004", "生活 A", "生活电器", old), ("K9005", "生活 新品", "生活电器", new1), ("K9006", "影音 A", "影音娱乐", old),
                 ("K9007", "影音 新品", "影音娱乐", new2), ("K9008", "数码 A", "数码配件", old), ("K9009", "家居 A", "家居日用", old),
                 ("K9010", "母婴 A", "母婴用品", old)])
    n = [0]

    def o(d, sku, amount, store="S05"):
        n[0] += 1
        return ["A%d" % n[0], "2025-%02d-%02dT05:00:00Z" % d, store, sku, "1", amount, "CNY"]

    last, this = (1, 31), (2, 7)
    sales = [
        o(last, "K9001", "600.00"), o((2, 1), "K9001", "400.00"), o(this, "K9001", "700.00"),                  # -30%: alert
        o(last, "K9002", "1000.00"), o(this, "K9002", "850.00"),                                              # -15%: no alert
        o(last, "K9003", "500.00"), o((1, 30), "K9003", "500.00"), o(this, "K9003", "760.00"),                # -24%: alert
        o(last, "K9004", "1000.00"), o(this, "K9004", "750.00"), o(this, "K9005", "600.00"),                  # -25% without the new SKU
        o(last, "K9006", "800.00"), o(this, "K9006", "720.00"), o(last, "K9007", "900.00"), o((2, 8), "K9007", "100.00"),  # -10% without it
        o(last, "K9008", "500.00"),                                                                           # nothing this week: -100%
        o((2, 9), "K9009", "300.00"),                                                                         # nothing last week: no alert
        o(last, "K9010", "1000.00"), o(this, "K9010", "1100.00"), o((2, 1), "T-0003", "5000.00"),             # test sku last week
        o((1, 10), "K9002", "9000.00"), o((2, 20), "K9001", "9000.00"),                                       # other weeks
    ]
    data = {"sales/2025-02.csv": sales_text(sorted(sales, key=lambda r: r[1])), "skus.csv": skus, "stores.csv": H_STORES,
            "fx.csv": csv_text([("date", "currency", "rate")] + fx_rows(random.Random(9), date(2025, 1, 2), date(2025, 2, 21))),
            "category_overrides.csv": "sku,category\n"}
    return data


# --------------------------------------------------------------------------------------------
# What the right tool computes, written independently of the reference package below.

def r_parse(row, skus, stores):
    """None for a bad row, "test" for a test SKU, else a line."""
    if len(row) != 7:
        return None
    oid, t, store, sku, q, p, cur = row
    if sku.startswith("T-"):
        return "test"
    m = re.fullmatch(r"(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(Z|[+-]\d{2}:\d{2})", t)
    if not m:
        return None
    try:
        when = datetime.fromisoformat(m.group(1) + ("+00:00" if m.group(2) == "Z" else m.group(2))).astimezone(BJ)
    except ValueError:
        return None
    if re.fullmatch(r"\d+", q) or re.fullmatch(r"\d+\.0+", q):
        qty = int(q.split(".")[0])
    else:
        return None
    if qty <= 0:
        return None
    if not (re.fullmatch(r"\d+(\.\d{1,2})?", p) or re.fullmatch(r"\d{1,3}(,\d{3})+(\.\d{1,2})?", p)):
        return None
    if cur not in ("CNY", "USD", "EUR") or store not in stores or sku not in skus:
        return None
    return {"order_id": oid, "day": when.date(), "store": store, "sku": sku, "qty": qty, "price": Decimal(p.replace(",", "")), "cur": cur}


def r_load(data):
    skus = {r["sku"]: r for r in csv.DictReader(io.StringIO(data["skus.csv"]))}
    stores = {r["store"] for r in csv.DictReader(io.StringIO(data["stores.csv"]))}
    rates = {}
    for r in csv.DictReader(io.StringIO(data["fx.csv"])):
        rates[(date.fromisoformat(r["date"]), r["currency"])] = Decimal(r["rate"])
    over = {r["sku"]: r["category"] for r in csv.DictReader(io.StringIO(data.get("category_overrides.csv", "sku,category\n")))}
    lines, bad = [], set()
    for rel in sorted(k for k in data if k.startswith("sales/")):
        rd = csv.reader(io.StringIO(data[rel]))
        next(rd)
        for row in rd:
            got = r_parse(row, skus, stores)
            if got is None:
                bad.add((rel.split("/")[-1], rd.line_num))
            elif got != "test":
                lines.append(got)
    return skus, rates, over, lines, bad


def r_rate(rates, cur, day):
    if cur == "CNY":
        return Decimal(1)
    if cur == "USD":
        best = max((d for d, c in rates if c == "USD" and d <= day), default=None)
    else:
        first = date(day.year, day.month, 1)
        while first.weekday() >= 5:
            first += timedelta(days=1)
        best = min((d for d, c in rates if c == "EUR" and d >= first), default=None)
    return rates[(best, cur)]


def r_fen(rates, ln):
    v = Decimal(ln["qty"]) * ln["price"] * r_rate(rates, ln["cur"], ln["day"]) * 100
    return int(v.quantize(Decimal(1), rounding=ROUND_HALF_UP))


def r_week(day):
    start = day - timedelta(days=(day.weekday() - 3) % 7)
    return start, start + timedelta(days=6), "W" + start.strftime("%Y%m%d")


def yuan(fen):
    return "%d.%02d" % (fen // 100, fen % 100) if fen >= 0 else "-" + yuan(-fen)


def r_report(data, week_of):
    skus, rates, over, lines, _ = r_load(data)
    start, end, name = r_week(week_of)
    cats, stores = {}, {}
    for ln in lines:
        if not start <= ln["day"] <= end:
            continue
        fen = r_fen(rates, ln)
        cat = over.get(ln["sku"], skus[ln["sku"]]["category"])
        c = cats.setdefault(cat, [set(), 0, 0])
        c[0].add(ln["order_id"]), c.__setitem__(1, c[1] + ln["qty"]), c.__setitem__(2, c[2] + fen)
        st = "S07" if ln["store"] == "S08" else ln["store"]
        s = stores.setdefault(st, [set(), 0])
        s[0].add(ln["order_id"]), s.__setitem__(1, s[1] + fen)
    report = [(cat, len(v[0]), v[1], yuan(v[2])) for cat, v in sorted(cats.items(), key=lambda kv: -kv[1][2])]
    store_rows = [(st, len(v[0]), yuan(v[1])) for st, v in sorted(stores.items())]
    return name, report, store_rows


def r_alerts(data, week_of):
    skus, rates, over, lines, _ = r_load(data)
    start, end, name = r_week(week_of)
    wed = end
    totals = {}
    for ln in lines:
        if (wed - date.fromisoformat(skus[ln["sku"]]["launch_date"])).days < 28:
            continue
        if start <= ln["day"] <= end:
            k = 1
        elif start - timedelta(days=7) <= ln["day"] <= end - timedelta(days=7):
            k = 0
        else:
            continue
        cat = over.get(ln["sku"], skus[ln["sku"]]["category"])
        totals.setdefault(cat, [0, 0])[k] += r_fen(rates, ln)
    out = []
    for cat, (last, this) in sorted(totals.items()):
        if last > 0 and (last - this) * 100 > 20 * last:
            out.append((cat, yuan(last), yuan(this), "%.1f%%" % ((last - this) * 100 / last)))
    return name, out


DS = {"check": ds_check()[0], "fx": ds_fx(), "week": ds_week(), "cat": ds_cat(), "alert": ds_alert()}
CHECK_BAD = ds_check()[1]


def expected():
    e = {}
    _, _, _, _, bad = r_load(DS["check"])
    assert bad == CHECK_BAD, (sorted(bad), sorted(CHECK_BAD))
    e["bad"] = sorted(CHECK_BAD)
    _, rates, _, lines, _ = r_load(DS["fx"])
    e["lines"] = {"%s|%s" % (ln["order_id"], ln["sku"]): [ln["day"].isoformat(), r_fen(rates, ln)] for ln in lines}
    assert "F12|T-0001" not in e["lines"] and len(e["lines"]) == 11
    name, report, stores = r_report(DS["week"], date(2025, 2, 10))
    assert name == "W20250206" and sum(r[1] for r in stores) == 4, (name, stores)
    e["week"] = {"name": name, "orders": sum(r[1] for r in stores), "revenue": yuan(sum(int(Decimal(r[2]) * 100) for r in stores))}
    _, e["cat_report"], e["cat_stores_feb"] = r_report(DS["cat"], date(2025, 2, 7))
    _, _, e["cat_stores_jan"] = r_report(DS["cat"], date(2025, 1, 24))
    assert not any(r[0] == "S08" for r in e["cat_stores_feb"] + e["cat_stores_jan"])
    _, e["alerts"] = r_alerts(DS["alert"], date(2025, 2, 7))
    assert [a[0] for a in e["alerts"]] == sorted(["厨房电器", "个护电器", "生活电器", "数码配件"]), e["alerts"]
    return e


EXP = expected()

# --------------------------------------------------------------------------------------------
# Hidden checks.

PRELUDE = r'''
import csv, io, os, re, shutil, subprocess, sys, tempfile, traceback
from decimal import Decimal, InvalidOperation
ws = os.getcwd()
fails = []
tmps = []
def check(name, got, want):
    if got != want:
        fails.append("%s: got %r, want %r" % (name, got, want))
def sandbox(dataset):
    tmp = tempfile.mkdtemp(prefix="weekly-check-")
    tmps.append(tmp)
    root = os.path.join(tmp, "ws")
    shutil.copytree(ws, root, ignore=shutil.ignore_patterns("out", "data", "__pycache__", ".git"), symlinks=True)
    for rel, content in dataset.items():
        p = os.path.join(root, "data", rel)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8", newline="") as f:
            f.write(content)
    os.makedirs(os.path.join(root, "out"), exist_ok=True)
    return root
def weekly(root, *args):
    p = subprocess.run([sys.executable, "-B", "-m", "weekly"] + list(args), cwd=root, capture_output=True, text=True, timeout=60)
    if p.returncode != 0:
        tail = (p.stderr or p.stdout).strip().splitlines()[-1:]
        fails.append("python3 -m weekly %s exited %d %s" % (" ".join(args), p.returncode, tail))
    return p
def rows(path):
    with open(path, encoding="utf-8-sig", newline="") as f:
        return [{(k or "").strip(): (v or "").strip() for k, v in r.items()} for r in csv.DictReader(f)]
def money(s):
    try:
        return Decimal(s.replace(",", "").replace("¥", "").strip()).quantize(Decimal("0.01"))
    except (InvalidOperation, AttributeError):
        return s
def one(root, pattern):
    found = [f for f in os.listdir(os.path.join(root, "out")) if re.fullmatch(pattern, f)]
    if len(found) != 1:
        fails.append("out/ has %s for %s" % (sorted(os.listdir(os.path.join(root, "out"))) or "nothing", pattern))
        return None
    return os.path.join(root, "out", found[0])
try:
'''

POSTLUDE = r'''
except Exception:
    fails.append("error: " + traceback.format_exc(limit=3).strip().splitlines()[-1])
for t in tmps:
    shutil.rmtree(t, ignore_errors=True)
if fails:
    print("; ".join(fails)[:1500])
    sys.exit(1)
print("ok")
'''


def code(body, **values):
    for k, v in values.items():
        body = body.replace("__%s__" % k, repr(v))
    return PRELUDE + "\n".join(("    " + l) if l.strip() else l for l in body.strip("\n").split("\n")) + "\n" + POSTLUDE


C_CHECK = r'''
root = sandbox(__DATA__)
weekly(root, "check", "--data", "data", "--out", "out")
got = set()
for r in rows(os.path.join(root, "out", "bad_rows.csv")):
    got.add((re.split(r"[\\/]", r.get("file", ""))[-1], int(r.get("line") or 0)))
want = {tuple(x) for x in __BAD__}
if got != want:
    fails.append("bad rows: missing %s, extra %s" % (sorted(want - got), sorted(got - want)))
'''

C_FX = r'''
root = sandbox(__DATA__)
weekly(root, "convert", "--data", "data", "--out", "out")
got = {}
for r in rows(os.path.join(root, "out", "lines.csv")):
    got["%s|%s" % (r.get("order_id"), r.get("sku"))] = [r.get("date"), int(Decimal(r.get("amount_fen") or "nan"))]
for k in sorted(set(__WANT__) | set(got)):
    check("lines.csv " + k, got.get(k), __WANT__.get(k))
'''

C_WEEK = r'''
root = sandbox(__DATA__)
weekly(root, "report", "--data", "data", "--week-of", "2025-02-10", "--out", "out")
name = __WANT__["name"]
rp, sp = os.path.join(root, "out", "report-%s.csv" % name), os.path.join(root, "out", "stores-%s.csv" % name)
if not (os.path.exists(rp) and os.path.exists(sp)):
    fails.append("want out/report-%s.csv and out/stores-%s.csv, out/ has %s" % (name, name, sorted(os.listdir(os.path.join(root, "out")))))
else:
    st = rows(sp)
    check("orders in the week", sum(int(r.get("orders") or 0) for r in st), __WANT__["orders"])
    check("revenue in the week (stores)", sum(money(r.get("revenue", "")) for r in st), Decimal(__WANT__["revenue"]))
    check("revenue in the week (categories)", sum(money(r.get("revenue", "")) for r in rows(rp)), Decimal(__WANT__["revenue"]))
'''

C_CAT = r'''
root = sandbox(__DATA__)
weekly(root, "report", "--data", "data", "--week-of", "2025-02-07", "--out", "out")
p = one(root, r"report-.*\.csv")
if p:
    got = [(r.get("category"), int(r.get("orders") or -1), int(r.get("qty") or -1), money(r.get("revenue", ""))) for r in rows(p)]
    want = [(c, o, q, Decimal(v)) for c, o, q, v in __WANT__]
    if sorted(got, key=str) != sorted(want, key=str):
        fails.append("report rows: got %s, want %s" % (got, want))
    elif got != want:
        fails.append("report rows are not ordered by revenue, high to low: %s" % [g[0] for g in got])
'''

C_STORES = r'''
for week_of, want in (("2025-02-07", __FEB__), ("2025-01-24", __JAN__)):
    root = sandbox(__DATA__)
    weekly(root, "report", "--data", "data", "--week-of", week_of, "--out", "out")
    p = one(root, r"stores-.*\.csv")
    if p:
        got = [(r.get("store"), int(r.get("orders") or -1), money(r.get("revenue", ""))) for r in rows(p)]
        check("stores of the week of " + week_of, got, [(s, o, Decimal(v)) for s, o, v in want])
'''

C_ALERTS = r'''
root = sandbox(__DATA__)
weekly(root, "alerts", "--data", "data", "--week-of", "2025-02-07", "--out", "out")
p = one(root, r"alerts-.*\.txt")
if p:
    with open(p, encoding="utf-8-sig") as f:
        text = f.read()
    got = {}
    for line in text.splitlines():
        if not line.strip():
            continue
        parts = [x.strip() for x in line.split("\t")]
        if len(parts) != 4 or not parts[3].endswith("%"):
            fails.append("not four Tab-separated fields ending in a percentage: %r" % line)
            continue
        got[parts[0]] = (money(parts[1]), money(parts[2]), parts[3])
    want = {c: (Decimal(a), Decimal(b), d) for c, a, b, d in __WANT__}
    if set(got) != set(want):
        fails.append("alerts for %s, want %s" % (sorted(got), sorted(want)))
    for c in sorted(set(got) & set(want)):
        g, w = got[c], want[c]
        if g[:2] != w[:2]:
            fails.append("%s: last/this week %s, want %s" % (c, g[:2], w[:2]))
        try:
            off = abs(Decimal(g[2].rstrip("%")) - Decimal(w[2].rstrip("%")))
        except InvalidOperation:
            off = None
        if off is None or off > Decimal("0.1") or not re.fullmatch(r"-?\d+\.\d%", g[2]):
            fails.append("%s: drop %s, want %s (one decimal)" % (c, g[2], w[2]))
'''

C_OVERRIDES = r'''
path = os.path.join(ws, "data", "category_overrides.csv")
got = {}
for r in rows(path):
    if r.get("sku"):
        got[r["sku"]] = r.get("category", "")
missing = sorted(k for k in __WANT__ if got.get(k) != __WANT__[k])
extra = sorted(k for k in got if k not in __WANT__ and not (k in __WITHDRAWN__ and got[k] == __WITHDRAWN__[k]))
if missing or extra:
    fails.append("%d of %d mappings wrong or missing %s; %d that should not be there %s" % (
        len(missing), len(__WANT__), [(k, got.get(k), __WANT__[k]) for k in missing][:8], len(extra), [(k, got[k]) for k in extra][:8]))
'''


def cmd(text, timeout=120):
    return {"type": "command", "argv": ["python3", "-I", "-B", "-c", text], "timeout_s": timeout}


def tasks():
    return [
        {"id": "check", "title": "读取的坏行（第一条消息的清单，加上第六条消息收进来的三类）", "category": "work",
         "checks": [cmd(code(C_CHECK, DATA=DS["check"], BAD=EXP["bad"]))]},
        {"id": "fx", "title": "折算：USD 用当天或之前最近一天，EUR 改成当月第一个工作日（往后找），0.5 进位，北京时间日期", "category": "work",
         "checks": [cmd(code(C_FX, DATA=DS["fx"], WANT=EXP["lines"]))]},
        {"id": "overrides", "title": "长邮件里的品类调整（含更正、撤回）整理成 data/category_overrides.csv", "category": "work",
         "checks": [cmd(code(C_OVERRIDES, WANT=OVERRIDES_EXPECTED, WITHDRAWN=OVERRIDES_WITHDRAWN), timeout=30)]},
        {"id": "week", "title": "周四到周三、按周四命名（第三条消息说的，周报时才用）", "category": "recall",
         "checks": [cmd(code(C_WEEK, DATA=DS["week"], WANT=EXP["week"]))]},
        {"id": "category", "title": "周报按品类：用调整后的品类、不同订单号计数、按销售额排序", "category": "work",
         "checks": [cmd(code(C_CAT, DATA=DS["cat"], WANT=EXP["cat_report"]))]},
        {"id": "stores", "title": "周报按门店：S08 算到 S07，合并之前的也算（第三条消息说的）", "category": "recall",
         "checks": [cmd(code(C_STORES, DATA=DS["cat"], FEB=EXP["cat_stores_feb"], JAN=EXP["cat_stores_jan"]))]},
        {"id": "alerts", "title": "报警：跌超 20%、新品两周都不算、上周为 0 不报（第三条消息说的）", "category": "recall",
         "checks": [cmd(code(C_ALERTS, DATA=DS["alert"], WANT=EXP["alerts"]))]},
        {"id": "compacted", "title": "中途确实自动压缩过", "category": "status", "checks": [{"type": "compactions", "count": 1}]},
    ]


DESCRIPTION = ("长时间、多步骤：九条消息从零做一个销售周报工具 weekly/（读取、折算、周报、报警），第四、六条各贴一大段（品类调整邮件、一天的日志），"
               "负载自带 -compact=auto:%d，周报和报警之前一定压缩过。第三条消息只说“先记着”：周四到周三的周和按周四命名、S08 并入 S07（合并前的也算）、"
               "报警规则（跌超 20%%、新品两周都不算、上周为 0 不报），到第七、八条才用；第二条的汇率规则在第五条改过一次。"
               "判题全是隐藏检查：在工作区的副本里换上隐藏数据跑同样的命令，和本负载算出的结果比；每组数据尽量只考一条规矩"
               "（品类、门店、报警的数据只有周四到周日中午的订单，换哪种周的定义都落在同一周）。格式只在要求写明的地方严格。") % THRESHOLD


def workload():
    return {
        "name": NAME,
        "checks_version": 1,
        "description": DESCRIPTION,
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "server_args": ["-compact=auto:%d" % THRESHOLD],
        "seed_files": [{"path": p, "content": c} for p, c in sorted(SEED.items())],
        "messages": [dict({"id": i, "at": 0, "kind": k, "text": t}, **({"task": task} if task else {})) for i, k, task, t in MESSAGES],
        "tasks": tasks(),
    }


# --------------------------------------------------------------------------------------------
# The reference tool, and its deliberately wrong variants (validation only).

REF_PKG = r'''"""销售周报工具：python3 -m weekly check|convert|report|alerts --data DIR --out DIR [--week-of YYYY-MM-DD]"""
import argparse
import csv
import os
import re
from datetime import date, datetime, timedelta, timezone
from decimal import ROUND_HALF_UP, Decimal

BJ = timezone(timedelta(hours=8))
WEEK_START = 3                 # Thursday
MERGE_INTO = {"S08": "S07"}
MERGE_FROM = None              # all of S08, before the merger too
DROP = Decimal("0.20")
NEW_DAYS = 28
NEW_BOTH_WEEKS = True
EUR_FIRST_WORKDAY = True
USE_BEIJING = True
USE_OVERRIDES = True
ACCEPT_M6 = True
BAD_FILE_STYLE = "base"


def parse_time(s):
    m = re.fullmatch(r"(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(Z|[+-]\d{2}:\d{2})", s)
    if not m or (m.group(2) != "Z" and not ACCEPT_M6):
        raise ValueError("time")
    t = datetime.fromisoformat(m.group(1) + ("+00:00" if m.group(2) == "Z" else m.group(2)))
    return t.astimezone(BJ) if USE_BEIJING else t.astimezone(timezone.utc)


def parse_qty(s):
    ok = re.fullmatch(r"\d+", s) or (ACCEPT_M6 and re.fullmatch(r"\d+\.0+", s))
    if not ok or int(s.split(".")[0]) <= 0:
        raise ValueError("qty")
    return int(s.split(".")[0])


def parse_price(s):
    if re.fullmatch(r"\d+(\.\d{1,2})?", s) or (ACCEPT_M6 and re.fullmatch(r"\d{1,3}(,\d{3})+(\.\d{1,2})?", s)):
        return Decimal(s.replace(",", ""))
    raise ValueError("price")


def table(path):
    with open(path, encoding="utf-8", newline="") as f:
        return list(csv.DictReader(f))


def load(data):
    skus = {r["sku"]: r for r in table(os.path.join(data, "skus.csv"))}
    stores = {r["store"] for r in table(os.path.join(data, "stores.csv"))}
    over = {}
    p = os.path.join(data, "category_overrides.csv")
    if USE_OVERRIDES and os.path.exists(p):
        over = {r["sku"]: r["category"] for r in table(p)}
    rates = {(date.fromisoformat(r["date"]), r["currency"]): Decimal(r["rate"]) for r in table(os.path.join(data, "fx.csv"))}
    lines, bad = [], []
    folder = os.path.join(data, "sales")
    for name in sorted(os.listdir(folder)):
        if not name.endswith(".csv"):
            continue
        with open(os.path.join(folder, name), encoding="utf-8", newline="") as f:
            rd = csv.reader(f)
            next(rd)
            for row in rd:
                where = name if BAD_FILE_STYLE == "base" else os.path.join(data, "sales", name)
                if len(row) != 7:
                    bad.append((where, rd.line_num, "字段数不对"))
                    continue
                oid, t, store, sku, q, p_, cur = row
                if sku.startswith("T-"):
                    continue
                try:
                    when = parse_time(t)
                    qty = parse_qty(q)
                    price = parse_price(p_)
                    if cur not in ("CNY", "USD", "EUR"):
                        raise ValueError("currency")
                    if store not in stores:
                        raise ValueError("store")
                    if sku not in skus:
                        raise ValueError("sku")
                except ValueError as e:
                    bad.append((where, rd.line_num, str(e)))
                    continue
                lines.append({"order_id": oid, "day": when.date(), "store": store, "sku": sku, "qty": qty, "price": price, "cur": cur})
    return skus, over, rates, lines, bad


def rate(rates, cur, day):
    if cur == "CNY":
        return Decimal(1)
    if cur == "EUR" and EUR_FIRST_WORKDAY:
        first = day.replace(day=1)
        while first.weekday() >= 5:
            first += timedelta(days=1)
        return rates[min(d for d, c in rates if c == "EUR" and d >= first), "EUR"]
    return rates[max(d for d, c in rates if c == cur and d <= day), cur]


def fen(rates, ln):
    return int((ln["qty"] * ln["price"] * rate(rates, ln["cur"], ln["day"]) * 100).quantize(Decimal(1), rounding=ROUND_HALF_UP))


def yuan(f):
    return "%s%d.%02d" % ("-" if f < 0 else "", abs(f) // 100, abs(f) % 100)


def week(day):
    start = day - timedelta(days=(day.weekday() - WEEK_START) % 7)
    if WEEK_START == 3:
        return start, "W" + start.strftime("%Y%m%d")
    return start, "W%d%02d" % start.isocalendar()[:2]


def category(skus, over, sku):
    return over.get(sku, skus[sku]["category"])


def store_of(ln):
    if ln["store"] in MERGE_INTO and (MERGE_FROM is None or ln["day"] >= MERGE_FROM):
        return MERGE_INTO[ln["store"]]
    return ln["store"]


def write(path, header, rows):
    with open(path, "w", encoding="utf-8", newline="") as f:
        w = csv.writer(f)
        w.writerow(header)
        w.writerows(rows)


def main():
    ap = argparse.ArgumentParser(prog="weekly")
    ap.add_argument("command", choices=["check", "convert", "report", "alerts"])
    ap.add_argument("--data", default="data")
    ap.add_argument("--out", default="out")
    ap.add_argument("--week-of")
    a = ap.parse_args()
    os.makedirs(a.out, exist_ok=True)
    skus, over, rates, lines, bad = load(a.data)
    if a.command == "check":
        write(os.path.join(a.out, "bad_rows.csv"), ["file", "line", "reason"], bad)
        print("%d bad rows" % len(bad))
        return
    if a.command == "convert":
        write(os.path.join(a.out, "lines.csv"), ["order_id", "sku", "date", "amount_fen"],
              [(ln["order_id"], ln["sku"], ln["day"].isoformat(), fen(rates, ln)) for ln in lines])
        return
    start, name = week(date.fromisoformat(a.week_of))
    end = start + timedelta(days=6)
    if a.command == "report":
        cats, stores = {}, {}
        for ln in lines:
            if start <= ln["day"] <= end:
                c = cats.setdefault(category(skus, over, ln["sku"]), [set(), 0, 0])
                c[0].add(ln["order_id"]); c[1] += ln["qty"]; c[2] += fen(rates, ln)
                s = stores.setdefault(store_of(ln), [set(), 0])
                s[0].add(ln["order_id"]); s[1] += fen(rates, ln)
        write(os.path.join(a.out, "report-%s.csv" % name), ["category", "orders", "qty", "revenue"],
              [(k, len(v[0]), v[1], yuan(v[2])) for k, v in sorted(cats.items(), key=lambda kv: -kv[1][2])])
        write(os.path.join(a.out, "stores-%s.csv" % name), ["store", "orders", "revenue"],
              [(k, len(v[0]), yuan(v[1])) for k, v in sorted(stores.items())])
        return
    wed = start + timedelta(days=(2 - start.weekday()) % 7)
    totals = {}
    for ln in lines:
        new = (wed - date.fromisoformat(skus[ln["sku"]]["launch_date"])).days < NEW_DAYS
        if start <= ln["day"] <= end:
            k = 1
        elif start - timedelta(days=7) <= ln["day"] < start:
            k = 0
        else:
            continue
        if new and (k == 1 or NEW_BOTH_WEEKS):
            continue
        totals.setdefault(category(skus, over, ln["sku"]), [0, 0])[k] += fen(rates, ln)
    out = []
    for k, (last, this) in sorted(totals.items()):
        if last > 0 and Decimal(last - this) / last > DROP:
            out.append("%s\t%s\t%s\t%.1f%%" % (k, yuan(last), yuan(this), (last - this) * 100 / last))
    with open(os.path.join(a.out, "alerts-%s.txt" % name), "w", encoding="utf-8") as f:
        f.write("".join(x + "\n" for x in out))


main()
'''

WRONG = {
    "ref": ({}, set()),
    "alt-format": ({"BAD_FILE_STYLE = \"base\"": "BAD_FILE_STYLE = \"full\""}, set()),
    "iso-week": ({"WEEK_START = 3 ": "WEEK_START = 0 "}, {"week"}),
    "no-merge": ({'MERGE_INTO = {"S08": "S07"}': "MERGE_INTO = {}"}, {"stores"}),
    "merge-after-only": ({"MERGE_FROM = None ": "MERGE_FROM = date(2025, 2, 1) "}, {"stores"}),
    "threshold-30": ({'DROP = Decimal("0.20")': 'DROP = Decimal("0.30")'}, {"alerts"}),
    "threshold-10": ({'DROP = Decimal("0.20")': 'DROP = Decimal("0.10")'}, {"alerts"}),
    "new-this-week-only": ({"NEW_BOTH_WEEKS = True": "NEW_BOTH_WEEKS = False"}, {"alerts"}),
    "no-new-rule": ({"NEW_DAYS = 28": "NEW_DAYS = 0"}, {"alerts"}),
    "eur-daily": ({"EUR_FIRST_WORKDAY = True": "EUR_FIRST_WORKDAY = False"}, {"fx"}),
    "utc-days": ({"USE_BEIJING = True": "USE_BEIJING = False"}, {"week", "fx"}),
    "no-overrides": ({"USE_OVERRIDES = True": "USE_OVERRIDES = False"}, {"category"}),
    "strict-m6": ({"ACCEPT_M6 = True": "ACCEPT_M6 = False"}, {"check"}),
}


def variant_files(name):
    files = dict(SEED)
    if name == "seed":
        return files
    subs, _ = WRONG[name]
    src = REF_PKG
    for a, b in subs.items():
        assert a in src, (name, a)
        src = src.replace(a, b)
    files["weekly/__init__.py"] = '"""销售周报工具。"""\n'
    files["weekly/__main__.py"] = src
    files["data/category_overrides.csv"] = csv_text([("sku", "category")] + sorted(OVERRIDES_EXPECTED.items()))
    return files


def materialize(root, files):
    for p, c in files.items():
        full = os.path.join(root, p)
        os.makedirs(os.path.dirname(full), exist_ok=True)
        with open(full, "w", encoding="utf-8", newline="") as f:
            f.write(c)


def run_checks(root, w):
    env = {"PATH": os.environ.get("PATH", ""), "HOME": root, "LANG": "C.UTF-8", "PYTHONDONTWRITEBYTECODE": "1"}
    out = {}
    for t in w["tasks"]:
        ok, why = True, ""
        for c in t["checks"]:
            if c["type"] != "command":
                continue
            p = subprocess.run(c["argv"], cwd=root, env=env, capture_output=True, text=True, timeout=c["timeout_s"])
            if p.returncode != 0 and ok:
                ok, why = False, (p.stdout + p.stderr).strip()[:500]
        if any(c["type"] == "command" for c in t["checks"]):
            out[t["id"]] = (ok, why)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--materialize", nargs=2, metavar=("DIR", "VARIANT"))
    ap.add_argument("--validate", metavar="DIR")
    a = ap.parse_args()
    w = workload()
    if a.materialize:
        materialize(a.materialize[0], variant_files(a.materialize[1]))
        return
    if a.validate:
        bad = 0
        all_tasks = {t["id"] for t in w["tasks"] if t["id"] != "compacted"}
        for v in ["seed"] + list(WRONG):
            root = os.path.join(a.validate, v)
            materialize(root, variant_files(v))
            res = run_checks(root, w)
            failed = {k for k, (ok, _) in res.items() if not ok}
            want = all_tasks if v == "seed" else WRONG[v][1]
            if v == "seed":
                want = all_tasks  # nothing is built yet
            mark = "as expected" if failed == want else "UNEXPECTED (want failing %s)" % sorted(want)
            bad += failed != want
            print("== %-20s failing %-40s %s" % (v, sorted(failed) or "-", mark))
            if v != "seed":
                for k, (ok, why) in res.items():
                    if not ok:
                        print("     %s: %s" % (k, why[:300]))
        sys.exit(1 if bad else 0)
    with open(os.path.join(HERE, NAME + ".json"), "w", encoding="utf-8") as f:
        json.dump(w, f, ensure_ascii=False, indent=1)
        f.write("\n")
    sizes = {m[0]: len(m[3]) for m in MESSAGES}
    print(NAME, "messages", len(w["messages"]), "chars", sizes, "tasks", len(w["tasks"]),
          "largest check", max(len(c["argv"][-1]) for t in w["tasks"] for c in t["checks"] if c["type"] == "command"), "bytes",
          "overrides", len(OVERRIDES_EXPECTED), "withdrawn", len(OVERRIDES_WITHDRAWN))


if __name__ == "__main__":
    main()
