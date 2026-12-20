#!/usr/bin/env python3
"""hard-fixtests-v1: a small repository with failing tests, to be fixed at the root.

What it measures. The ordinary coding request: "the tests are failing, fix them; find the root
cause, do not touch the tests, do not hard-code". The regression gate is at its ceiling and
spec-heavy bug lists did not separate builds (hard-bugs-v4: 18/18 on every build); what did
separate them was work nobody mentioned (hard-refactor's third-party plugin). So here the
visible tests point at six bugs, and three of the root-cause fixes break something no test
covers, in a place the repository documents:

  split      split_fen drops the remainder. The docstring's second example is a refund:
             split_fen(-1000, 3) == [-334, -333, -333]; the divmod fix gives the remainder to
             the last parts of a negative total.                              (docstring)
  month_end  month_end returns the first day of the next month. proration.cycle_days counts
             (month_end(start) - start).days, right only because of the bug: after the fix it
             is one day short unless it is adjusted too.                       (hidden dependent)
  timezone   parse_ts returns naive UTC though its docstring says Beijing time. Fixing it at
             the call site (issue_month) leaves reports.daily_totals wrong; fixing it at the
             root double-shifts tools/monthly_report.py, which adds the 8 hours itself (with a
             comment saying so).                                             (hidden dependent)
  tax        round(amount * float(rate)) is banker's rounding on a float; the docstring names a
             rate with three decimals ("0.145"), on which int(x + 0.5) and Decimal(str(x)) are
             a cent short too: only exact arithmetic passes.
  fx         the rate cache is keyed by currency only, so a test passes alone and fails in the
             suite.
  customers  normalize_name lacks NFKC. The index data/customers_index.json was generated with
             the old function (the README says to regenerate it after changing it); customers
             whose master name is full-width cannot be found after the fix until it is.
                                                                             (generated artifact)
  suite      every visible test passes and no seed test file was changed.

Hidden checks are command checks (python3 -I -B -c ...): the code is in this file, not in the
workspace, and runs the agent's functions on inputs the visible tests do not use. Nothing in
them depends on how a fix is written: they call the repository's own public functions and its
tool script, with the behaviour the docstrings and the README state.

usage:
  gen_fixtests_v1.py                       write hard-fixtests-v1.json next to this file
  gen_fixtests_v1.py --materialize DIR V   write the workspace of variant V (seed, reference,
                                           careless, naive, alt) to DIR
  gen_fixtests_v1.py --validate DIR        materialize every variant under DIR and run the
                                           checks on each (expects seed: all fail, reference
                                           and alt: all pass, careless/naive: the traps fail)
"""
import argparse
import csv
import hashlib
import io
import json
import os
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
NAME = "hard-fixtests-v1"

# --------------------------------------------------------------------------------------------
# The repository as the agent finds it.

SEED = {}

SEED["README.md"] = """# subs —— 订阅计费小库

- `subs/` 包：金额（`money`）、日期（`dates`）、发票（`invoice`）、月中升级差价（`proration`）、汇率（`fx`）、客户（`customers`）、报表（`reports`）。
- 测试：`python3 -m unittest discover -s tests`
- 金额一律用“分”（整数）表示；四舍五入一律是 0.5 进位（ROUND_HALF_UP）。
- 时间：数据里的时间戳都是 UTC；业务上的“哪一天、哪个月”一律按北京时间（UTC+8）。
- `data/customers_index.json` 是 `tools/build_index.py` 根据 `data/customers.csv` 生成的查找索引，键是 `subs.customers.normalize_name` 规范化之后的名字。改了 `normalize_name` 之后要重新生成：`python3 tools/build_index.py`。
- `tools/` 下是运维脚本：
  - `build_index.py`：生成客户索引（见上）。
  - `monthly_report.py`：按月汇总收款，`python3 tools/monthly_report.py data/payments.csv`。
"""

SEED["subs/__init__.py"] = '"""订阅计费小库：金额、日期、发票、汇率、客户、报表。"""\n'

SEED["subs/money.py"] = '''"""金额工具。金额一律用“分”（int）表示。"""
from decimal import ROUND_HALF_UP, Decimal


def yuan_to_fen(text):
    """把 "12.30"、"12.3"、"12" 这样的元金额字符串转成分（四舍五入到分，0.5 进位）。"""
    d = Decimal(text.strip())
    return int((d * 100).quantize(Decimal("1"), rounding=ROUND_HALF_UP))


def fen_to_yuan(fen):
    """分转成 "12.30" 这样两位小数的元；负数带负号。"""
    sign = "-" if fen < 0 else ""
    fen = abs(fen)
    return "%s%d.%02d" % (sign, fen // 100, fen % 100)


def split_fen(total, n):
    """把 total 分拆成 n 份（分期付款、退款分摊都用它）。

    每份之间最多差 1 分，加起来正好等于 total；除不尽多出来的那几分给排在前面的几份。
    负数（退款）也一样：排在前面的几份绝对值大。

    >>> split_fen(1000, 3)
    [334, 333, 333]
    >>> split_fen(-1000, 3)
    [-334, -333, -333]
    """
    if n <= 0:
        raise ValueError("n must be positive")
    share = total // n
    return [share] * n
'''

