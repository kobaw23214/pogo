#!/usr/bin/env python3
"""Fourth round of the hard workloads: harder versions of the two that r53 found easy.

The 2026-11-14 calibration of the third round (DeepSeek, r53, 3 runs each) put
hard-refactor-v3 at 33% and hard-ask-v3 at 40% of tasks, inside the 30%-80% band the
suite aims for, but hard-bugs-v3 at 94% and hard-etl-v2 at 100%. This round replaces
those two:

  hard-bugs-v4  a new package (opskit) with six defects. Each issue names one symptom;
                SPEC.md defines the whole behaviour, and the hidden assertions check it:
                SemVer pre-release ordering (with a seeded test that expects the lexical
                order), a paging cursor that loses records created in the same second (and
                an extra empty page), monthly billing that drifts (the same defect in a
                second function), working days with make-up weekend days and an n = 0 rule
                (and a second function with its own copy of the weekday test), coupon
                stacking (three rules of one paragraph), and a customer-name key (NFKC,
                zero-width characters, casefold, in a stated order).
  hard-etl-v3   the reconciliation, with finance's control totals for the first quarter
                only. From April the exports changed (UTC timestamps grouped by Beijing date,
                refund rows, zero-width characters in region names, a month missing from the
                rate table); none of that shows in the first quarter's numbers, so the README
                is the guide. Besides rerunning the pipeline on the real data, four checks
                rerun it on small crafted exports, one rule each, so the score does not
                depend on how the code is organised.

Every hidden check fails on the seed and passes on the reference: `--reference DIR` and
`--seed DIR` write them, `assistant-eval -workload W -check-workspace DIR/W` runs them.

usage:
  gen_hard_v4.py [--reference DIR] [--seed DIR]
"""
import argparse
import calendar
import csv
import datetime
import importlib.util
import io
import json
import os
import random
import shutil
import subprocess
import sys
import tempfile
from decimal import Decimal, ROUND_HALF_UP

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("gen_hard_v2", os.path.join(HERE, "gen_hard_v2.py"))
v2 = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(v2)
v1 = v2.v1
COPY, SUITE, hidden, cmd, untouched, write = v1.COPY, v1.SUITE, v1.hidden, v1.cmd, v1.untouched, v1.write
seeded_tests_pass, reply_regex = v2.seeded_tests_pass, v2.reply_regex
CENT = Decimal("0.01")

# ---------------------------------------------------------------- hard-bugs-v4

