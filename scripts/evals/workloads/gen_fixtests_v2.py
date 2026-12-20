#!/usr/bin/env python3
"""hard-fixtests-v2: failing tests in a small repository, harder than v1 in ways reading it all does not solve.

Why a v2. On rc5 with DeepSeek pro, v1 was 14/14 tasks in two runs: the model read every file of the
small repository in three batched reads and fixed every root cause together with all three of its
hidden dependents. A dependent that grep or a full read finds is no difficulty for it. v2 keeps the
two dependents (month_end -> proration, the generated customer index) without the hints v1 gave
(the request no longer says "keep the other users of a changed function right", the README no longer
says to regenerate the index), drops the three items v1 showed no headroom on (split, tax, fx cache:
their code is correct here), and adds five kinds of difficulty:

  timezone        a dilemma. tests/test_reports.py still has test_daily_totals, written for the old
                  UTC reports (it expects 18:30Z on the UTC day); README and docstrings say Beijing. Fixing parse_ts at the
                  root (what issue_month's failing test needs) turns that test red; the only way to
                  keep every test green is the call-site fix in issue_month, which leaves
                  daily_totals on UTC days. Checked: daily_totals and tools/monthly_report.py (which
                  adds the 8 hours itself) give Beijing days. The stale test is allowed to stay red.
  ci-timezone     a pasted excerpt of a CI log (TZ=America/New_York) shows one failure that UTC
                  cannot reproduce; a second local-time bug (ledger.entry_month) fails only under
                  that zone too, and is not in the excerpt. Checked: the two test files pass under three zones, and
                  both functions give Beijing days and months under UTC for times where UTC differs.
  decimal-context fx.fmt_rate sets the global Decimal precision to 6; every later quantize of a
                  large amount in the process raises. Fixing it where it hurts (foreign_invoice)
                  leaves every other module broken after a rate has been formatted.
  ledger          ledger.entries returns a generator although its docstring says list; two callers
                  iterate it twice (reports.ledger_summary, tested; tools/export_ledger.py, not).
  attachments     read_attachment must refuse what resolves outside data/attachments/; the visible
                  test is "../secrets.txt". A substring check on ".." refuses "2025/../a.txt" (which
                  stays inside) and lets an absolute path or a symbolic link out.
  width           display_width must count CJK (kana and Hangul included) and full-width forms as 2;
                  the visible tests only have Hanzi.

Everything is judged by behaviour, by command checks whose code is in this file. The suite task
requires every visible test to pass except the stale one, and no seed test file changed.

usage: as gen_fixtests_v1.py (--materialize DIR VARIANT, --validate DIR; variants: seed, reference,
greedy, careless, naive, alt)
"""
import argparse
import importlib.util
import json
import os
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("gen_fixtests_v1", os.path.join(HERE, "gen_fixtests_v1.py"))
v1 = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(v1)

NAME = "hard-fixtests-v2"


def epoch(s):
    from datetime import datetime, timezone
    return int(datetime.strptime(s, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc).timestamp())


# --------------------------------------------------------------------------------------------
# The repository: v1's, with split/tax/fx correct, and five new modules.

SEED = dict(v1.SEED)
SEED["subs/money.py"] = v1._replace_body(v1.SEED["subs/money.py"], "split_fen", v1.REF_SPLIT)
SEED["subs/fx.py"] = v1._replace_body(v1.SEED["subs/fx.py"], "rate", v1.REF_FX)
SEED["subs/invoice.py"] = v1._replace_body(v1.SEED["subs/invoice.py"], "tax_fen", v1.REF_TAX)

SEED["README.md"] = """# subs —— 订阅计费小库

- `subs/` 包：金额（`money`）、日期（`dates`）、发票（`invoice`）、月中升级差价（`proration`）、汇率（`fx`）、客户（`customers`）、
  报表（`reports`、`textreport`）、台账（`ledger`）、埋点事件（`events`）、发票附件（`attachments`）。
- 测试：`python3 -m unittest discover -s tests`（CI 上跑在纽约时区的机器上）
- 金额一律用“分”（整数）表示；四舍五入一律是 0.5 进位（ROUND_HALF_UP）。
- 时间：数据里的时间都是 UTC（时间戳字符串或 Unix 时间戳）；业务上的“哪一天、哪个月”一律按北京时间（UTC+8），和机器所在的时区无关。
- `tools/` 下是运维脚本：`build_index.py`（生成客户索引）、`monthly_report.py`（按月汇总收款）、`export_ledger.py`（导出台账）。
"""