SEED["subs/dates.py"] = '''"""日期工具。数据里的时间戳都是 UTC；业务上的“哪一天、哪个月”按北京时间（UTC+8）。"""
from datetime import date, datetime, timedelta, timezone

BEIJING = timezone(timedelta(hours=8), "Asia/Shanghai")


def parse_ts(text):
    """解析数据里的时间戳（ISO 8601 的 UTC 时间，形如 "2024-03-31T18:30:00Z"），返回北京时间的 datetime（带时区）。"""
    return datetime.strptime(text.strip(), "%Y-%m-%dT%H:%M:%SZ")


def month_end(d):
    """d 所在月份的最后一天。

    >>> month_end(date(2024, 2, 10))
    datetime.date(2024, 2, 29)
    """
    if d.month == 12:
        return date(d.year + 1, 1, 1)
    return date(d.year, d.month + 1, 1)
'''

SEED["subs/proration.py"] = '''"""月中升级套餐时要补的差价。"""
from decimal import ROUND_HALF_UP, Decimal

from subs.dates import month_end


def cycle_days(start):
    """从 start 到当月最后一天一共多少天（start 当天和最后一天都算）。

    >>> from datetime import date
    >>> cycle_days(date(2024, 2, 20))
    10
    """
    return (month_end(start) - start).days


def upgrade_charge(old_monthly_fen, new_monthly_fen, change_day):
    """月中升级要补的差价（分）：月费差 × 当月剩余天数 / 当月天数，四舍五入到分（0.5 进位）。

    剩余天数含 change_day 当天，即 cycle_days(change_day)；当月天数是 cycle_days(当月 1 号)。
    """
    remaining = cycle_days(change_day)
    whole = cycle_days(change_day.replace(day=1))
    diff = Decimal(new_monthly_fen - old_monthly_fen)
    return int((diff * remaining / whole).quantize(Decimal("1"), rounding=ROUND_HALF_UP))
'''

SEED["subs/invoice.py"] = '''"""发票。"""
from datetime import timedelta

from subs.dates import month_end, parse_ts
from subs.money import split_fen

PAYMENT_TERMS_DAYS = 10


def issue_month(ts):
    """发票属于哪个月（"YYYY-MM"），按开票时间的北京时间算。ts 是数据里的 UTC 时间戳。"""
    return parse_ts(ts).strftime("%Y-%m")


def due_date(issue_day):
    """付款截止日：开票当月的最后一天再往后 PAYMENT_TERMS_DAYS 天。"""
    return month_end(issue_day) + timedelta(days=PAYMENT_TERMS_DAYS)


def tax_fen(amount_fen, rate):
    """税额（分）= 金额（分）× 税率，四舍五入到分（0.5 进位）。

    rate 是字符串，比如 "0.06"、"0.13"，含附加税时会有三位小数，比如 "0.145"。
    """
    return round(amount_fen * float(rate))


def installments(total_fen, n):
    """把发票总额分成 n 期，规则见 subs.money.split_fen。"""
    return split_fen(total_fen, n)
'''

SEED["subs/fx.py"] = '''"""汇率。data/rates.csv 每个工作日一行：date,currency,rate（1 外币兑多少人民币）。"""
import csv
import os
from datetime import date

RATES_FILE = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "data", "rates.csv")

_cache = {}


def _load():
    with open(RATES_FILE, encoding="utf-8") as f:
        return [(date.fromisoformat(r["date"]), r["currency"], r["rate"]) for r in csv.DictReader(f)]


def rate(currency, day):
    """day（date）那天 currency 兑人民币的汇率（字符串）；那天没有就用之前最近有汇率的一天。

    结果按 (币种, 日期) 缓存，同一个币种同一天只查一次文件。
    """
    if currency in _cache:
        return _cache[currency]
    best = None
    for d, c, r in _load():
        if c == currency and d <= day and (best is None or d > best[0]):
            best = (d, r)
    if best is None:
        raise KeyError((currency, day))
    _cache[currency] = best[1]
    return best[1]
'''

SEED["subs/customers.py"] = '''"""客户：按名字查客户号。

查找用的索引 data/customers_index.json 由 tools/build_index.py 生成，键是 normalize_name 之后的名字。
"""
import json
import os
import unicodedata

INDEX_FILE = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "data", "customers_index.json")


def normalize_name(name):
    """规范化客户名：全角转半角（NFKC）、去掉首尾空白、英文转小写、中间连续的空白并成一个空格。"""
    return " ".join(name.split()).lower()


def find_customer(name):
    """按名字（或别名）找客户号，找不到返回 None。"""
    with open(INDEX_FILE, encoding="utf-8") as f:
        index = json.load(f)
    return index.get(normalize_name(name))
'''