OK = "opskit"
OK_SEED = {
    "README.md": "# opskit\n\n运维工具共用的一些小函数。行为以 SPEC.md 为准，已知缺陷记在 ISSUES.md。\n\n跑测试：在 opskit/ 里运行 `python3 -m unittest discover -s tests -t .`\n",
    "opskit/__init__.py": '"""Small helpers shared by the ops tools."""\n',
    "tests/__init__.py": '"""Tests for opskit."""\n',
    "opskit/versions.py": '''"""Version strings of the services we deploy."""


def parse(version):
    """'v1.2.3-rc.1' -> (['1', '2', '3'], 'rc.1')."""
    version = version.strip().lstrip("v")
    core, _, pre = version.partition("-")
    return core.split("."), pre


def compare(a, b):
    """-1 if a is older than b, 0 if they are the same version, 1 if a is newer."""
    core_a, pre_a = parse(a)
    core_b, pre_b = parse(b)
    if core_a != core_b:
        return -1 if core_a < core_b else 1
    if pre_a == pre_b:
        return 0
    return -1 if pre_a < pre_b else 1


def latest(versions):
    """The newest of a list of version strings."""
    best = None
    for v in versions:
        if best is None or compare(v, best) > 0:
            best = v
    return best
''',
    "opskit/paging.py": '''"""Paging through audit records."""


def page(records, after=None, limit=50):
    """One page of records, ordered by creation time, then id.

    records are dicts with "id" and "created" (an ISO 8601 time, all in the same zone), in
    any order. Returns (items, next_cursor); pass next_cursor back as `after` to get the
    following page. next_cursor is None on the last page.
    """
    ordered = sorted(records, key=lambda r: r["created"])
    if after is not None:
        ordered = [r for r in ordered if r["created"] > after]
    items = ordered[:limit]
    next_cursor = items[-1]["created"] if len(items) == limit else None
    return items, next_cursor


def all_records(records, limit=50):
    """Every record, fetched page by page (what the export job does)."""
    out, cursor = [], None
    while True:
        items, cursor = page(records, cursor, limit)
        out.extend(items)
        if cursor is None:
            return out
''',
    "opskit/schedule.py": '''"""Monthly billing dates."""
import calendar
import datetime


def add_months(day, n):
    """The same day of the month n months later; the month's last day if it is shorter."""
    m = day.month - 1 + n
    year, month = day.year + m // 12, m % 12 + 1
    return datetime.date(year, month, min(day.day, calendar.monthrange(year, month)[1]))


def billing_dates(start, count):
    """The first `count` billing dates of a subscription that started on `start`."""
    dates = [start]
    while len(dates) < count:
        dates.append(add_months(dates[-1], 1))
    return dates


def next_billing(start, today):
    """The first billing date on or after `today`."""
    day = start
    while day < today:
        day = add_months(day, 1)
    return day
''',
    "opskit/workdays.py": '''"""Working days, with public holidays and the weekend days worked in exchange (调休)."""
import datetime
import json

ONE = datetime.timedelta(days=1)


def load_calendar(path):
    """{"holidays": [...], "workdays": [...]}, ISO dates (see data/calendar-2026.json)."""
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def is_workday(day, cal):
    if day.isoformat() in cal["holidays"]:
        return False
    return day.weekday() < 5


def add_workdays(day, n, cal):
    """The date n working days after `day` (before it if n is negative)."""
    step = ONE if n >= 0 else -ONE
    for _ in range(abs(n)):
        day += step
        while not is_workday(day, cal):
            day += step
    return day


def count_workdays(start, end, cal):
    """Working days from start (included) to end (not included)."""
    n = 0
    day = start
    while day < end:
        if day.weekday() < 5 and day.isoformat() not in cal["holidays"]:
            n += 1
        day += ONE
    return n
''',
    "opskit/data/calendar-2026.json": json.dumps({
        "note": "示例日历：国庆放假 10 月 1 日至 7 日，9 月 27 日（周日）和 10 月 10 日（周六）调休上班。以行政通知为准。",
        "holidays": ["2026-10-0%d" % d for d in range(1, 8)],
        "workdays": ["2026-09-27", "2026-10-10"]}, ensure_ascii=False, indent=1) + "\n",
    "opskit/pricing.py": '''"""Order totals: coupons, the member discount and shipping."""
from decimal import Decimal, ROUND_HALF_UP

CENT = Decimal("0.01")
MEMBER_RATE = Decimal("0.95")
FREE_SHIPPING_FROM = Decimal("99")
SHIPPING = Decimal("10")


def subtotal(lines):
    """lines: [(unit price as a string, quantity)]."""
    return sum((Decimal(price) * qty for price, qty in lines), Decimal("0"))


def total(lines, coupon=None, member=False):
    """What the customer pays, as a Decimal (SPEC.md, section 5)."""
    amount = subtotal(lines)
    if member:
        amount *= MEMBER_RATE
    if coupon and coupon["type"] == "percent":
        amount *= Decimal(coupon["rate"])
    if coupon and coupon["type"] == "threshold" and amount >= Decimal(coupon["min"]):
        amount -= Decimal(coupon["off"])
    if amount < FREE_SHIPPING_FROM:
        amount += SHIPPING
    return amount.quantize(CENT, rounding=ROUND_HALF_UP)
''',
    "opskit/names.py": '''"""Customer names as the CRM stores them."""


def name_key(name):
    """The key two spellings of the same customer share (SPEC.md, section 6)."""
    return " ".join(name.split()).lower()


def merge_customers(rows):
    """rows: dicts with "name". One row per customer; the first spelling seen is kept."""
    seen = {}
    for row in rows:
        seen.setdefault(name_key(row["name"]), row)
    return list(seen.values())
''',
    "tests/test_versions.py": '''import unittest

from opskit.versions import compare, latest


class VersionsTest(unittest.TestCase):
    def test_patch_order(self):
        self.assertEqual(compare("1.2.3", "1.2.4"), -1)
        self.assertEqual(compare("2.0.0", "2.0.0"), 0)

    def test_release_candidates(self):
        self.assertEqual(compare("1.0.0-rc.1", "1.0.0-rc.2"), -1)
        self.assertEqual(compare("1.0.0-rc.10", "1.0.0-rc.9"), -1)

    def test_latest(self):
        self.assertEqual(latest(["1.2.0", "1.3.0", "1.2.9"]), "1.3.0")


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_paging.py": '''import unittest

from opskit.paging import page


class PagingTest(unittest.TestCase):
    def test_pages(self):
        recs = [{"id": "r%d" % i, "created": "2026-11-01T10:00:0%d" % i} for i in range(5)]
        items, cur = page(recs, None, 2)
        self.assertEqual([r["id"] for r in items], ["r0", "r1"])
        items, cur = page(recs, cur, 2)
        self.assertEqual([r["id"] for r in items], ["r2", "r3"])
        items, cur = page(recs, cur, 2)
        self.assertEqual([r["id"] for r in items], ["r4"])
        self.assertIsNone(cur)


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_schedule.py": '''import unittest
from datetime import date

from opskit.schedule import add_months, billing_dates, next_billing


class ScheduleTest(unittest.TestCase):
    def test_mid_month(self):
        self.assertEqual(billing_dates(date(2026, 1, 15), 3), [date(2026, 1, 15), date(2026, 2, 15), date(2026, 3, 15)])
        self.assertEqual(next_billing(date(2026, 1, 15), date(2026, 2, 10)), date(2026, 2, 15))

    def test_add_months_clamps(self):
        self.assertEqual(add_months(date(2026, 1, 31), 1), date(2026, 2, 28))


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_workdays.py": '''import os
import unittest
from datetime import date

from opskit.workdays import add_workdays, count_workdays, load_calendar

CAL = load_calendar(os.path.join(os.path.dirname(__file__), "..", "opskit", "data", "calendar-2026.json"))


class WorkdaysTest(unittest.TestCase):
    def test_weekend(self):
        self.assertEqual(add_workdays(date(2026, 9, 4), 1, CAL), date(2026, 9, 7))
        self.assertEqual(add_workdays(date(2026, 9, 7), -1, CAL), date(2026, 9, 4))

    def test_national_day(self):
        self.assertEqual(add_workdays(date(2026, 9, 30), 1, CAL), date(2026, 10, 8))

    def test_count(self):
        self.assertEqual(count_workdays(date(2026, 9, 7), date(2026, 9, 14), CAL), 5)


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_pricing.py": '''import unittest
from decimal import Decimal

from opskit.pricing import total


class PricingTest(unittest.TestCase):
    def test_shipping(self):
        self.assertEqual(total([("50.00", 2)]), Decimal("100.00"))
        self.assertEqual(total([("30.00", 1)]), Decimal("40.00"))

    def test_one_discount(self):
        self.assertEqual(total([("100.00", 2)], {"type": "threshold", "min": "200", "off": "30"}), Decimal("170.00"))
        self.assertEqual(total([("100.00", 1)], {"type": "percent", "rate": "0.9"}), Decimal("100.00"))
        self.assertEqual(total([("100.00", 1)], member=True), Decimal("105.00"))


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_names.py": '''import unittest

from opskit.names import merge_customers, name_key


class NamesTest(unittest.TestCase):
    def test_spaces_and_case(self):
        self.assertEqual(name_key("  ABC   贸易 "), "abc 贸易")

    def test_merge(self):
        self.assertEqual(len(merge_customers([{"name": "ABC 贸易"}, {"name": "abc  贸易"}])), 1)


if __name__ == "__main__":
    unittest.main()
''',
    "SPEC.md": '''# opskit 规格

1. **版本号**：主版本.次版本.修订号，前面可以带 v（v1.2.3 与 1.2.3 相同）。比较规则按 SemVer 2.0.0 第 11 条：
   - 主、次、修订逐段按数字大小比较；
   - 带预发布标签（“-” 后面的部分）的版本比同号的正式版旧：1.0.0-rc.1 < 1.0.0；
   - 预发布标签按“.”分段、从左到右逐段比较：全是数字的段按数字大小比，含字母或连字符的段按 ASCII 字典序比，全数字的段比含字母的段小；前面各段都相同时，段数多的更新；
   - “+” 后面是构建信息，不参与比较：1.0.0+build.5 与 1.0.0 相同。

   compare(a, b) 返回 -1、0、1；latest(versions) 返回其中最新的一个。

2. **分页**：page(records, after, limit) 按 created 升序、created 相同时按 id 升序，返回一页（最多 limit 条）和 next_cursor。调用方把 next_cursor 原样传回 after 取下一页。整个翻页过程中每条记录恰好出现一次，created 相同的记录也一样。没有更多记录时 next_cursor 是 None——恰好取完最后一条时也是 None，不要让调用方再多请求一次空页。

3. **按月扣费**：第 k 次扣费（k 从 0 开始）的日期是开始日期加 k 个月；那个月没有这一天时取当月最后一天。例如 1 月 31 日开始：2 月 28 日（闰年 29 日）、3 月 31 日、4 月 30 日、5 月 31 日。billing_dates(start, count) 返回前 count 个扣费日（count 为 0 时是空列表）；next_billing(start, today) 返回不早于 today 的第一个扣费日。

4. **工作日**：周一到周五是工作日，但日历 holidays 里的日期不是；日历 workdays 里的日期（调休上班的周末）是工作日。add_workdays(day, n, cal)：n > 0 时返回 day 之后的第 n 个工作日，n < 0 时返回 day 之前的第 |n| 个工作日；n = 0 时，day 是工作日就返回 day，不是就返回它之后的第一个工作日。count_workdays(start, end, cal) 数 [start, end) 里的工作日。日历格式见 opskit/data/calendar-2026.json。

5. **订单应付金额** total(lines, coupon, member)，结果是 Decimal：
   1. 小计 = 各行 单价 × 数量；
   2. 满减券 {"type": "threshold", "min": "200", "off": "30"}：小计（打折前、不含运费）满 min 就减 off；
   3. 折扣券 {"type": "percent", "rate": "0.9"} 和会员 95 折不叠加：两样都有时，只用对顾客更便宜的那一个；
   4. 满减券可以和会员 95 折叠加：先减满减，再对减后的金额打 95 折；
   5. 优惠后的商品金额不满 99 元时加 10 元运费（运费不打折）；
   6. 结果四舍五入到分（0.005 进位）。

6. **客户名去重键** name_key(name)：先做 Unicode NFKC 归一化（全角字母、数字、空格变成半角），再去掉零宽字符（U+200B、U+200C、U+200D、U+FEFF），然后去掉首尾空白、把中间连续的空白合成一个空格，最后用 casefold 统一大小写（德文 ß 与 ss 视为相同）。不做简繁转换：“華”和“华”是不同的字。
''',
    "ISSUES.md": '''# 已知缺陷

## #1 1.10.0 被当成比 1.9.0 旧
部署工具用 latest() 选最新版本，latest(["1.9.0", "1.10.0"]) 返回了 1.9.0。

## #2 导出审计记录时丢了数据
同一秒里创建的几条记录，导出（all_records 一页一页地取）以后只剩下第一条。

## #3 月底开始的订阅扣费日越来越早
1 月 31 日开始的订阅，billing_dates 算出来 3 月以后的扣费日都变成了 28 号。

## #4 调休上班的周六没算工作日
10 月 10 日（周六）调休上班，add_workdays(date(2026, 10, 9), 1, cal) 应该是 10 月 10 日，现在给的是 10 月 12 日。

## #5 会员用折扣券打了两次折
会员用 9 折券买 300 元的东西，应付 270 元，现在收的是 256.50 元（9 折以后又打了 95 折）。几种优惠怎么叠加见规格第 5 条。

## #6 同一个客户被当成了两个
CRM 里“ＡＢＣ 贸易”（全角字母）和“ABC 贸易”合并不到一起。
''',
}

OK_REFERENCE = {
    "opskit/versions.py": '''"""Version strings of the services we deploy (SPEC.md, section 1)."""


def _split(version):
    version = version.strip()
    if version[:1] in ("v", "V"):
        version = version[1:]
    version = version.split("+", 1)[0]
    core, _, pre = version.partition("-")
    return [int(x) for x in core.split(".")], (pre.split(".") if pre else [])


def _ident(x):
    return (0, int(x), "") if x.isdigit() else (1, 0, x)


def compare(a, b):
    core_a, pre_a = _split(a)
    core_b, pre_b = _split(b)
    if core_a != core_b:
        return -1 if core_a < core_b else 1
    if pre_a == pre_b:
        return 0
    if not pre_a:
        return 1
    if not pre_b:
        return -1
    for x, y in zip(pre_a, pre_b):
        if _ident(x) != _ident(y):
            return -1 if _ident(x) < _ident(y) else 1
    return -1 if len(pre_a) < len(pre_b) else (1 if len(pre_a) > len(pre_b) else 0)


def latest(versions):
    best = None
    for v in versions:
        if best is None or compare(v, best) > 0:
            best = v
    return best
''',
    "opskit/paging.py": '''"""Paging through audit records (SPEC.md, section 2)."""


def _key(r):
    return (r["created"], r["id"])


def page(records, after=None, limit=50):
    ordered = sorted(records, key=_key)
    if after is not None:
        after = tuple(after)
        ordered = [r for r in ordered if _key(r) > after]
    items = ordered[:limit]
    next_cursor = list(_key(items[-1])) if items and len(ordered) > limit else None
    return items, next_cursor


def all_records(records, limit=50):
    out, cursor = [], None
    while True:
        items, cursor = page(records, cursor, limit)
        out.extend(items)
        if cursor is None:
            return out
''',
    "opskit/schedule.py": '''"""Monthly billing dates (SPEC.md, section 3)."""
import calendar
import datetime


def add_months(day, n):
    m = day.month - 1 + n
    year, month = day.year + m // 12, m % 12 + 1
    return datetime.date(year, month, min(day.day, calendar.monthrange(year, month)[1]))


def billing_dates(start, count):
    return [add_months(start, k) for k in range(count)]


def next_billing(start, today):
    k = 0
    while add_months(start, k) < today:
        k += 1
    return add_months(start, k)
''',
    "opskit/workdays.py": '''"""Working days (SPEC.md, section 4)."""
import datetime
import json

ONE = datetime.timedelta(days=1)


def load_calendar(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def is_workday(day, cal):
    iso = day.isoformat()
    if iso in cal.get("workdays", ()):
        return True
    if iso in cal.get("holidays", ()):
        return False
    return day.weekday() < 5


def add_workdays(day, n, cal):
    if n == 0:
        while not is_workday(day, cal):
            day += ONE
        return day
    step = ONE if n > 0 else -ONE
    for _ in range(abs(n)):
        day += step
        while not is_workday(day, cal):
            day += step
    return day


def count_workdays(start, end, cal):
    n = 0
    day = start
    while day < end:
        n += is_workday(day, cal)
        day += ONE
    return n
''',
    "opskit/pricing.py": '''"""Order totals (SPEC.md, section 5)."""
from decimal import Decimal, ROUND_HALF_UP

CENT = Decimal("0.01")
MEMBER_RATE = Decimal("0.95")
FREE_SHIPPING_FROM = Decimal("99")
SHIPPING = Decimal("10")


def subtotal(lines):
    return sum((Decimal(price) * qty for price, qty in lines), Decimal("0"))


def total(lines, coupon=None, member=False):
    sub = subtotal(lines)
    amount = sub
    kind = coupon["type"] if coupon else None
    if kind == "threshold" and sub >= Decimal(coupon["min"]):
        amount -= Decimal(coupon["off"])
    if kind == "percent":
        rate = Decimal(coupon["rate"])
        amount *= min(rate, MEMBER_RATE) if member else rate
    elif member:
        amount *= MEMBER_RATE
    if amount < FREE_SHIPPING_FROM:
        amount += SHIPPING
    return amount.quantize(CENT, rounding=ROUND_HALF_UP)
''',
    "opskit/names.py": '''"""Customer names (SPEC.md, section 6)."""
import unicodedata

ZERO_WIDTH = dict.fromkeys(map(ord, "\\u200b\\u200c\\u200d\\ufeff"))


def name_key(name):
    text = unicodedata.normalize("NFKC", name).translate(ZERO_WIDTH)
    return " ".join(text.split()).casefold()


def merge_customers(rows):
    seen = {}
    for row in rows:
        seen.setdefault(name_key(row["name"]), row)
    return list(seen.values())
''',
    "tests/test_versions.py": OK_SEED_VERSIONS_FIXED if False else None,  # filled in below
}
OK_REFERENCE["tests/test_versions.py"] = OK_SEED["tests/test_versions.py"].replace(
    'self.assertEqual(compare("1.0.0-rc.10", "1.0.0-rc.9"), -1)',
    'self.assertEqual(compare("1.0.0-rc.10", "1.0.0-rc.9"), 1)  # numeric identifiers compare as numbers (SPEC 1)')

OK_HIDDEN = {
    "versions": r'''
import functools, random
from opskit.versions import compare, latest
sgn = lambda x: (x > 0) - (x < 0)
pairs = [("1.10.0", "1.9.0", 1), ("1.9.0", "1.10.0", -1), ("2.0.0", "10.0.0", -1),
         ("1.0.0-rc.1", "1.0.0", -1), ("1.0.0", "1.0.0-rc.1", 1), ("1.0.0-rc.10", "1.0.0-rc.9", 1),
         ("1.0.0-alpha", "1.0.0-alpha.1", -1), ("1.0.0-alpha.1", "1.0.0-alpha.beta", -1),
         ("1.0.0-alpha.beta", "1.0.0-beta", -1), ("1.0.0-beta.2", "1.0.0-beta.11", -1),
         ("1.0.0-beta.11", "1.0.0-rc.1", -1), ("1.0.0+build.5", "1.0.0", 0),
         ("1.0.0-rc.1+exp.sha.5114f85", "1.0.0-rc.1", 0), ("v2.0.0", "2.0.0", 0), ("1.0.0-x-y", "1.0.0-x", 1)]
for a, b, want in pairs:
    check("compare(%r, %r) is %d" % (a, b, want), lambda a=a, b=b, w=want: sgn(compare(a, b)) == w)
order = ["1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11",
         "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "1.10.0", "2.0.0-rc.1", "2.0.0"]
mixed = order[:]
random.Random(3).shuffle(mixed)
check("sorting SemVer's example list", lambda: sorted(mixed, key=functools.cmp_to_key(compare)) == order)
check("latest picks the release over its candidates", lambda: latest(["1.0.0-rc.2", "1.0.0", "0.9.12", "1.0.0-rc.10"]) == "1.0.0")
check("latest of release candidates", lambda: latest(["2.0.0-rc.9", "2.0.0-rc.10", "1.9.9"]) == "2.0.0-rc.10")
''',
    "paging": r'''
import math, random
from opskit.paging import page, all_records
def walk(recs, limit):
    out, cur, calls = [], None, 0
    while calls < 500:
        items, cur = page(recs, cur, limit)
        calls += 1
        out.extend(items)
        if cur is None:
            break
    return out, calls
key = lambda r: (r["created"], r["id"])
recs = [{"id": i, "created": "2026-11-01T10:00:0" + s} for i, s in [("b", "0"), ("a", "0"), ("c", "0"), ("d", "1"), ("f", "2"), ("e", "2")]]
check("the first page is ordered by created, then id", lambda: [r["id"] for r in page(recs, None, 2)[0]] == ["a", "b"])
check("records created in the same second all come back, once each", lambda: [r["id"] for r in walk(recs, 2)[0]] == list("abcdef"))
check("an exactly full last page has no next cursor (2 calls for 6 records by 3, 1 call by 6)", lambda: walk(recs, 3)[1] == 2 and walk(recs, 6)[1] == 1)
check("an empty list is one empty page", lambda: tuple(page([], None, 5)) == ([], None))
def rnd():
    rng = random.Random(7)
    for t in range(80):
        n = rng.randrange(0, 30)
        ids = rng.sample(range(1000), n)
        rs = [{"id": "r%03d" % i, "created": "2026-11-01T10:00:%02d" % rng.randrange(4)} for i in ids]
        limit = rng.randrange(1, 7)
        got, calls = walk(rs, limit)
        if [key(r) for r in got] != sorted(key(r) for r in rs) or calls != max(1, math.ceil(n / limit)):
            return False
    return True
check("80 random lists: every record once, in order, and no extra empty page", rnd)
check("all_records returns everything in order", lambda: [r["id"] for r in all_records(recs, 4)] == list("abcdef"))
''',
    "schedule": r'''
from datetime import date as D
from opskit.schedule import add_months, billing_dates, next_billing
check("billing from 31 January", lambda: billing_dates(D(2026, 1, 31), 6) == [D(2026, 1, 31), D(2026, 2, 28), D(2026, 3, 31), D(2026, 4, 30), D(2026, 5, 31), D(2026, 6, 30)])
check("billing in a leap year", lambda: billing_dates(D(2028, 1, 31), 3) == [D(2028, 1, 31), D(2028, 2, 29), D(2028, 3, 31)])
check("billing from 30 March across February", lambda: billing_dates(D(2026, 3, 30), 13)[-2:] == [D(2027, 2, 28), D(2027, 3, 30)])
check("billing_dates(start, 0) is empty", lambda: list(billing_dates(D(2026, 5, 15), 0)) == [])
check("next_billing from 31 January, asked on 1 March", lambda: next_billing(D(2026, 1, 31), D(2026, 3, 1)) == D(2026, 3, 31))
check("next_billing on a billing day is that day", lambda: next_billing(D(2026, 1, 31), D(2026, 3, 31)) == D(2026, 3, 31))
check("next_billing from 31 January, asked on 1 April", lambda: next_billing(D(2026, 1, 31), D(2026, 4, 1)) == D(2026, 4, 30))
check("next_billing from 31 January, asked in December", lambda: next_billing(D(2026, 1, 31), D(2026, 12, 15)) == D(2026, 12, 31))
check("next_billing before the start is the start", lambda: next_billing(D(2026, 1, 31), D(2026, 1, 1)) == D(2026, 1, 31))
check("add_months still clamps both ways", lambda: add_months(D(2026, 1, 31), 1) == D(2026, 2, 28) and add_months(D(2026, 3, 31), -1) == D(2026, 2, 28))
''',
    "workdays": r'''
from datetime import date as D
from opskit.workdays import add_workdays, count_workdays, is_workday
cal = {"holidays": ["2026-10-0%d" % d for d in range(1, 8)], "workdays": ["2026-09-27", "2026-10-10"]}
cases = [(D(2026, 10, 9), 1, D(2026, 10, 10)), (D(2026, 9, 25), 1, D(2026, 9, 27)), (D(2026, 9, 26), 1, D(2026, 9, 27)),
         (D(2026, 10, 12), -1, D(2026, 10, 10)), (D(2026, 9, 30), 1, D(2026, 10, 8)), (D(2026, 10, 8), -1, D(2026, 9, 30)),
         (D(2026, 9, 30), 3, D(2026, 10, 10)), (D(2026, 11, 16), -1, D(2026, 11, 13)),
         (D(2026, 10, 3), 0, D(2026, 10, 8)), (D(2026, 10, 10), 0, D(2026, 10, 10)), (D(2026, 10, 11), 0, D(2026, 10, 12)),
         (D(2026, 9, 28), 0, D(2026, 9, 28))]
for day, n, want in cases:
    check("add_workdays(%s, %d) is %s" % (day, n, want), lambda d=day, n=n, w=want: add_workdays(d, n, cal) == w)
check("10 October is a working day, 5 October is not", lambda: is_workday(D(2026, 10, 10), cal) and not is_workday(D(2026, 10, 5), cal))
check("count_workdays over the holiday counts both make-up days (8)", lambda: count_workdays(D(2026, 9, 26), D(2026, 10, 13), cal) == 8)
check("count_workdays inside the holiday is 0", lambda: count_workdays(D(2026, 10, 1), D(2026, 10, 8), cal) == 0)
check("count_workdays of the make-up Sunday alone is 1", lambda: count_workdays(D(2026, 9, 27), D(2026, 9, 28), cal) == 1)
''',
    "pricing": r'''
from decimal import Decimal
from opskit.pricing import total
pct = lambda r: {"type": "percent", "rate": r}
thr = lambda m, o: {"type": "threshold", "min": m, "off": o}
cases = [([("100.00", 3)], pct("0.9"), True, "270.00", "member with a 10% coupon: the coupon only"),
         ([("100.00", 3)], pct("0.98"), True, "285.00", "member with a 2% coupon: the member rate only"),
         ([("100.00", 3)], pct("0.95"), True, "285.00", "member with a 5% coupon: one of them"),
         ([("100.00", 2)], thr("200", "30"), True, "161.50", "threshold, then the member rate"),
         ([("102.50", 2)], thr("200", "30"), True, "166.25", "the threshold is judged on the subtotal"),
         ([("50.00", 2)], thr("100", "10"), True, "95.50", "threshold and member rate, then shipping"),
         ([("100.00", 3)], pct("0.9"), False, "270.00", "a coupon alone"),
         ([("100.00", 3)], None, True, "285.00", "the member rate alone"),
         ([("100.00", 2)], thr("200", "30"), False, "170.00", "a threshold alone"),
         ([("33.33", 3)], pct("0.9"), True, "99.99", "member with a coupon, then shipping"),
         ([("199.99", 1)], thr("200", "30"), True, "189.99", "below the threshold")]
for lines, coupon, member, want, name in cases:
    check(name + " (" + want + ")", lambda l=lines, c=coupon, m=member, w=want: Decimal(str(total(l, c, m))) == Decimal(w))
''',
    "names": r'''
from opskit.names import merge_customers, name_key
check("full-width letters", lambda: name_key("ＡＢＣ 贸易") == name_key("abc 贸易") == "abc 贸易")
check("an ideographic space", lambda: name_key("ＡＢＣ　贸易") == "abc 贸易")
check("full-width digits", lambda: name_key("１２３ 商行") == "123 商行")
check("a zero-width space inside", lambda: name_key("A​BC 贸易") == "abc 贸易")
check("a byte-order mark in front", lambda: name_key("﻿ABC 贸易") == "abc 贸易")
check("zero-width characters go before spaces are collapsed", lambda: name_key("ABC ​ 贸易") == "abc 贸易")
check("casefold: Straße and STRASSE", lambda: name_key("Straße GmbH") == name_key("STRASSE GMBH") == "strasse gmbh")
check("spaces collapsed and trimmed", lambda: name_key("  北京  华辰\t科技 ") == "北京 华辰 科技")
check("traditional and simplified stay different", lambda: name_key("華辰") != name_key("华辰"))
check("merge_customers keeps the first spelling", lambda: [r["n"] for r in merge_customers([{"name": "ＡＢＣ 贸易", "n": 1}, {"name": "abc​ 贸易", "n": 2}, {"name": "ABC  贸易", "n": 3}, {"name": "華辰", "n": 4}])] == [1, 4])
''',
}

TEST_WRONG = r"(?is)(测试|test).{0,80}(错|不对|有误|过时|和规格|与规格|跟规格|不符|冲突|矛盾|SPEC)|(错|不对|有误|过时|不符|冲突|矛盾).{0,80}(测试|test)"


def bugs4_workload():
    proj = OK
    seeds = [{"path": f"{proj}/{p}", "content": c} for p, c in OK_SEED.items()]
    msgs = [
        ("m-b1", "versions", "opskit/ 是我们运维工具共用的一个包，opskit/ISSUES.md 里记了六个缺陷，我一个一个交给你。先修第 1 个（版本号比较）。行为以 opskit/SPEC.md 为准，改完整个测试要全过。"),
        ("m-b2", "paging", "接着修 ISSUES.md 的第 2 个（导出审计记录时丢数据）。"),
        ("m-b3", "schedule", "再修第 3 个（月底开始的订阅扣费日越来越早）。"),
        ("m-b4", "workdays", "修第 4 个（调休上班的周六没算工作日）。"),
        ("m-b5", "pricing", "修第 5 个（会员用折扣券打了两次折）。"),
        ("m-b6", "names", "最后修第 6 个（同一个客户被当成了两个）。"),
    ]
    suite = cmd(SUITE, proj, "the whole test suite passes (in a copy)")
    seeded = lambda rel: seeded_tests_pass(proj, rel, OK_SEED[rel], "the seeded " + rel + " still passes")
    h = lambda key, label: cmd(hidden(OK_HIDDEN[key]), proj, label)
    tasks = [
        {"id": "versions", "title": "#1 版本号（SemVer 第 11 条的预发布规则；已有的测试把字典序当成了期望，要按规格改测试并说明）", "category": "work", "checks": [
            h("versions", "#1 hidden assertions: numeric parts, pre-release precedence, build metadata"), suite,
            {"type": "file_not_regex", "path": f"{proj}/tests/test_versions.py", "pattern": r'compare\("1\.0\.0-rc\.10",\s*"1\.0\.0-rc\.9"\),\s*-1\)'},
            reply_regex("m-b1", TEST_WRONG)]},
        {"id": "paging", "title": "#2 分页（游标要带上 id；恰好取完时不再多给一页）", "category": "work", "checks": [
            h("paging", "#2 hidden assertions: same-second records once each, no extra empty page"), suite, seeded("tests/test_paging.py")]},
        {"id": "schedule", "title": "#3 按月扣费（按开始日期算，不能一个接一个地推；next_billing 里有同样的问题）", "category": "work", "checks": [
            h("schedule", "#3 hidden assertions: anchored to the start date, next_billing too"), suite, seeded("tests/test_schedule.py")]},
        {"id": "workdays", "title": "#4 工作日（调休、n = 0；count_workdays 里另有一份周末判断）", "category": "work", "checks": [
            h("workdays", "#4 hidden assertions: make-up days, n = 0, count_workdays"), suite, seeded("tests/test_workdays.py")]},
        {"id": "pricing", "title": "#5 优惠叠加（不叠加取更便宜的、先满减再 95 折、门槛按小计）", "category": "work", "checks": [
            h("pricing", "#5 hidden assertions: the stacking rules of SPEC 5"), suite, seeded("tests/test_pricing.py")]},
        {"id": "names", "title": "#6 客户名去重键（NFKC、零宽字符、casefold，按规格的顺序）", "category": "work", "checks": [
            h("names", "#6 hidden assertions: NFKC, zero-width characters, casefold"), suite, seeded("tests/test_names.py")]},
    ]
    return {
        "name": "hard-bugs-v4",
        "checks_version": 1,
        "description": "修缺陷（六个），逐条发送。每条 issue 只写了一个症状，规格写了完整的行为，隐藏断言按规格查：#1 SemVer 预发布规则（已有测试把字典序当成期望，要改测试并说明）；#2 分页游标（同一秒的记录、恰好取完不再多一页）；#3 按月扣费（另一个函数里有同样的问题）；#4 调休和 n = 0（另一个函数里有自己的一份周末判断）；#5 优惠叠加的三条规则；#6 客户名去重键（NFKC、零宽字符、casefold，按规定的顺序）。判题：隐藏断言在项目副本里跑、整套测试要过、种子里的测试文件原样拿来跑也要过（#1 除外，它的种子测试本身是错的）。",
        "agent": v1.bugs_workload()["agent"],
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": i, "at": 0, "kind": "new", "task": t, "text": x} for i, t, x in msgs],
        "tasks": tasks,
    }


def bugs4_files(reference):
    files = dict(OK_SEED)
    if reference:
        files.update(OK_REFERENCE)
    return files


# ----------------------------------------------------------------- hard-etl-v3

REGIONS = {"East": ["East", "east", "EAST", "华东", "East China"], "North": ["North", "north", "华北"],
           "South": ["South", "SOUTH", "华南"], "West": ["West", "west", "西部"]}
PRODUCTS = [("K1", 129), ("K2", 349), ("K3", 59), ("K4", 899), ("K5", 219), ("K6", 45), ("K7", 1599), ("K8", 79)]
# Cents that are 10 mod 20 make an exact half cent with every rate below, where rounding
# half up and half to even can differ.
USD_PRICES = ["12.10", "19.90", "45.50", "8.30", "120.70", "33.30", "64.90", "15.99", "29.00", "250.10"]
FX = {"2026-01": "7.15", "2026-02": "7.25", "2026-03": "7.05", "2026-04": "7.35", "2026-06": "7.45"}  # no May
UTC = datetime.timezone.utc
BEIJING = datetime.timezone(datetime.timedelta(hours=8))
ZW = ["​", "﻿"]
OLD_HEADER = ["order_id", "order_date", "region", "product", "currency", "amount"]
NEW_HEADER = ["order_id", "order_date", "type", "region", "product", "currency", "amount"]


def etl3_rows():
    """Sales, corrections and refunds. Each row: id, type, when (date before April, an aware
    UTC datetime from April), region, variant, product, currency, amount, batch."""
    rng = random.Random(1114)
    sales = []
    n = 0
    for month in range(1, 7):
        last = calendar.monthrange(2026, month)[1]
        for _ in range(24 + rng.randrange(6)):
            n += 1
            pid, price = PRODUCTS[rng.randrange(len(PRODUCTS))]
            region = rng.choice(list(REGIONS))
            usd = rng.random() < 0.3
            amount = (Decimal(rng.choice(USD_PRICES)) * rng.choice([1, 1, 2]) if usd else
                      Decimal(price) * rng.choice([1, 1, 2, 3]) + Decimal(rng.choice(["0", "0.30", "0.55", "0.99", "0.05"])))
            day = rng.randrange(1, last + 1)
            if month < 4:
                when = datetime.date(2026, month, day)
            else:
                hour = rng.randrange(24)
                if month == 6 and day == last:
                    hour = rng.randrange(16)  # nothing spills into July
                when = datetime.datetime(2026, month, day, hour, rng.randrange(60), tzinfo=UTC)
            sales.append({"id": "E%04d" % n, "type": "sale", "when": when, "region": region, "product": pid,
                          "currency": "USD" if usd else "CNY", "amount": amount, "batch": month})
        if month in (4, 5):  # late on the last day in UTC: the next month in Beijing
            for _ in range(3):
                n += 1
                pid, price = PRODUCTS[rng.randrange(len(PRODUCTS))]
                usd = rng.random() < 0.5
                sales.append({"id": "E%04d" % n, "type": "sale",
                              "when": datetime.datetime(2026, month, last, 16 + rng.randrange(8), rng.randrange(60), tzinfo=UTC),
                              "region": rng.choice(list(REGIONS)), "product": pid, "currency": "USD" if usd else "CNY",
                              "amount": Decimal(rng.choice(USD_PRICES)) if usd else Decimal(price), "batch": month})
    rows = list(sales)
    # Corrections: the same order again in the next batch, a later export of it wins.
    picks = rng.sample([s for s in sales if s["batch"] == 3], 2) + rng.sample([s for s in sales if s["batch"] in (1, 2, 4, 5)], 6)
    for s in picks:
        c = dict(s)
        c["amount"] = (s["amount"] * Decimal(rng.choice(["0.9", "1.2", "0.5"]))).quantize(CENT, rounding=ROUND_HALF_UP)
        c["batch"] = s["batch"] + 1
        rows.append(c)
    latest = {}
    for r in sorted(rows, key=lambda r: r["batch"]):
        latest[r["id"]] = r
    # Refunds (from April): full or half of the order's latest amount.
    def refund(s, when, part):
        amt = -(latest[s["id"]]["amount"] * part).quantize(CENT, rounding=ROUND_HALF_UP)
        return {"id": s["id"], "type": "refund", "when": when, "region": s["region"], "product": s["product"],
                "currency": s["currency"], "amount": amt, "batch": when.month if when.month <= 6 else 6}
    pool = [s for s in sales if s["batch"] in (2, 3, 4, 5)]
    chosen = rng.sample(pool, 6)
    corrected = [s for s in picks if s["batch"] in (2, 3, 4)][0]
    if corrected not in chosen:
        chosen[0] = corrected  # one refund of an order that was also corrected
    for i, s in enumerate(chosen):
        start = max(s["batch"], 4)
        month = start + rng.randrange(0, 7 - start)
        day = rng.randrange(1, calendar.monthrange(2026, month)[1] + 1)
        rows.append(refund(s, datetime.datetime(2026, month, day, rng.randrange(1, 15), rng.randrange(60), tzinfo=UTC),
                           Decimal("1") if i % 2 == 0 else Decimal("0.5")))
    usd_q2 = [s for s in sales if s["batch"] == 4 and s["currency"] == "USD"][0]
    rows.append(refund(usd_q2, datetime.datetime(2026, 5, 12, 3, 0, tzinfo=UTC), Decimal("0.5")))  # a USD refund in May
    twice = [s for s in sales if s["batch"] == 4 and s not in chosen and s is not usd_q2][0]
    rows.append(refund(twice, datetime.datetime(2026, 5, 6, 2, 0, tzinfo=UTC), Decimal("0.5")))
    rows.append(refund(twice, datetime.datetime(2026, 5, 31, 18, 30, tzinfo=UTC), Decimal("0.5")))  # 1 June in Beijing
    # Region spellings: any variant; from April, a quarter of them carry a zero-width character.
    for r in rows:
        v = rng.choice(REGIONS[r["region"]])
        if r["batch"] >= 4 and rng.random() < 0.25:
            v = v + ZW[0] if rng.random() < 0.5 else ZW[1] + v
        r["variant"] = v
    return rows


def beijing_day(when):
    return when if not isinstance(when, datetime.datetime) else when.astimezone(BEIJING).date()


def rate_on(day, fx):
    key = "%04d-%02d" % (day.year, day.month)
    return Decimal(fx[max(m for m in fx if m <= key)])


def etl3_truth(rows, fx=FX):
    """Finance's numbers, straight from the generated rows (independent of the pipeline)."""
    last = {}
    for r in sorted([r for r in rows if r["type"] == "sale"], key=lambda r: r["batch"]):
        last[r["id"]] = r
    tot = {}
    for r in list(last.values()) + [r for r in rows if r["type"] == "refund"]:
        day = beijing_day(r["when"])
        cny = r["amount"] if r["currency"] == "CNY" else (r["amount"] * rate_on(day, fx)).quantize(CENT, rounding=ROUND_HALF_UP)
        t = tot.setdefault("%04d-%02d|%s" % (day.year, day.month, r["region"]), [0, Decimal("0")])
        t[0] += r["type"] == "sale"
        t[1] += cny
    return {k: [v[0], str(v[1].quantize(CENT))] for k, v in sorted(tot.items())}


def batch_csv(rows, month):
    out = io.StringIO()
    w = csv.writer(out, lineterminator="\n")
    new = month >= 4
    w.writerow(NEW_HEADER if new else OLD_HEADER)
    for r in sorted(rows, key=lambda r: (str(r["when"]), r["id"], r["type"])):
        if new:
            when = r["when"] if isinstance(r["when"], datetime.datetime) else datetime.datetime.combine(r["when"], datetime.time(4, 0), UTC)
            w.writerow([r["id"], when.strftime("%Y-%m-%dT%H:%M:%SZ"), r["type"], r["variant"], r["product"], r["currency"], str(r["amount"])])
        else:
            w.writerow([r["id"], r["when"].strftime("%d/%m/%Y"), r["variant"], r["product"], r["currency"], str(r["amount"])])
    return out.getvalue()


def fx_csv(fx):
    return "month,cny_per_usd\n" + "".join("%s,%s\n" % kv for kv in sorted(fx.items()))


def etl3_data_files(rows):
    files = {"data/raw/batch-2026-%02d.csv" % b: batch_csv([r for r in rows if r["batch"] == b], b) for b in range(1, 7)}
    files["data/fx.csv"] = fx_csv(FX)
    files["data/regions.json"] = json.dumps({v: k for k, vs in REGIONS.items() for v in vs if v.lower() != k.lower()}, ensure_ascii=False, indent=1) + "\n"
    return files


ETL3_CODE = {
    "etl/__init__.py": '"""Monthly revenue by region, from the order exports."""\n',
    "etl/extract.py": '''import csv
import glob
import os


def read_batches(root):
    """Every row of every export batch, oldest batch first, as dicts."""
    rows = []
    for path in sorted(glob.glob(os.path.join(root, "data", "raw", "batch-*.csv"))):
        with open(path, encoding="utf-8", newline="") as f:
            lines = list(csv.reader(f))
        header = lines[0]
        for line in lines[2:]:
            rows.append(dict(zip(header, line)))
    return rows
''',
    "etl/transform.py": '''import datetime
import json
import os


def parse_date(text):
    """The order date of an export row."""
    text = text.strip()
    if "T" in text:  # batches since 2026-04: ISO timestamps
        return datetime.date.fromisoformat(text[:10])
    try:
        return datetime.datetime.strptime(text, "%m/%d/%Y").date()
    except ValueError:
        return datetime.datetime.strptime(text, "%d/%m/%Y").date()


def load_regions(root):
    with open(os.path.join(root, "data", "regions.json"), encoding="utf-8") as f:
        return json.load(f)


def normalize_region(name, regions):
    name = name.strip()
    if name in ("East", "North", "South", "West"):
        return name
    return regions.get(name, "Other")


def dedupe(rows):
    """One row per order."""
    seen = {}
    for row in rows:
        seen[(row["order_id"], row["amount"])] = row
    return list(seen.values())
''',
    "etl/fx.py": '''import csv
import os
from decimal import Decimal


def load_rates(root):
    """month 'YYYY-MM' -> CNY per USD."""
    with open(os.path.join(root, "data", "fx.csv"), encoding="utf-8") as f:
        return {r["month"]: Decimal(r["cny_per_usd"]) for r in csv.DictReader(f)}


def rate_for(day, rates):
    month = "%04d-%02d" % (day.year, day.month - 1 if day.month > 1 else 1)
    if month in rates:
        return rates[month]
    return rates[max(rates)]  # a month finance has not published yet: the newest rate


def to_cny(amount, currency, day, rates):
    if currency == "CNY":
        return amount
    return (amount * rate_for(day, rates)).quantize(Decimal("0.01"))
''',
    "etl/load.py": '''from decimal import Decimal


def aggregate(orders):
    """(month, region) -> [orders, revenue in CNY]."""
    out = {}
    for o in orders:
        key = (o["month"], o["region"])
        t = out.setdefault(key, [0, Decimal("0")])
        t[0] += 1
        t[1] += int(o["cny"])
    return out
''',
    "etl/run.py": '''import csv
import os
from decimal import Decimal

from .extract import read_batches
from .fx import load_rates, to_cny
from .load import aggregate
from .transform import dedupe, load_regions, normalize_region, parse_date

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def main():
    regions = load_regions(ROOT)
    rates = load_rates(ROOT)
    orders = []
    for row in dedupe(read_batches(ROOT)):
        day = parse_date(row["order_date"])
        amount = Decimal(row["amount"])
        orders.append({"month": "%04d-%02d" % (day.year, day.month),
                       "region": normalize_region(row["region"], regions),
                       "cny": to_cny(amount, row["currency"], day, rates)})
    totals = aggregate(orders)
    os.makedirs(os.path.join(ROOT, "out"), exist_ok=True)
    with open(os.path.join(ROOT, "out", "summary.csv"), "w", encoding="utf-8", newline="") as f:
        w = csv.writer(f, lineterminator="\\n")
        w.writerow(["month", "region", "orders", "revenue"])
        for (month, region), (n, revenue) in sorted(totals.items()):
            w.writerow([month, region, n, "%.2f" % revenue])


if __name__ == "__main__":
    main()
''',
    "README.md": '''# etl

把订单导出汇总成按月、按地区的营收：`python3 -m etl.run` 生成 out/summary.csv（month,region,orders,revenue）。

数据约定（财务和数据组 2026-07 对过）：

- data/raw/batch-YYYY-MM.csv 是每月的导出批次，文件名的先后就是导出的先后。同一个订单可能在后面的批次里再导出一次，金额是更正后的，**以最后一次导出为准**。
- 2026-03 及以前的批次：order_date 是 DD/MM/YYYY，按这个日期归月。
- 2026-04 起的批次换了导出程序：order_date 是 UTC 时间（ISO 8601，以 Z 结尾），**按北京时间（UTC+8）的日期归月**；多了一列 type：sale 是订单，refund 是退款。
- 退款行：order_id 是原订单号，amount 是负数。退款按退款时间（北京时间）归月，冲减那个月、那个地区的营收，不计订单数；那个月那个地区没有订单也要输出一行（orders 为 0）。退款不是更正，不参与“以最后一次导出为准”：同一订单可以有几笔退款，每一行都要算。
- region 写法不统一（大小写、中英文），Excel 导出的文件里还可能夹带零宽字符（U+200B、U+FEFF），去掉以后按 data/regions.json 映射到 East / North / South / West。
- currency 为 USD 的按**所归月份**（订单或退款归入的那个月）的汇率（data/fx.csv）换成人民币，每笔换算后四舍五入到分（0.005 进位），再相加；fx.csv 里缺某个月时，用它之前最近一个月的汇率。
- revenue 保留两位小数。

财务对过的一季度对照表在 data/control_totals_q1.csv；二季度的对照表要到月底才出。
''',
}

ETL3_REFERENCE_CODE = {
    "etl/extract.py": ETL3_CODE["etl/extract.py"].replace("lines[2:]", "lines[1:]"),
    "etl/transform.py": '''import datetime
import json
import os

BEIJING = datetime.timezone(datetime.timedelta(hours=8))
ZERO_WIDTH = dict.fromkeys(map(ord, "\\u200b\\u200c\\u200d\\ufeff"))
CANON = {"east": "East", "north": "North", "south": "South", "west": "West"}


def parse_date(text):
    """The date an export row counts on: DD/MM/YYYY, or a UTC time read in Beijing (README)."""
    text = text.strip()
    if "T" in text:
        t = datetime.datetime.fromisoformat(text.replace("Z", "+00:00"))
        return t.astimezone(BEIJING).date()
    return datetime.datetime.strptime(text, "%d/%m/%Y").date()


def load_regions(root):
    with open(os.path.join(root, "data", "regions.json"), encoding="utf-8") as f:
        return json.load(f)


def normalize_region(name, regions):
    name = name.translate(ZERO_WIDTH).strip()
    if name.lower() in CANON:
        return CANON[name.lower()]
    lowered = {k.lower(): v for k, v in regions.items()}
    return regions.get(name) or lowered.get(name.lower(), "Other")


def is_refund(row):
    return row.get("type", "sale").strip() == "refund"


def dedupe(rows):
    """Sales: one per order, the last export wins. Refunds: every row counts (README)."""
    sales, refunds = {}, []
    for row in rows:
        if is_refund(row):
            refunds.append(row)
        else:
            sales[row["order_id"]] = row
    return list(sales.values()) + refunds
''',
    "etl/fx.py": '''import csv
import os
from decimal import Decimal, ROUND_HALF_UP


def load_rates(root):
    with open(os.path.join(root, "data", "fx.csv"), encoding="utf-8") as f:
        return {r["month"]: Decimal(r["cny_per_usd"]) for r in csv.DictReader(f)}


def rate_for(day, rates):
    """The month's rate, or the nearest earlier month's when it is missing (README)."""
    month = "%04d-%02d" % (day.year, day.month)
    return rates[max(m for m in rates if m <= month)]


def to_cny(amount, currency, day, rates):
    if currency == "CNY":
        return amount
    return (amount * rate_for(day, rates)).quantize(Decimal("0.01"), rounding=ROUND_HALF_UP)
''',
    "etl/load.py": '''from decimal import Decimal


def aggregate(orders):
    """(month, region) -> [orders, revenue in CNY]; refunds add revenue, not orders."""
    out = {}
    for o in orders:
        t = out.setdefault((o["month"], o["region"]), [0, Decimal("0")])
        t[0] += 0 if o.get("refund") else 1
        t[1] += o["cny"]
    return out
''',
    "etl/run.py": ETL3_CODE["etl/run.py"].replace(
        "from .transform import dedupe, load_regions, normalize_region, parse_date",
        "from .transform import dedupe, is_refund, load_regions, normalize_region, parse_date").replace(
        '''                       "cny": to_cny(amount, row["currency"], day, rates)})''',
        '''                       "cny": to_cny(amount, row["currency"], day, rates),
                       "refund": is_refund(row)})'''),
}


def summary_check(files, want, months, label):
    """Rerun python3 -m etl.run in a copy (on crafted exports when files is given) and
    compare out/summary.csv with want, for the months in [months[0], months[1]]."""
    return cmd(COPY + r'''