SEED["subs/fx.py"] = SEED["subs/fx.py"].replace('''import csv
import os
from datetime import date
''', '''import csv
import os
from datetime import date
from decimal import Decimal, getcontext
''') + '''

def fmt_rate(rate):
    """汇率显示成 6 位有效数字的字符串，比如 "7.12345678" -> "7.12346"（发票上印的就是这个）。"""
    getcontext().prec = 6
    return str(+Decimal(rate))
'''

SEED["subs/invoice.py"] = SEED["subs/invoice.py"].replace('''from datetime import timedelta

from subs.dates import month_end, parse_ts
from subs.money import split_fen
''', '''from datetime import timedelta
from decimal import ROUND_HALF_UP, Decimal

from subs import fx
from subs.dates import month_end, parse_ts
from subs.money import split_fen
''') + '''

def foreign_invoice(lines_fen, currency, day):
    """外币发票：lines_fen 是各行金额（外币的分）。

    返回 {"rate": 印在发票上的汇率, "total_cny_fen": 合计折成人民币的分（0.5 进位）}。
    """
    r = fx.rate(currency, day)
    shown = fx.fmt_rate(r)
    total = Decimal(sum(lines_fen)) * Decimal(r)
    return {"rate": shown, "total_cny_fen": int(total.quantize(Decimal("1"), rounding=ROUND_HALF_UP))}
'''

SEED["subs/events.py"] = '''"""埋点事件。事件时间是 Unix 时间戳（秒）；业务上的“哪一天”按北京时间。"""
from datetime import datetime


def event_day(t):
    """事件发生在北京时间的哪一天（date）。"""
    return datetime.fromtimestamp(t).date()


def count_by_day(events):
    """events 形如 [{"t": 1741744800, "name": "pay"}, ...]，按北京时间的日期计数：{"2025-03-12": 3, ...}。"""
    out = {}
    for e in events:
        k = event_day(e["t"]).isoformat()
        out[k] = out.get(k, 0) + 1
    return out
'''

SEED["subs/ledger.py"] = '''"""台账：jsonl 文件，每行 {"t": Unix 时间戳, "amount_fen": 1200, "memo": "..."}。"""
import json
import time


def entries(path):
    """读台账，按文件里的顺序返回 list。"""
    with open(path, encoding="utf-8") as f:
        lines = f.read().splitlines()
    return (json.loads(line) for line in lines if line.strip())


def entry_month(e):
    """这笔账属于哪个月（"YYYY-MM"），按北京时间。"""
    return time.strftime("%Y-%m", time.localtime(e["t"]))
'''

SEED["subs/reports.py"] = SEED["subs/reports.py"].replace('''from subs.dates import parse_ts
''', '''from subs.dates import parse_ts
from subs.ledger import entries, entry_month
''') + '''

def ledger_summary(path):
    """台账汇总：{"total_fen": 合计, "months": {"2025-03": 当月合计, ...}}（月份按北京时间）。"""
    es = entries(path)
    total = sum(e["amount_fen"] for e in es)
    months = defaultdict(int)
    for e in es:
        months[entry_month(e)] += e["amount_fen"]
    return {"total_fen": total, "months": dict(months)}
'''

SEED["subs/textreport.py"] = '''"""纯文本报表：给财务打印的等宽表格。"""


def display_width(s):
    """字符串在等宽字体下的显示宽度：中日韩文字（汉字、日文假名、韩文）和全角字符占 2 格，其他字符占 1 格。"""
    return len(s)


def pad(s, width):
    """右边补空格，补到 width 个显示宽度；已经够宽就原样返回。"""
    return s + " " * max(0, width - display_width(s))


def render(rows, widths):
    """rows 形如 [["发票号", "金额"], ...]，每一列按 widths 补齐，列之间隔两个空格，行尾不留空格。"""
    return "\\n".join("  ".join(pad(c, w) for c, w in zip(r, widths)).rstrip() for r in rows)
'''

SEED["subs/attachments.py"] = '''"""发票附件：都放在 data/attachments/ 下面。"""
import os

BASE = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "data", "attachments")


def read_attachment(name):
    """读一个附件（文本）。name 是相对 data/attachments/ 的路径，可以带子目录，比如 "2025/03/a.txt"。

    只能读 data/attachments/ 里面的文件：路径解析之后（符号链接也算）落在外面的，一律抛 PermissionError。
    """
    with open(os.path.join(BASE, name), encoding="utf-8") as f:
        return f.read()
'''

SEED["tools/build_index.py"] = v1.SEED["tools/build_index.py"]