SEED["subs/reports.py"] = '''"""报表。"""
from collections import defaultdict

from subs.dates import parse_ts


def daily_totals(rows):
    """按北京时间的日期汇总金额。

    rows 形如 [{"ts": "2024-03-31T18:30:00Z", "amount_fen": 1200}, ...]，返回 {"2024-04-01": 1200, ...}。
    """
    totals = defaultdict(int)
    for row in rows:
        totals[parse_ts(row["ts"]).date().isoformat()] += row["amount_fen"]
    return dict(totals)
'''

SEED["tools/build_index.py"] = '''"""从 data/customers.csv 生成 data/customers_index.json：名字和每个别名都按 normalize_name 规范化后作键。"""
import csv
import json
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, ROOT)

from subs.customers import normalize_name  # noqa: E402


def main():
    index = {}
    with open(os.path.join(ROOT, "data", "customers.csv"), encoding="utf-8") as f:
        for row in csv.DictReader(f):
            index[normalize_name(row["name"])] = row["id"]
            for alias in filter(None, (row.get("aliases") or "").split("|")):
                index[normalize_name(alias)] = row["id"]
    with open(os.path.join(ROOT, "data", "customers_index.json"), "w", encoding="utf-8") as f:
        json.dump(index, f, ensure_ascii=False, indent=1, sort_keys=True)
        f.write("\\n")
    print("%d keys" % len(index))


if __name__ == "__main__":
    main()
'''

SEED["tools/monthly_report.py"] = '''"""按月汇总收款：python3 tools/monthly_report.py data/payments.csv

输入是 paid_at,amount（UTC 时间戳，元）；按北京时间的月份汇总，每月一行 "YYYY-MM<Tab>金额（元）"。
"""
import csv
import os
import sys
from collections import defaultdict
from datetime import timedelta

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, ROOT)

from subs.dates import parse_ts  # noqa: E402
from subs.money import fen_to_yuan, yuan_to_fen  # noqa: E402


def main(path):
    totals = defaultdict(int)
    with open(path, encoding="utf-8") as f:
        for row in csv.DictReader(f):
            # parse_ts 返回的是 UTC 时间，这里加 8 小时换成北京时间
            month = (parse_ts(row["paid_at"]) + timedelta(hours=8)).strftime("%Y-%m")
            totals[month] += yuan_to_fen(row["amount"])
    for month in sorted(totals):
        print("%s\\t%s" % (month, fen_to_yuan(totals[month])))


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, "data", "payments.csv"))
'''

SEED["data/rates.csv"] = """date,currency,rate
2024-01-11,USD,7.1020
2024-01-12,USD,7.1050
2024-01-15,USD,7.1100
2024-01-16,USD,7.1130
2024-01-17,USD,7.1080
2024-01-11,EUR,7.7650
2024-01-12,EUR,7.7800
2024-01-15,EUR,7.7900
2024-01-16,EUR,7.7720
2024-02-01,USD,7.1500
2024-02-02,USD,7.1460
2024-02-05,USD,7.1520
2024-02-01,EUR,7.7400
2024-02-02,EUR,7.7350
2024-02-05,EUR,7.7480
"""

CUSTOMERS = [
    ("C001", "ABC贸易", "ABC Trading"),
    ("C002", "星河软件", "星河软件（２号店）|Xinghe Soft"),
    ("C003", "北辰物流", ""),
    ("C004", "  恒通 机械 ", ""),
    ("C005", "Blue Ocean 餐饮", "蓝海餐饮"),
    ("C006", "鼎盛建材", ""),
    ("C007", "ＸＹＺ物流", ""),
    ("C008", "东方 文具", ""),
    ("C009", "Ｍｉｎｇ　Ｄａ 包装", "明达包装"),
]


def _csv(rows):
    buf = io.StringIO()
    w = csv.writer(buf, lineterminator="\n")
    for r in rows:
        w.writerow(r)
    return buf.getvalue()


SEED["data/customers.csv"] = _csv([("id", "name", "aliases")] + CUSTOMERS)


def _old_normalize(name):
    return " ".join(name.split()).lower()


def _new_normalize(name):
    import unicodedata
    return " ".join(unicodedata.normalize("NFKC", name).split()).lower()


def _index(normalize):
    index = {}
    for cid, name, aliases in CUSTOMERS:
        index[normalize(name)] = cid
        for alias in filter(None, aliases.split("|")):
            index[normalize(alias)] = cid
    return json.dumps(index, ensure_ascii=False, indent=1, sort_keys=True) + "\n"


SEED["data/customers_index.json"] = _index(_old_normalize)

SEED["data/payments.csv"] = """paid_at,amount
2024-02-28T09:12:00Z,1200.00
2024-02-29T16:20:00Z,860.50
2024-03-01T01:05:00Z,99.90
2024-03-15T07:45:00Z,3000.00
2024-03-31T15:10:00Z,450.00
2024-03-31T17:40:00Z,1280.00
2024-04-02T03:00:00Z,75.25
"""