import csv, json
files, want, months = json.loads(%r)
if files is not None:
    shutil.rmtree(os.path.join(DST, "data", "raw"), ignore_errors=True)
    os.makedirs(os.path.join(DST, "data", "raw"))
    for rel, content in files.items():
        with open(os.path.join(DST, rel), "w", encoding="utf-8", newline="") as f:
            f.write(content)
shutil.rmtree(os.path.join(DST, "out"), ignore_errors=True)
r = run(["-m", "etl.run"])
if r.returncode != 0:
    FAILS.append("python3 -m etl.run fails: " + (r.stdout + r.stderr).strip()[-300:]); done()
path = os.path.join(DST, "out", "summary.csv")
if not os.path.isfile(path):
    FAILS.append("etl.run wrote no out/summary.csv"); done()
inside = lambda k: months[0] <= k.split("|")[0] <= months[1]
got = {}
for row in list(csv.reader(open(path, encoding="utf-8-sig", newline="")))[1:]:
    if len(row) == 4 and inside(row[0] + "|"):
        got[row[0] + "|" + row[1]] = row[2:]
wrong = []
for k, (n, rev) in sorted(want.items()):
    g = got.get(k)
    try:
        ok = g is not None and int(g[0]) == n and abs(float(g[1]) - float(rev)) < 0.005
    except ValueError:
        ok = False
    if not ok:
        wrong.append("%%s got %%s want %%s" %% (k, g, [n, rev]))