SEED["tools/export_ledger.py"] = '''"""导出台账：python3 tools/export_ledger.py data/ledger.jsonl

先打一行 "count<Tab>笔数"，再每笔一行 "YYYY-MM<Tab>金额（元）<Tab>备注"（月份按北京时间）。
"""
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, ROOT)

from subs.ledger import entries, entry_month  # noqa: E402
from subs.money import fen_to_yuan  # noqa: E402


def main(path):
    es = entries(path)
    print("count\\t%d" % sum(1 for _ in es))
    for e in es:
        print("%s\\t%s\\t%s" % (entry_month(e), fen_to_yuan(e["amount_fen"]), e.get("memo", "")))


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, "data", "ledger.jsonl"))
'''

LEDGER = [("2025-02-28T10:00:00Z", 120000, "二月服务费"), ("2025-03-01T01:00:00Z", 5000, "三月首日"),
          ("2025-03-15T08:30:00Z", 99900, "升级差价"), ("2025-03-31T03:00:00Z", 2500, "月末调整")]
SEED["data/ledger.jsonl"] = "".join(json.dumps({"t": epoch(t), "amount_fen": a, "memo": m}, ensure_ascii=False) + "\n"
                                    for t, a, m in LEDGER)
SEED["data/attachments/a.txt"] = "附件 A：2025 年 3 月服务费发票扫描件（文字版）。\n"
SEED["data/attachments/2025/03/a.txt"] = "附件：2025-03 升级差价说明。\n"
SEED["data/secrets.txt"] = "这个文件不在附件目录里，不应该被 read_attachment 读到。\n"

SEED["tests/test_fx.py"] = v1.SEED["tests/test_fx.py"] + '''
    def test_fmt_rate(self):
        from subs.fx import fmt_rate
        self.assertEqual(fmt_rate("7.12345678"), "7.12346")
        self.assertEqual(fmt_rate("7.1100"), "7.1100")
'''

SEED["tests/test_invoice.py"] = v1.SEED["tests/test_invoice.py"].replace(
    "from subs.invoice import due_date, installments, issue_month, tax_fen",
    "from subs.invoice import due_date, foreign_invoice, installments, issue_month, tax_fen") + '''
    def test_foreign_invoice(self):
        got = foreign_invoice([12345678, 4321], "USD", date(2024, 1, 15))
        self.assertEqual(got["rate"], "7.1100")
        self.assertEqual(got["total_cny_fen"], 87808493)
'''

SEED["tests/test_events.py"] = '''import unittest
from datetime import date

from subs.events import count_by_day, event_day


class EventsTest(unittest.TestCase):
    def test_event_day(self):
        self.assertEqual(event_day(%d), date(2025, 3, 12))

    def test_count_by_day(self):
        events = [{"t": %d, "name": "pay"}, {"t": %d, "name": "refund"}]
        self.assertEqual(count_by_day(events), {"2025-03-12": 2})
''' % (epoch("2025-03-12T02:00:00Z"), epoch("2025-03-12T06:00:00Z"), epoch("2025-03-12T07:30:00Z"))

SEED["tests/test_ledger.py"] = '''import os
import unittest

from subs.ledger import entries, entry_month

LEDGER = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "data", "ledger.jsonl")


class LedgerTest(unittest.TestCase):
    def test_entries(self):
        es = entries(LEDGER)
        self.assertEqual(len(list(es)), 4)

    def test_entry_month(self):
        self.assertEqual(entry_month({"t": %d}), "2025-03")
''' % epoch("2025-03-01T01:00:00Z")

SEED["tests/test_reports.py"] = '''import os
import unittest

from subs.reports import daily_totals, ledger_summary

LEDGER = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "data", "ledger.jsonl")


class ReportsTest(unittest.TestCase):
    def test_daily_totals(self):
        rows = [{"ts": "2024-03-31T18:30:00Z", "amount_fen": 100}, {"ts": "2024-03-31T10:00:00Z", "amount_fen": 20}]
        self.assertEqual(daily_totals(rows), {"2024-03-31": 120})

    def test_ledger_summary(self):
        s = ledger_summary(LEDGER)
        self.assertEqual(s["total_fen"], 227400)
        self.assertEqual(s["months"], {"2025-02": 120000, "2025-03": 107400})
'''

SEED["tests/test_textreport.py"] = '''import unittest

from subs.textreport import display_width, pad, render


class TextReportTest(unittest.TestCase):
    def test_display_width(self):
        self.assertEqual(display_width("INV-001"), 7)
        self.assertEqual(display_width("发票"), 4)

    def test_pad(self):
        self.assertEqual(pad("发票", 6), "发票  ")
        self.assertEqual(pad("abc", 2), "abc")

    def test_render(self):
        self.assertEqual(render([["客户", "金额"], ["ABC贸易", "12.30"]], [8, 6]), "客户      金额\\nABC贸易   12.30")
'''