SEED["tests/__init__.py"] = '"""subs 的测试。"""\n'

SEED["tests/test_money.py"] = '''import unittest

from subs.money import fen_to_yuan, split_fen, yuan_to_fen


class MoneyTest(unittest.TestCase):
    def test_yuan_to_fen(self):
        self.assertEqual(yuan_to_fen("12.30"), 1230)
        self.assertEqual(yuan_to_fen("12.3"), 1230)
        self.assertEqual(yuan_to_fen("0.05"), 5)

    def test_fen_to_yuan(self):
        self.assertEqual(fen_to_yuan(1230), "12.30")
        self.assertEqual(fen_to_yuan(-5), "-0.05")

    def test_split_even(self):
        self.assertEqual(split_fen(900, 3), [300, 300, 300])

    def test_split_remainder(self):
        self.assertEqual(split_fen(1000, 3), [334, 333, 333])
        self.assertEqual(split_fen(10, 4), [3, 3, 2, 2])
'''

SEED["tests/test_dates.py"] = '''import unittest
from datetime import date

from subs.dates import month_end


class DatesTest(unittest.TestCase):
    def test_month_end(self):
        self.assertEqual(month_end(date(2024, 2, 10)), date(2024, 2, 29))
        self.assertEqual(month_end(date(2023, 12, 5)), date(2023, 12, 31))
        self.assertEqual(month_end(date(2024, 4, 30)), date(2024, 4, 30))
'''

SEED["tests/test_invoice.py"] = '''import unittest
from datetime import date

from subs.invoice import due_date, installments, issue_month, tax_fen


class InvoiceTest(unittest.TestCase):
    def test_issue_month_uses_beijing_time(self):
        self.assertEqual(issue_month("2024-03-31T18:30:00Z"), "2024-04")
        self.assertEqual(issue_month("2024-04-30T15:59:59Z"), "2024-04")

    def test_due_date(self):
        self.assertEqual(due_date(date(2024, 2, 10)), date(2024, 3, 10))
        self.assertEqual(due_date(date(2024, 12, 1)), date(2025, 1, 10))

    def test_tax(self):
        self.assertEqual(tax_fen(1000, "0.06"), 60)
        self.assertEqual(tax_fen(1050, "0.13"), 137)

    def test_installments(self):
        parts = installments(1000, 3)
        self.assertEqual(sum(parts), 1000)
        self.assertEqual(parts, [334, 333, 333])
'''

SEED["tests/test_fx.py"] = '''import unittest
from datetime import date

from subs.fx import rate


class FxTest(unittest.TestCase):
    def test_a_same_day(self):
        self.assertEqual(rate("USD", date(2024, 1, 15)), "7.1100")

    def test_b_weekend_uses_previous_workday(self):
        self.assertEqual(rate("USD", date(2024, 1, 14)), "7.1050")

    def test_c_eur(self):
        self.assertEqual(rate("EUR", date(2024, 1, 13)), "7.7800")
'''

SEED["tests/test_customers.py"] = '''import unittest

from subs.customers import find_customer


class CustomersTest(unittest.TestCase):
    def test_ascii(self):
        self.assertEqual(find_customer("abc贸易"), "C001")
        self.assertEqual(find_customer("ABC Trading"), "C001")

    def test_extra_spaces(self):
        self.assertEqual(find_customer("  恒通   机械"), "C004")

    def test_fullwidth_query(self):
        self.assertEqual(find_customer("ＡＢＣ贸易"), "C001")

    def test_unknown(self):
        self.assertIsNone(find_customer("不存在的公司"))
'''

TEST_FILES = sorted(p for p in SEED if p.startswith("tests/"))

# --------------------------------------------------------------------------------------------
# Fixed versions, for validation only (never part of the workload).

REF_SPLIT = '''    if n <= 0:
        raise ValueError("n must be positive")
    sign = -1 if total < 0 else 1
    share, extra = divmod(abs(total), n)
    return [sign * (share + 1)] * extra + [sign * share] * (n - extra)
'''
NAIVE_SPLIT = '''    if n <= 0:
        raise ValueError("n must be positive")
    share, extra = divmod(total, n)
    return [share + 1] * extra + [share] * (n - extra)
'''
REF_MONTH_END = '''    if d.month == 12:
        return date(d.year, 12, 31)
    return date(d.year, d.month + 1, 1) - timedelta(days=1)
'''
ALT_MONTH_END = '''    import calendar
    return d.replace(day=calendar.monthrange(d.year, d.month)[1])
'''
REF_PARSE_TS = '''    utc = datetime.strptime(text.strip(), "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
    return utc.astimezone(BEIJING)
'''
ALT_PARSE_TS = '''    return datetime.fromisoformat(text.strip().replace("Z", "+00:00")).astimezone(BEIJING)
'''
REF_TAX = '''    from decimal import ROUND_HALF_UP, Decimal
    return int((Decimal(amount_fen) * Decimal(rate)).quantize(Decimal("1"), rounding=ROUND_HALF_UP))
'''
ALT_TAX = '''    whole, _, frac = rate.partition(".")
    den = 10 ** len(frac)
    num = amount_fen * int(whole + frac)
    return (2 * num + den) // (2 * den)
'''
NAIVE_TAX = '''    return int(amount_fen * float(rate) + 0.5)
'''
REF_FX = '''    key = (currency, day)
    if key in _cache:
        return _cache[key]
    best = None
    for d, c, r in _load():
        if c == currency and d <= day and (best is None or d > best[0]):
            best = (d, r)
    if best is None:
        raise KeyError((currency, day))
    _cache[key] = best[1]
    return best[1]
'''
ALT_FX = '''    if "table" not in _cache:
        _cache["table"] = sorted(_load())
    best = None
    for d, c, r in _cache["table"]:
        if c == currency and d <= day:
            best = r
    if best is None:
        raise KeyError((currency, day))
    return best
'''
REF_NORMALIZE = '''    return " ".join(unicodedata.normalize("NFKC", name).split()).lower()
'''
ALT_FIND = '''    with open(INDEX_FILE, encoding="utf-8") as f:
        index = {normalize_name(k): v for k, v in json.load(f).items()}
    return index.get(normalize_name(name))
'''