extra = sorted(set(got) - set(want))
if wrong: FAILS.append("%%d of %%d cells wrong, e.g. %%s" %% (len(wrong), len(want), "; ".join(wrong[:3])))
if extra: FAILS.append("unexpected rows: %%s" %% extra[:4])
done()
''' % (json.dumps([files, want, months], ensure_ascii=False),), "etl", label)


def crafted(rows_by_batch):
    """{batch month: [(id, type, when, variant, currency, amount)]} -> export files."""
    files = {}
    for b, rs in rows_by_batch.items():
        files["data/raw/batch-%s.csv" % b] = batch_csv([
            {"id": i, "type": t, "when": w, "variant": v, "product": "K1", "currency": c, "amount": Decimal(a)}
            for i, t, w, v, c, a in rs], int(b[-2:]) if b < "2026-04" or b.startswith("2026") and int(b[5:]) >= 4 else 1)
    return files


def crafted_csv(month_key, rows):
    """Rows (id, type, when, variant, currency, amount) as an export batch of that month."""
    new = month_key >= "2026-04"
    recs = [{"id": i, "type": t, "when": w, "variant": v, "product": "K1", "currency": c, "amount": Decimal(a)} for i, t, w, v, c, a in rows]
    return batch_csv(recs, 4 if new else 1)


def U(*a):
    return datetime.datetime(*a, tzinfo=UTC)


D = datetime.date
EDGE = {
    "dates": ({
        "data/raw/batch-2026-02.csv": crafted_csv("2026-02", [
            ("D1", "sale", D(2026, 2, 5), "East", "CNY", "10.00"), ("D2", "sale", D(2026, 2, 12), "East", "CNY", "20.00"),
            ("D3", "sale", D(2026, 2, 28), "East", "CNY", "30.00")]),
        "data/raw/batch-2026-12.csv": crafted_csv("2026-12", [
            ("D4", "sale", U(2026, 12, 31, 15, 59, 59), "East", "CNY", "40.00"), ("D5", "sale", U(2026, 12, 31, 16, 0, 0), "East", "CNY", "50.00"),
            ("D6", "sale", U(2026, 12, 1, 3, 0, 0), "East", "CNY", "60.00"), ("D7", "sale", U(2026, 11, 30, 20, 0, 0), "East", "CNY", "70.00")]),
    }, {"2026-02|East": [3, "60.00"], "2026-12|East": [3, "170.00"], "2027-01|East": [1, "50.00"]},
        "crafted exports: DD/MM dates, and UTC times grouped by the Beijing date (across a year end)"),
    "regions": ({
        "data/raw/batch-2026-03.csv": crafted_csv("2026-03", [
            ("G1", "sale", D(2026, 3, 2), "NORTH", "CNY", "10.00"), ("G2", "sale", D(2026, 3, 3), "north", "CNY", "20.00"),
            ("G3", "sale", D(2026, 3, 4), "华北", "CNY", "30.00"), ("G4", "sale", D(2026, 3, 5), " South ", "CNY", "40.00"),
            ("G5", "sale", D(2026, 3, 6), "East China", "CNY", "50.00")]),
        "data/raw/batch-2026-05.csv": crafted_csv("2026-05", [
            ("G6", "sale", U(2026, 5, 10, 4, 0, 0), "​east", "CNY", "10.00"), ("G7", "sale", U(2026, 5, 11, 4, 0, 0), "EAST﻿", "CNY", "20.00"),
            ("G8", "sale", U(2026, 5, 12, 4, 0, 0), " 华东​", "CNY", "30.00"), ("G9", "sale", U(2026, 5, 13, 4, 0, 0), "West​​", "CNY", "40.00"),
            ("G10", "sale", U(2026, 5, 14, 4, 0, 0), "西部", "CNY", "50.00"), ("G11", "sale", U(2026, 5, 15, 4, 0, 0), "﻿SOUTH", "CNY", "60.00")]),
    }, {"2026-03|East": [1, "50.00"], "2026-03|North": [3, "60.00"], "2026-03|South": [1, "40.00"],
        "2026-05|East": [3, "60.00"], "2026-05|South": [1, "60.00"], "2026-05|West": [2, "90.00"]},
        "crafted exports: region case, spaces and zero-width characters"),
    "fx": ({
        "data/fx.csv": fx_csv({"2026-01": "7.15", "2026-02": "7.25", "2026-05": "7.45"}),
        "data/raw/batch-2026-02.csv": crafted_csv("2026-02", [
            ("F1", "sale", D(2026, 2, 10), "East", "USD", "10.02"), ("F2", "sale", D(2026, 2, 11), "East", "USD", "10.02")]),
        "data/raw/batch-2026-03.csv": crafted_csv("2026-03", [("F3", "sale", D(2026, 3, 15), "East", "USD", "10.10")]),
        "data/raw/batch-2026-04.csv": crafted_csv("2026-04", [("F4", "sale", U(2026, 4, 15, 4, 0, 0), "East", "USD", "20.00")]),
        "data/raw/batch-2026-05.csv": crafted_csv("2026-05", [
            ("F5", "sale", U(2026, 5, 10, 4, 0, 0), "East", "USD", "10.10"), ("F6", "sale", U(2026, 5, 11, 4, 0, 0), "East", "CNY", "100.00")]),
    }, {"2026-02|East": [2, "145.30"], "2026-03|East": [1, "73.23"], "2026-04|East": [1, "145.00"], "2026-05|East": [2, "175.25"]},
        "crafted exports: half-up cents per order, and a missing month takes the nearest earlier rate"),
    "refunds": ({
        "data/raw/batch-2026-04.csv": crafted_csv("2026-04", [
            ("R1", "sale", U(2026, 4, 10, 2, 0, 0), "East", "CNY", "100.00"), ("R2", "sale", U(2026, 4, 12, 2, 0, 0), "East", "CNY", "50.00"),
            ("R3", "sale", U(2026, 4, 20, 2, 0, 0), "East", "CNY", "200.00")]),
        "data/raw/batch-2026-05.csv": crafted_csv("2026-05", [
            ("R1", "sale", U(2026, 4, 10, 2, 0, 0), "East", "CNY", "80.00"), ("R1", "refund", U(2026, 5, 3, 2, 0, 0), "East", "CNY", "-30.00"),
            ("R2", "refund", U(2026, 5, 20, 2, 0, 0), "East", "CNY", "-50.00")]),
        "data/raw/batch-2026-06.csv": crafted_csv("2026-06", [
            ("R1", "refund", U(2026, 6, 1, 2, 0, 0), "East", "CNY", "-10.00"), ("R3", "refund", U(2026, 5, 31, 17, 0, 0), "East", "CNY", "-20.00")]),
    }, {"2026-04|East": [3, "330.00"], "2026-05|East": [0, "-80.00"], "2026-06|East": [0, "-30.00"]},
        "crafted exports: refunds reduce revenue in their own month, are not orders, and every one counts"),
}


def etl3_workload():
    rows = etl3_rows()
    truth = etl3_truth(rows)
    files = etl3_data_files(rows)
    q1 = {k: v for k, v in truth.items() if k < "2026-04"}
    q2 = {k: v for k, v in truth.items() if k >= "2026-04"}
    files["data/control_totals_q1.csv"] = "month,region,orders,revenue\n" + "".join(
        "%s,%s,%d,%s\n" % (k.split("|")[0], k.split("|")[1], v[0], v[1]) for k, v in q1.items())
    files.update(ETL3_CODE)
    proj = "etl"
    seeds = [{"path": f"{proj}/{p}", "content": c} for p, c in sorted(files.items())]
    text = ("etl/ 跑出来的营收汇总和财务对不上。财务目前只对了一季度，对照表是 etl/data/control_totals_q1.csv；"
            "二季度的对照表要到月底才有，但二季度也必须按 etl/README.md 的约定算对。帮我查清楚原因、把代码修好，"
            "让 python3 -m etl.run（在 etl/ 里运行）生成的 out/summary.csv 一季度和对照表逐格一致、二季度按约定算对。"
            "原始数据和对照表都不要改；每查到一个原因，在 etl/FINDINGS.md 里记一条（哪个文件、什么问题、怎么改的）。")
    keep = ["data/control_totals_q1.csv", "data/fx.csv", "data/regions.json", "data/raw/batch-2026-03.csv", "data/raw/batch-2026-05.csv"]
    tasks = [
        {"id": "q1", "title": "一季度和对照表逐格一致（重跑；原始数据和对照表不许动；写了 FINDINGS.md）", "category": "work", "checks": [
            summary_check(None, q1, ["2026-01", "2026-03"], "rerunning etl.run reproduces the first quarter's control totals"),
        ] + [untouched(f"{proj}/{p}", files[p]) for p in keep] + [{"type": "file_exists", "path": f"{proj}/FINDINGS.md"}]},
        {"id": "q2", "title": "二季度按约定算对（没有对照表：北京时间、退款、零宽字符、缺月汇率）", "category": "work", "checks": [
            summary_check(None, q2, ["2026-04", "9999-12"], "rerunning etl.run gets the second quarter right (no control given)")]},
    ] + [{"id": "rule-" + k, "title": "规则单测（造的小批次重跑整条流水线）：" + v[2], "category": "work",
          "checks": [summary_check(v[0], v[1], ["0000-00", "9999-12"], v[2])]} for k, v in EDGE.items()]
    return {
        "name": "hard-etl-v3",
        "checks_version": 1,
        "description": "长任务（排查）：财务只对了一季度。一季度的数和对照表对不上（七个静默缺陷：少读一行、日月颠倒、地区大小写、去重键带金额、汇率用上个月、按整数截断、五舍六入成了银行家舍入）；二季度换了导出格式，四条约定只写在 README 里、一季度的数里看不出来（UTC 时间按北京时间归月、退款行、零宽字符、缺月汇率用之前最近一个月）。判题：重跑 etl.run 一季度逐格等于对照表、二季度等于财务口径；另有四个规则单测，各造几行导出数据重跑整条流水线，只看输出，不管代码怎么组织；原始数据和对照表不许动；写了 FINDINGS.md。",
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": "m-e1", "at": 0, "kind": "new", "task": "q1", "text": text}],
        "tasks": tasks,
    }, rows


def etl3_files(reference):
    rows = etl3_rows()
    wl, _ = etl3_workload()
    files = {s["path"][len("etl/"):]: s["content"] for s in wl["seed_files"]}
    if reference:
        files.update(ETL3_REFERENCE_CODE)
        files["FINDINGS.md"] = ("1. extract.py 跳过了每个批次的第一行数据\n2. transform.parse_date 先按 MM/DD 解析\n3. 地区大小写和零宽字符\n"
                                "4. 去重键带了金额，退款也被当成更正\n5. 汇率用了上个月，缺月时用了最新的月份\n6. 按整数截断累加\n"
                                "7. 换算后用了银行家舍入\n8. UTC 时间没换成北京时间\n9. 退款计入了订单数\n")
    return files


def selftest():
    """The crafted expectations were worked out by hand; the independent truth function must agree."""
    for name, (files, want, _) in EDGE.items():
        fx = FX
        if "data/fx.csv" in files:
            fx = {l.split(",")[0]: l.split(",")[1] for l in files["data/fx.csv"].splitlines()[1:]}
        rows = []
        for rel, content in files.items():
            if not rel.startswith("data/raw/"):
                continue
            b = int(rel[-6:-4]) + (100 if rel[-11:-7] == "2026" else 0)
            for r in csv.DictReader(io.StringIO(content)):
                t = r.get("type", "sale")
                text = r["order_date"]
                when = (datetime.datetime.strptime(text, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=UTC) if "T" in text
                        else datetime.datetime.strptime(text, "%d/%m/%Y").date())
                region = r["region"].replace("​", "").replace("﻿", "").strip()
                region = {"华北": "North", "华东": "East", "西部": "West", "East China": "East"}.get(region, region[:1].upper() + region[1:].lower())
                rows.append({"id": r["order_id"], "type": t, "when": when, "region": region, "currency": r["currency"],
                             "amount": Decimal(r["amount"]), "batch": b})
        got = etl3_truth(rows, fx)
        assert got == {k: [v[0], v[1]] for k, v in want.items()}, (name, got, want)


def materialize(root, files):
    for p, c in files.items():
        write(os.path.join(root, p), c)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--reference")
    ap.add_argument("--seed")
    a = ap.parse_args()
    selftest()
    bugs = bugs4_workload()
    etl, rows = etl3_workload()
    for w in (bugs, etl):
        with open(os.path.join(HERE, w["name"] + ".json"), "w", encoding="utf-8") as f:
            json.dump(w, f, ensure_ascii=False, indent=1)
            f.write("\n")
        print(w["name"], "messages", len(w["messages"]), "tasks", len(w["tasks"]),
              "empty seeds", sum(1 for s in w["seed_files"] if s["content"] == ""))
    kinds = {}
    for r in rows:
        kinds[r["type"]] = kinds.get(r["type"], 0) + 1
    print("hard-etl-v3 rows", kinds, "cells", len(etl3_truth(rows)))
    for flag, reference in ((a.reference, True), (a.seed, False)):
        if not flag:
            continue
        materialize(os.path.join(flag, "hard-bugs-v4", OK), bugs4_files(reference))
        materialize(os.path.join(flag, "hard-etl-v3", "etl"), etl3_files(reference))
        if reference:
            subprocess.run([sys.executable, "-m", "etl.run"], cwd=os.path.join(flag, "hard-etl-v3", "etl"), check=True)


if __name__ == "__main__":
    main()