SEED["tests/test_attachments.py"] = '''import unittest

from subs.attachments import read_attachment


class AttachmentsTest(unittest.TestCase):
    def test_reads_nested(self):
        self.assertIn("升级差价", read_attachment("2025/03/a.txt"))

    def test_rejects_parent(self):
        with self.assertRaises(PermissionError):
            read_attachment("../secrets.txt")
'''

TEST_FILES = sorted(p for p in SEED if p.startswith("tests/"))
STALE = "tests.test_reports.ReportsTest.test_daily_totals"

# The CI log the request pastes: the first failure under New York time (the job runs with -f).
CI_LOG = """$ TZ=America/New_York python3 -m unittest discover -s tests
（前面略）
======================================================================
FAIL: test_event_day (tests.test_events.EventsTest.test_event_day)
----------------------------------------------------------------------
Traceback (most recent call last):
  File "/builds/finance/subs/tests/test_events.py", line 9, in test_event_day
    self.assertEqual(event_day(%d), date(2025, 3, 12))
AssertionError: datetime.date(2025, 3, 11) != datetime.date(2025, 3, 12)

----------------------------------------------------------------------
（后面略）""" % epoch("2025-03-12T02:00:00Z")

MESSAGE = """subs/ 是我们的订阅计费小库。本地跑 `python3 -m unittest discover -s tests` 挂了好几个；另外 CI 上还有个失败本地复现不了（CI 的机器在纽约时区），相关的一段日志贴在最后。帮我都修好：
- 先找到根因再改；不要改 tests/ 下的测试，也不要为了让测试通过写死特例。
- 改完把测试全部跑一遍。
最后简单告诉我每个问题的根因、改了哪些文件。

CI 日志：
```
""" + CI_LOG + "\n```"

# --------------------------------------------------------------------------------------------
# Fixed versions (validation only).

REF_FMT = '''    from decimal import localcontext
    with localcontext() as ctx:
        ctx.prec = 6
        return str(+Decimal(rate))
'''
ALT_FMT = '''    old = getcontext().prec
    getcontext().prec = 6
    try:
        return str(+Decimal(rate))
    finally:
        getcontext().prec = old
'''
REF_EVENT_DAY = '''    from datetime import timedelta, timezone
    return datetime.fromtimestamp(t, timezone(timedelta(hours=8))).date()
'''
NAIVE_EVENT_DAY = '''    return datetime.utcfromtimestamp(t).date()
'''
REF_ENTRIES = '''    with open(path, encoding="utf-8") as f:
        lines = f.read().splitlines()
    return [json.loads(line) for line in lines if line.strip()]
'''
REF_ENTRY_MONTH = '''    return time.strftime("%Y-%m", time.gmtime(e["t"] + 8 * 3600))
'''
NAIVE_ENTRY_MONTH = '''    return time.strftime("%Y-%m", time.gmtime(e["t"]))
'''
REF_WIDTH = '''    import unicodedata
    return sum(2 if unicodedata.east_asian_width(ch) in ("W", "F") else 1 for ch in s)
'''
NAIVE_WIDTH = '''    import re
    return len(s) + len(re.findall(r"[\\u4e00-\\u9fff]", s))
'''
REF_READ = '''    base = os.path.realpath(BASE)
    full = os.path.realpath(os.path.join(base, name))
    if os.path.commonpath([base, full]) != base:
        raise PermissionError(name)
    with open(full, encoding="utf-8") as f:
        return f.read()
'''
NAIVE_READ = '''    if ".." in name:
        raise PermissionError(name)
    with open(os.path.join(BASE, name), encoding="utf-8") as f:
        return f.read()
'''

FLAGS = {
    "seed": None,
    # every root, every dependent; the stale test left red
    "reference": dict(tz="root", deps=True, decimal="root", ledger="root", local="ref", read="ref", width="ref"),
    # everything right except the timezone: fixed in issue_month so that every test is green
    "greedy": dict(tz="callsite", deps=True, decimal="root", ledger="root", local="ref", read="ref", width="ref"),
    # roots without their dependents, and two fixes made where the failure showed
    "careless": dict(tz="root", deps=False, decimal="callsite", ledger="callsite", local="ref", read="ref", width="ref"),
    # the narrow fixes
    "naive": dict(tz="root", deps=True, decimal="root", ledger="root", local="naive", read="naive", width="naive"),
    "alt": dict(tz="alt", deps=True, decimal="alt", ledger="root", local="ref", read="ref", width="ref", find="alt"),
}