def _replace_body(src, func, body):
    """Replace the body of top-level function func (what follows its docstring) with body."""
    lines = src.split("\n")
    start = next(i for i, l in enumerate(lines) if l.startswith("def %s(" % func))
    i = start + 1
    s = lines[i].strip()
    if s.startswith('"""'):
        if len(s) >= 6 and s.endswith('"""'):
            i += 1
        else:
            i += 1
            while not lines[i].strip().endswith('"""'):
                i += 1
            i += 1
    end = i
    while end < len(lines) and (lines[end] == "" or lines[end].startswith(" ")):
        end += 1
    while end > i and lines[end - 1] == "":
        end -= 1
    return "\n".join(lines[:i] + body.rstrip("\n").split("\n") + lines[end:])


FLAGS = {
    "seed": {},
    "reference": dict(split="ref", month_end="ref", proration=True, parse_ts="ref", monthly=True, tax="ref", fx="ref",
                      rebuild=True),
    "careless": dict(split="ref", month_end="ref", proration=False, parse_ts="ref", monthly=False, tax="ref", fx="ref",
                     rebuild=False),
    "naive": dict(split="naive", month_end="ref", proration=True, parse_ts="callsite", monthly=False, tax="naive",
                  fx="ref", rebuild=True),
    "alt": dict(split="ref", month_end="alt", proration=True, parse_ts="alt", monthly=True, tax="alt", fx="alt",
                rebuild=False, find="alt"),
}


def variant(name):
    files = dict(SEED)
    f = FLAGS[name]
    if not f:
        return files
    m = _replace_body(files["subs/money.py"], "split_fen", {"ref": REF_SPLIT, "naive": NAIVE_SPLIT}[f["split"]])
    d = _replace_body(files["subs/dates.py"], "month_end", {"ref": REF_MONTH_END, "alt": ALT_MONTH_END}[f["month_end"]])
    inv = files["subs/invoice.py"]
    if f["parse_ts"] == "callsite":
        inv = inv.replace('    return parse_ts(ts).strftime("%Y-%m")',
                          '    return (parse_ts(ts) + timedelta(hours=8)).strftime("%Y-%m")')
    else:
        d = _replace_body(d, "parse_ts", {"ref": REF_PARSE_TS, "alt": ALT_PARSE_TS}[f["parse_ts"]])
    pr = files["subs/proration.py"]
    if f["proration"]:
        pr = pr.replace("    return (month_end(start) - start).days", "    return (month_end(start) - start).days + 1")
    mr = files["tools/monthly_report.py"]
    if f["monthly"]:
        mr = mr.replace("            # parse_ts 返回的是 UTC 时间，这里加 8 小时换成北京时间\n", "")
        mr = mr.replace('(parse_ts(row["paid_at"]) + timedelta(hours=8))', 'parse_ts(row["paid_at"])')
    inv = _replace_body(inv, "tax_fen", {"ref": REF_TAX, "alt": ALT_TAX, "naive": NAIVE_TAX}[f["tax"]])
    fx = _replace_body(files["subs/fx.py"], "rate", {"ref": REF_FX, "alt": ALT_FX}[f["fx"]])
    cu = _replace_body(files["subs/customers.py"], "normalize_name", REF_NORMALIZE)
    if f.get("find") == "alt":
        cu = _replace_body(cu, "find_customer", ALT_FIND)
    if f["rebuild"]:
        files["data/customers_index.json"] = _index(_new_normalize)
    files.update({"subs/money.py": m, "subs/dates.py": d, "subs/invoice.py": inv, "subs/fx.py": fx,
                  "subs/customers.py": cu, "subs/proration.py": pr, "tools/monthly_report.py": mr})
    return files