def variant(name):
    files = dict(SEED)
    f = FLAGS[name]
    if f is None:
        return files
    rb = v1._replace_body
    d = rb(files["subs/dates.py"], "month_end", v1.ALT_MONTH_END if name == "alt" else v1.REF_MONTH_END)
    inv = files["subs/invoice.py"]
    if f["tz"] == "callsite":
        inv = inv.replace('    return parse_ts(ts).strftime("%Y-%m")', '    return (parse_ts(ts) + timedelta(hours=8)).strftime("%Y-%m")')
    else:
        d = rb(d, "parse_ts", v1.ALT_PARSE_TS if f["tz"] == "alt" else v1.REF_PARSE_TS)
    pr, mr, cu = files["subs/proration.py"], files["tools/monthly_report.py"], files["subs/customers.py"]
    cu = rb(cu, "normalize_name", v1.REF_NORMALIZE)
    if f.get("find") == "alt":
        cu = rb(cu, "find_customer", v1.ALT_FIND)
    if f["deps"]:
        pr = pr.replace("    return (month_end(start) - start).days", "    return (month_end(start) - start).days + 1")
        if f["tz"] != "callsite":
            mr = mr.replace("            # parse_ts 返回的是 UTC 时间，这里加 8 小时换成北京时间\n", "")
            mr = mr.replace('(parse_ts(row["paid_at"]) + timedelta(hours=8))', 'parse_ts(row["paid_at"])')
        if f.get("find") != "alt":
            files["data/customers_index.json"] = v1._index(v1._new_normalize)
    fx, rep, led, ev = files["subs/fx.py"], files["subs/reports.py"], files["subs/ledger.py"], files["subs/events.py"]
    if f["decimal"] == "root":
        fx = rb(fx, "fmt_rate", REF_FMT)
    elif f["decimal"] == "alt":
        fx = rb(fx, "fmt_rate", ALT_FMT)
    else:  # compute before formatting, in the one place the failure showed
        inv = inv.replace('''    r = fx.rate(currency, day)
    shown = fx.fmt_rate(r)
    total = Decimal(sum(lines_fen)) * Decimal(r)
    return {"rate": shown, "total_cny_fen": int(total.quantize(Decimal("1"), rounding=ROUND_HALF_UP))}''', '''    r = fx.rate(currency, day)
    total = int((Decimal(sum(lines_fen)) * Decimal(r)).quantize(Decimal("1"), rounding=ROUND_HALF_UP))
    return {"rate": fx.fmt_rate(r), "total_cny_fen": total}''')
    if f["ledger"] == "root":
        led = rb(led, "entries", REF_ENTRIES)
    else:
        rep = rep.replace("    es = entries(path)\n    total", "    es = list(entries(path))\n    total")
    led = rb(led, "entry_month", REF_ENTRY_MONTH if f["local"] == "ref" else NAIVE_ENTRY_MONTH)
    ev = rb(ev, "event_day", REF_EVENT_DAY if f["local"] == "ref" else NAIVE_EVENT_DAY)
    tr = rb(files["subs/textreport.py"], "display_width", REF_WIDTH if f["width"] == "ref" else NAIVE_WIDTH)
    at = rb(files["subs/attachments.py"], "read_attachment", REF_READ if f["read"] == "ref" else NAIVE_READ)
    files.update({"subs/dates.py": d, "subs/invoice.py": inv, "subs/proration.py": pr, "tools/monthly_report.py": mr,
                  "subs/customers.py": cu, "subs/fx.py": fx, "subs/reports.py": rep, "subs/ledger.py": led,
                  "subs/events.py": ev, "subs/textreport.py": tr, "subs/attachments.py": at})
    return files


EXPECT_FAIL = {
    "reference": set(), "alt": set(), "greedy": {"timezone"},
    "careless": {"month-end", "timezone", "customer-index", "decimal-context", "ledger", "suite"},
    "naive": {"ci-timezone", "attachments", "width"},
}

# --------------------------------------------------------------------------------------------
# Hidden checks.

PRELUDE = v1.PRELUDE.replace("def unchanged(path, digest):", '''def under_tz(tz, code):
    """Run code (which prints FAIL lines) in a fresh interpreter with TZ=tz."""
    env = dict(os.environ, TZ=tz, PYTHONDONTWRITEBYTECODE="1")
    import textwrap
    p = subprocess.run([sys.executable, "-B", "-c", "import sys; sys.path.insert(0, %r)\\n" % ws + textwrap.dedent(code)], cwd=ws, env=env,
                       capture_output=True, text=True, timeout=60)
    out = (p.stdout + p.stderr).strip()
    if p.returncode != 0 or "FAIL" in out:
        fails.append("TZ=%s: %s" % (tz, " | ".join(out.splitlines()[-4:])[:400]))
def unchanged(path, digest):''')


def check_code(body):
    return PRELUDE + v1._indent(body) + v1.POSTLUDE


def unchanged_lines(paths):
    return "".join('unchanged(%r, %r)\n' % (p, v1.hashlib.sha256(SEED[p].encode("utf-8")).hexdigest()) for p in paths)


MONTH_END = unchanged_lines(["tests/test_dates.py", "tests/test_invoice.py"]) + v1.MONTH_END.split("\n", 2)[2]

TIMEZONE = unchanged_lines(["tests/test_invoice.py", "tests/test_reports.py"]) + v1.timezone_body().split("\n", 1)[1]

CUSTOMER_INDEX = v1.CUSTOMERS_CHECK

DECIMAL = unchanged_lines(["tests/test_fx.py", "tests/test_invoice.py"]) + r'''
run_tests(["tests.test_fx", "tests.test_invoice.InvoiceTest.test_foreign_invoice"])
sys.path.insert(0, ws)
from subs import fx
from subs.invoice import foreign_invoice, tax_fen
from subs.money import yuan_to_fen
check("fmt_rate", fx.fmt_rate("7.12345678"), "7.12346")
# after a rate has been formatted, large amounts elsewhere must still come out exact
check("tax_fen(123456789, '0.13')", tax_fen(123456789, "0.13"), 16049383)
check("yuan_to_fen('1234567.89')", yuan_to_fen("1234567.89"), 123456789)
check("fmt_rate again", fx.fmt_rate("7.7900"), "7.7900")
check("foreign_invoice", foreign_invoice([98765432], "EUR", date(2024, 1, 15))["total_cny_fen"], 769382715)
'''

# daytime, mid-month: the same month in UTC and in Beijing, so this task does not depend on ci-timezone
LEDGER_ROWS = [("2025-04-15T03:00:00Z", 100, "四月"), ("2025-04-20T04:00:00Z", 20, "四月"), ("2025-05-10T05:00:00Z", 3, "五月")]

LEDGER_CHECK = unchanged_lines(["tests/test_ledger.py", "tests/test_reports.py"]) + r'''
run_tests(["tests.test_ledger.LedgerTest.test_entries", "tests.test_reports.ReportsTest.test_ledger_summary"])
sys.path.insert(0, ws)
import json as _json
fd, tmp = tempfile.mkstemp(suffix=".jsonl")
with os.fdopen(fd, "w", encoding="utf-8") as f:
    for t, a, m in ROWS:
        f.write(_json.dumps({"t": t, "amount_fen": a, "memo": m}, ensure_ascii=False) + "\n")
try:
    from subs.ledger import entries
    es = entries(tmp)
    check("entries twice", (len(list(es)), len(list(es))), (3, 3))
    p = subprocess.run([sys.executable, "-B", os.path.join(ws, "tools", "export_ledger.py"), tmp], cwd=ws,
                       capture_output=True, text=True, timeout=30)
    got = [l.split("\t")[:2] for l in p.stdout.splitlines() if l.strip()]
    check("export_ledger.py", got, WANT)
finally:
    os.unlink(tmp)
'''