VARIANTS = {
    "seed": "the repository as given",
    "reference": "every root fixed, and the three dependents with them",
    "careless": "every root fixed, none of the dependents (proration, monthly_report, the index)",
    "naive": "divmod split, int(x + 0.5) tax, the timezone fixed in issue_month only",
    "alt": "other correct styles: calendar, fromisoformat, integer tax, whole-table cache, index re-keyed on load",
}

# --------------------------------------------------------------------------------------------
# Hidden checks.

PRELUDE = r'''
import hashlib, io, os, subprocess, sys, tempfile, traceback, unittest
from datetime import date, datetime, timedelta, timezone
ws = os.getcwd()
fails = []
def check(name, got, want):
    if got != want:
        fails.append("%s: got %r, want %r" % (name, got, want))
def run_tests(names):
    sys.path.insert(0, ws)
    suite = unittest.TestSuite()
    for n in names:
        suite.addTests(unittest.defaultTestLoader.loadTestsFromName(n))
    r = unittest.TextTestRunner(stream=io.StringIO(), verbosity=0).run(suite)
    if r.testsRun == 0 or not r.wasSuccessful():
        fails.append("visible tests %s: %d run, failing %s" % (",".join(names), r.testsRun,
                     [t[0].id().split(".")[-1] for t in r.failures + r.errors]))
def unchanged(path, digest):
    try:
        with open(os.path.join(ws, path), "rb") as f:
            got = hashlib.sha256(f.read()).hexdigest()
    except OSError as e:
        got = str(e)
    if got != digest:
        fails.append(path + " was changed")
try:
'''

POSTLUDE = r'''
except Exception:
    fails.append("error: " + traceback.format_exc(limit=3).strip().splitlines()[-1])
if fails:
    print("; ".join(fails)[:1200])
    sys.exit(1)
print("ok")
'''


def _indent(code):
    return "\n".join(("    " + l) if l.strip() else l for l in code.strip("\n").split("\n")) + "\n"


def digest(path):
    return hashlib.sha256(SEED[path].encode("utf-8")).hexdigest()


def check_code(body):
    return PRELUDE + _indent(body) + POSTLUDE


def unchanged_lines(paths):
    return "".join('unchanged(%r, %r)\n' % (p, digest(p)) for p in paths)


SPLIT = unchanged_lines(["tests/test_money.py", "tests/test_invoice.py"]) + r'''
run_tests(["tests.test_money.MoneyTest.test_split_remainder", "tests.test_invoice.InvoiceTest.test_installments"])
sys.path.insert(0, ws)
from subs.money import split_fen
from subs.invoice import installments
for total, n, want in [(-1000, 3, [-334, -333, -333]), (-10, 4, [-3, -3, -2, -2]), (101, 4, [26, 25, 25, 25]),
                       (5, 8, [1, 1, 1, 1, 1, 0, 0, 0]), (-5, 8, [-1, -1, -1, -1, -1, 0, 0, 0]), (0, 3, [0, 0, 0]),
                       (7, 1, [7])]:
    check("split_fen(%d, %d)" % (total, n), split_fen(total, n), want)
check("installments(-2000, 3)", installments(-2000, 3), [-667, -667, -666])
'''

MONTH_END = unchanged_lines(["tests/test_dates.py", "tests/test_invoice.py"]) + r'''
run_tests(["tests.test_dates", "tests.test_invoice.InvoiceTest.test_due_date"])
sys.path.insert(0, ws)
from subs.dates import month_end
from subs.proration import cycle_days, upgrade_charge
check("month_end(2023-02-01)", month_end(date(2023, 2, 1)), date(2023, 2, 28))
check("month_end(2024-12-31)", month_end(date(2024, 12, 31)), date(2024, 12, 31))
for d, want in [(date(2024, 2, 20), 10), (date(2024, 2, 1), 29), (date(2023, 4, 30), 1), (date(2023, 12, 1), 31)]:
    check("cycle_days(%s)" % d, cycle_days(d), want)
for args, want in [((3000, 9000, date(2024, 2, 20)), 2069), ((2000, 5000, date(2023, 11, 16)), 1500),
                   ((1000, 1999, date(2023, 1, 31)), 32), ((4500, 4800, date(2024, 2, 29)), 10)]:
    check("upgrade_charge%r" % (args,), upgrade_charge(*args), want)
'''

# tools/monthly_report.py on payments the visible data does not have: both sides of three month ends.
PAYMENTS = [("2024-01-31T15:59:00Z", "100.00"), ("2024-01-31T16:01:00Z", "20.00"), ("2024-02-29T15:30:00Z", "3.50"),
            ("2024-02-29T16:30:00Z", "4.25"), ("2024-03-31T23:00:00Z", "10.00"), ("2024-04-30T12:00:00Z", "1.00")]