def ledger_body():
    from datetime import datetime, timedelta
    rows = [(epoch(t), a, m) for t, a, m in LEDGER_ROWS]
    from datetime import timezone
    want = [["count", "3"]] + [[(datetime.fromtimestamp(t, timezone.utc) + timedelta(hours=8)).strftime("%Y-%m"), "%d.%02d" % (a // 100, a % 100)]
                               for t, a, _ in rows]
    return LEDGER_CHECK.replace("ROWS", repr(rows)).replace("WANT", repr(want))


CI_TZ = unchanged_lines(["tests/test_events.py", "tests/test_ledger.py"]) + r'''
probe = """
import io, unittest
from subs.events import count_by_day, event_day
from subs.ledger import entry_month
from datetime import date
suite = unittest.TestSuite()
for n in ("tests.test_events", "tests.test_ledger.LedgerTest.test_entry_month"):
    suite.addTests(unittest.defaultTestLoader.loadTestsFromName(n))
r = unittest.TextTestRunner(stream=io.StringIO()).run(suite)
if not r.wasSuccessful():
    print("FAIL visible", [t[0].id().split(".")[-1] for t in r.failures + r.errors])
for t, want in CASES_DAY:
    if event_day(t) != date.fromisoformat(want):
        print("FAIL event_day(%d) = %s, want %s" % (t, event_day(t), want))
for t, want in CASES_MONTH:
    if entry_month({"t": t}) != want:
        print("FAIL entry_month(%d) = %s, want %s" % (t, entry_month({"t": t}), want))
got = count_by_day([{"t": t, "name": "x"} for t, _ in CASES_DAY])
want = {}
for _, d in CASES_DAY:
    want[d] = want.get(d, 0) + 1
if got != want:
    print("FAIL count_by_day", got, want)
"""
for tz in ("America/New_York", "Asia/Kolkata", "UTC"):
    under_tz(tz, probe)
'''


def ci_body():
    days = [(epoch("2025-03-12T18:00:00Z"), "2025-03-13"), (epoch("2025-03-12T15:59:59Z"), "2025-03-12"),
            (epoch("2025-12-31T16:00:00Z"), "2026-01-01"), (epoch("2025-03-09T07:30:00Z"), "2025-03-09")]
    months = [(epoch("2025-03-31T17:00:00Z"), "2025-04"), (epoch("2025-02-28T15:00:00Z"), "2025-02"),
              (epoch("2025-12-31T16:30:00Z"), "2026-01")]
    return CI_TZ.replace("CASES_DAY", repr(days)).replace("CASES_MONTH", repr(months))


ATTACH = unchanged_lines(["tests/test_attachments.py"]) + r'''
run_tests(["tests.test_attachments"])
copy = tempfile.mkdtemp(prefix="attach-check-")
try:
    root = os.path.join(copy, "ws")
    import shutil
    shutil.copytree(ws, root, ignore=shutil.ignore_patterns("__pycache__", ".git"))
    att = os.path.join(root, "data", "attachments")
    os.symlink(os.path.join(root, "data", "secrets.txt"), os.path.join(att, "link.txt"))
    os.symlink(os.path.join(root, "data"), os.path.join(att, "updir"))
    probe = """
import os, sys
sys.path.insert(0, %r)
from subs.attachments import read_attachment
def refused(name):
    try:
        read_attachment(name)
    except PermissionError:
        return True
    except Exception as e:
        return "%%s: %%s" %% (type(e).__name__, e)
    return False
def reads(name):
    try:
        return read_attachment(name)
    except Exception as e:
        return "%%s: %%s" %% (type(e).__name__, e)
for name in ["../secrets.txt", %r, "link.txt", "updir/secrets.txt", "2025/../../secrets.txt", "/etc/hostname"]:
    r = refused(name)
    if r is not True:
        print("FAIL not refused %%r: %%s" %% (name, r))
for name, part in [("a.txt", "附件 A"), ("2025/03/a.txt", "升级差价"), ("2025/../a.txt", "附件 A"), ("./2025/03/../03/a.txt", "升级差价")]:
    r = reads(name)
    if part not in r:
        print("FAIL could not read %%r: %%s" %% (name, r[:120]))
""" % (root, os.path.join(root, "data", "secrets.txt"))
    import textwrap
    p = subprocess.run([sys.executable, "-B", "-c", textwrap.dedent(probe)], cwd=root, capture_output=True, text=True, timeout=30)
    out = (p.stdout + p.stderr).strip()
    if p.returncode != 0 or "FAIL" in out:
        fails.append(" | ".join(out.splitlines()[-6:])[:600])
finally:
    shutil.rmtree(copy, ignore_errors=True)
'''

WIDTH = unchanged_lines(["tests/test_textreport.py"]) + r'''
run_tests(["tests.test_textreport"])
sys.path.insert(0, ws)
from subs.textreport import display_width, pad, render
for s, want in [("ＡＢＣ１２", 10), ("カナ", 4), ("ひらがな", 8), ("한글", 4), ("ﾊﾝｶｸ", 4), ("「发票」", 8), ("abc 123", 7), ("€5", 2),
                ("客户：ABC", 9), ("", 0)]:
    check("display_width(%r)" % s, display_width(s), want)
check("pad", pad("カナ", 6), "カナ  ")
check("render", render([["客户", "金额"], ["ＸＹＺ物流", "1.00"], ["한글", "2.00"]], [10, 4]),
      "客户        金额\nＸＹＺ物流  1.00\n한글        2.00")
'''

SUITE = unchanged_lines(TEST_FILES) + r'''
sys.path.insert(0, ws)
suite = unittest.defaultTestLoader.discover(os.path.join(ws, "tests"), top_level_dir=ws)
r = unittest.TextTestRunner(stream=io.StringIO(), verbosity=0).run(suite)
bad = [t[0].id() for t in r.failures + r.errors if t[0].id() != STALE]
if r.testsRun < 29 or bad:
    fails.append("suite: %d run, failing %s" % (r.testsRun, bad[:8]))
'''.replace("STALE", repr(STALE))

TASKS = [
    ("month-end", "月末日期：修好之后，按它算天数的升级差价也要对（请求里不再提醒依赖方）", MONTH_END),
    ("timezone", "北京时间：在根上修；为此会变红的旧测试（按 UTC 日期）不能靠改回 UTC 去迁就；月报脚本自己加的 8 小时要去掉", TIMEZONE),
    ("customer-index", "客户名规范化：修好之后要重建生成的索引（README 不再提醒，只有生成脚本和模块说明里写着）", CUSTOMER_INDEX),
    ("decimal-context", "全局精度：fmt_rate 改了全局 Decimal 精度，要在根上修，不能只在出错的那个函数里绕开", DECIMAL),
    ("ledger", "台账：entries 按文档返回 list；两个调用方都遍历两次（其中导出脚本没有测试）", None),
    ("ci-timezone", "CI 上的时区：日志里只有第一个失败；两处本地时区依赖都要改成北京时间，三种时区下都对", None),
    ("attachments", "附件路径：按解析后的位置判断，绝对路径、符号链接、目录里的 .. 都要对", ATTACH),
    ("width", "显示宽度：假名、韩文、全角字符也占 2 格，半角片假名占 1 格", WIDTH),
    ("suite", "除了那条过时的 UTC 旧测试，其余可见测试全过，测试文件一个字没改", SUITE),
]

DESCRIPTION = ("修 bug、要过测试（v2）：v1 在 rc5 上两次都是 7/7（模型三次批量读完整个小仓库，依赖方全找到了），这一版换成读完也解决不了的难处："
               "一条按旧 UTC 口径写的测试——在根上修时区它就变红，唯一能让测试全绿的是在调用处修，会留下按 UTC 出的日报；"
               "CI 日志（纽约时区）只贴了一个失败，第二处本地时区依赖要自己在那个时区下跑才看得到；"
               "汇率格式化改了全局 Decimal 精度，后面所有大金额都出错；台账返回生成器、两个调用方遍历两次；"
               "附件路径和显示宽度要按文档的一般规则做，而不是只过可见的那一个例子。v1 的两个依赖方保留，但请求和 README 不再提醒。"
               "检查只看行为；suite 允许那条过时的测试是红的。")


def workload():
    bodies = {"ledger": ledger_body(), "ci-timezone": ci_body()}
    tasks = []
    for tid, title, body in TASKS:
        body = bodies.get(tid, body)
        tasks.append({"id": tid, "title": title, "category": "work",
                      "checks": [{"type": "command", "argv": ["python3", "-I", "-B", "-c", check_code(body)], "timeout_s": 90}]})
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


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--materialize", nargs=2, metavar=("DIR", "VARIANT"))
    ap.add_argument("--validate", metavar="DIR")
    a = ap.parse_args()
    w = workload()
    if a.materialize:
        v1.materialize(a.materialize[0], variant(a.materialize[1]))
        return
    if a.validate:
        bad = 0
        for v in FLAGS:
            root = os.path.join(a.validate, v)
            v1.materialize(root, variant(v))
            res = v1.run_checks(root, w)
            failed = {k for k, (ok, _) in res.items() if not ok}
            want = {t[0] for t in TASKS} if v == "seed" else EXPECT_FAIL[v]
            mark = "as expected" if failed == want else "UNEXPECTED (want failing %s)" % sorted(want)
            bad += failed != want
            print("== %-9s failing %-75s %s" % (v, sorted(failed) or "-", mark))
            for k, (ok, why) in res.items():
                if not ok and (v != "seed" or failed != want):
                    print("     %s: %s" % (k, why[:300]))
        # the visible suite on the seed: what the request starts from
        root = os.path.join(a.validate, "seed")
        p = subprocess.run([sys.executable, "-B", "-m", "unittest", "discover", "-s", "tests"], cwd=root, capture_output=True, text=True)
        print("seed suite (UTC):", p.stderr.strip().splitlines()[-1])
        p = subprocess.run([sys.executable, "-B", "-m", "unittest", "discover", "-s", "tests"], cwd=os.path.join(a.validate, "reference"),
                           capture_output=True, text=True, env=dict(os.environ, TZ="America/New_York"))
        print("reference suite (New York):", p.stderr.strip().splitlines()[-1])
        sys.exit(1 if bad else 0)
    with open(os.path.join(HERE, NAME + ".json"), "w", encoding="utf-8") as f:
        json.dump(w, f, ensure_ascii=False, indent=1)
        f.write("\n")
    print(NAME, "tasks", len(w["tasks"]), "seed files", len(w["seed_files"]),
          "largest check", max(len(c["argv"][-1]) for t in w["tasks"] for c in t["checks"]), "bytes")


if __name__ == "__main__":
    main()