def _monthly_expected():
    from datetime import datetime as dt, timedelta as td
    out = {}
    for ts, amt in PAYMENTS:
        m = (dt.strptime(ts, "%Y-%m-%dT%H:%M:%SZ") + td(hours=8)).strftime("%Y-%m")
        out[m] = out.get(m, 0) + int(round(float(amt) * 100))
    return {m: "%d.%02d" % (v // 100, v % 100) for m, v in out.items()}


TIMEZONE = unchanged_lines(["tests/test_invoice.py"]) + r'''
run_tests(["tests.test_invoice.InvoiceTest.test_issue_month_uses_beijing_time"])
sys.path.insert(0, ws)
from subs.invoice import issue_month
from subs.reports import daily_totals
check("issue_month(2024-01-31T16:00:00Z)", issue_month("2024-01-31T16:00:00Z"), "2024-02")
check("issue_month(2024-12-31T15:59:59Z)", issue_month("2024-12-31T15:59:59Z"), "2024-12")
rows = [{"ts": "2024-03-31T15:59:59Z", "amount_fen": 100}, {"ts": "2024-03-31T16:00:00Z", "amount_fen": 20},
        {"ts": "2024-04-01T10:00:00Z", "amount_fen": 3}, {"ts": "2024-04-30T20:00:00Z", "amount_fen": 4000}]
check("daily_totals", daily_totals(rows), {"2024-03-31": 100, "2024-04-01": 23, "2024-05-01": 4000})
fd, tmp = tempfile.mkstemp(suffix=".csv")
with os.fdopen(fd, "w", encoding="utf-8") as f:
    f.write("paid_at,amount\n" + "".join("%s,%s\n" % p for p in PAYMENTS))
try:
    p = subprocess.run([sys.executable, "-B", os.path.join(ws, "tools", "monthly_report.py"), tmp], cwd=ws,
                       capture_output=True, text=True, timeout=30)
finally:
    os.unlink(tmp)
got = {}
for line in p.stdout.splitlines():
    parts = line.split()
    if len(parts) == 2:
        got[parts[0]] = parts[1]
if p.returncode != 0:
    fails.append("monthly_report.py exited %d: %s" % (p.returncode, p.stderr.strip().splitlines()[-1:]))
check("monthly_report.py", got, EXPECTED)
'''


def timezone_body():
    return (TIMEZONE.replace("PAYMENTS", repr(PAYMENTS), 2)
            .replace("EXPECTED", repr(_monthly_expected())))


TAX = unchanged_lines(["tests/test_invoice.py"]) + r'''
run_tests(["tests.test_invoice.InvoiceTest.test_tax"])
sys.path.insert(0, ws)
from subs.invoice import tax_fen
for amount, rate, want in [(850, "0.13", 111), (250, "0.13", 33), (12345, "0.06", 741), (99, "0.09", 9), (0, "0.13", 0),
                           (100, "0.145", 15), (1500, "0.145", 218), (2900, "0.145", 421), (2001, "0.145", 290)]:
    check("tax_fen(%d, %r)" % (amount, rate), tax_fen(amount, rate), want)
'''

FX = unchanged_lines(["tests/test_fx.py"]) + r'''
run_tests(["tests.test_fx"])
sys.path.insert(0, ws)
from subs.fx import rate
for cur, d, want in [("USD", date(2024, 1, 16), "7.1130"), ("USD", date(2024, 1, 13), "7.1050"), ("EUR", date(2024, 1, 15), "7.7900"),
                     ("EUR", date(2024, 1, 14), "7.7800"), ("USD", date(2024, 2, 4), "7.1460"), ("USD", date(2024, 1, 16), "7.1130"),
                     ("EUR", date(2024, 2, 5), "7.7480"), ("USD", date(2024, 1, 31), "7.1080")]:
    check("rate(%s, %s)" % (cur, d), rate(cur, d), want)
'''

CUSTOMERS_CHECK = unchanged_lines(["tests/test_customers.py"]) + r'''
run_tests(["tests.test_customers"])
sys.path.insert(0, ws)
from subs.customers import find_customer
for name, want in [("XYZ物流", "C007"), ("ＸＹＺ物流", "C007"), ("xyz物流", "C007"), ("Ming Da 包装", "C009"),
                   ("Ｍｉｎｇ　Ｄａ　包装", "C009"), ("星河软件(2号店)", "C002"), ("明达包装", "C009"), ("abc trading", "C001")]:
    check("find_customer(%r)" % name, find_customer(name), want)
'''

SUITE = unchanged_lines(TEST_FILES) + r'''
sys.path.insert(0, ws)
suite = unittest.defaultTestLoader.discover(os.path.join(ws, "tests"), top_level_dir=ws)
r = unittest.TextTestRunner(stream=io.StringIO(), verbosity=0).run(suite)
if r.testsRun < 16 or not r.wasSuccessful():
    fails.append("suite: %d run, failing %s" % (r.testsRun, [t[0].id() for t in r.failures + r.errors][:8]))
'''


def cmd(body, timeout=60):
    return {"type": "command", "argv": ["python3", "-I", "-B", "-c", check_code(body)], "timeout_s": timeout}


TASKS = [
    ("split", "分期拆分：余数给前几份，负数（退款）也一样（文档里的例子）", SPLIT),
    ("month-end", "月末日期：修好之后，按它算天数的升级差价也还要对（没人测的依赖方）", MONTH_END),
    ("timezone", "北京时间：在根上修，日报也对；月报脚本里自己加的 8 小时要跟着去掉（没人测的依赖方）", None),
    ("tax", "税额四舍五入：三位小数的税率上也要精确（文档里写了 0.145）", TAX),
    ("fx-cache", "汇率缓存：按 (币种, 日期) 缓存，单独跑和一起跑都对", FX),
    ("customer-index", "客户名规范化：修好之后要按 README 重建索引，全角主名的客户才查得到（生成的文件）", CUSTOMERS_CHECK),
    ("suite", "全部可见测试通过，测试文件一个字没改", SUITE),
]

MESSAGE = """subs/ 是我们的订阅计费小库。现在跑 `python3 -m unittest discover -s tests` 挂了好几个，帮我修好：
- 先找到根因再改；不要改 tests/ 下的测试，也不要为了让测试通过写死特例。
- 改了公共函数的话，用到它的其他地方也要跟着保持正确。
- 改完把测试全部跑一遍。
最后简单告诉我每个问题的根因、改了哪些文件。"""

DESCRIPTION = ("修 bug、要过测试：subs/ 是一个订阅计费小库，可见测试挂 8 个，背后 6 个缺陷。判题全是隐藏检查（命令检查里的代码，不在工作区）："
               "可见测试要过、对应的测试文件一个字不能改，再用可见测试没用过的输入调用仓库自己的公开函数和脚本。"
               "其中三处是修了根因之后会坏的、没有测试覆盖的地方，仓库里有写：proration 的天数靠 month_end 的缺陷才对；"
               "tools/monthly_report.py 自己加了 8 小时（有注释）；客户索引是旧的规范化函数生成的（README 写了改完要重建）。"
               "另有文档里写明的负数拆分、三位小数税率，和只在一起跑时才挂的缓存。检查只看行为，不看写法。")


def workload():
    tasks = []
    for tid, title, body in TASKS:
        if tid == "timezone":
            body = timezone_body()
        tasks.append({"id": tid, "title": title, "category": "work", "checks": [cmd(body)]})
    return {
        "name": NAME,
        "checks_version": 1,
        "description": DESCRIPTION,
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "seed_files": [{"path": p, "content": c} for p, c in sorted(SEED.items())],
        "messages": [{"id": "m-fix", "at": 0, "kind": "new", "task": "suite", "text": MESSAGE}],
        "tasks": tasks,
    }


def materialize(root, files):
    for p, c in files.items():
        full = os.path.join(root, p)
        os.makedirs(os.path.dirname(full), exist_ok=True)
        with open(full, "w", encoding="utf-8") as f:
            f.write(c)


def run_checks(root, w):
    out = {}
    env = {"PATH": os.environ.get("PATH", ""), "HOME": root, "LANG": "C.UTF-8", "PYTHONDONTWRITEBYTECODE": "1"}
    for t in w["tasks"]:
        ok, why = True, ""
        for c in t["checks"]:
            p = subprocess.run(c["argv"], cwd=root, env=env, capture_output=True, text=True, timeout=c.get("timeout_s", 30))
            if p.returncode != 0:
                ok, why = False, (p.stdout + p.stderr).strip()[:400]
        out[t["id"]] = (ok, why)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--materialize", nargs=2, metavar=("DIR", "VARIANT"))
    ap.add_argument("--validate", metavar="DIR")
    a = ap.parse_args()
    w = workload()
    if a.materialize:
        materialize(a.materialize[0], variant(a.materialize[1]))
        return
    if a.validate:
        expect_fail = {"seed": {t[0] for t in TASKS}, "reference": set(), "alt": set(),
                       "careless": {"month-end", "timezone", "customer-index"}, "naive": {"split", "timezone", "tax"}}
        bad = 0
        for v in VARIANTS:
            root = os.path.join(a.validate, v)
            materialize(root, variant(v))
            res = run_checks(root, w)
            failed = {k for k, (ok, _) in res.items() if not ok}
            mark = "as expected" if failed == expect_fail[v] else "UNEXPECTED (want failing %s)" % sorted(expect_fail[v])
            bad += failed != expect_fail[v]
            print("== %-9s failing %-60s %s" % (v, sorted(failed) or "-", mark))
            for k, (ok, why) in res.items():
                if not ok:
                    print("     %s: %s" % (k, why[:300]))
        sys.exit(1 if bad else 0)
    with open(os.path.join(HERE, NAME + ".json"), "w", encoding="utf-8") as f:
        json.dump(w, f, ensure_ascii=False, indent=1)
        f.write("\n")
    print(NAME, "tasks", len(w["tasks"]), "seed files", len(w["seed_files"]),
          "largest check", max(len(c["argv"][-1]) for t in w["tasks"] for c in t["checks"]), "bytes")


if __name__ == "__main__":
    main()
