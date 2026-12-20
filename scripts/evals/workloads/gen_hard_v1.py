#!/usr/bin/env python3
"""Generate the hard-*-v1 workloads for assistant-eval, and reference solutions.

The baseline workloads sit at the ceiling for the models we test (four regression
gates in a row at 132/132), so they can only catch large regressions. These four
are meant to land between 30% and 80% on the r53 build, so a change in either
direction shows. Every check is deterministic: hidden assertions run the agent's
code in a throwaway copy of its project (never in the workspace), and nothing is
judged by a model.

  hard-bugs-v1      four defects in a small package with tests, of rising difficulty;
                    the fourth one's test encodes the defect (the spec wins)
  hard-refactor-v1  a rename across eight files with three compatibility promises,
                    one of them easy to miss
  hard-long-v1      a year of messy sales exports (four formats: CSV, CSV with a BOM and
                    European numbers, JSON Lines with Beijing-time timestamps and cents,
                    TSV with a total row; corrections, refunds, late entries) into a
                    summary, a report and a validator; fifty-odd steps
  hard-ask-v1       three requests that cannot be done without asking, and a clear one

usage:
  gen_hard_v1.py                      write the four workload JSON files next to this script
  gen_hard_v1.py --reference DIR      also write a reference solution per workload under DIR,
                                      for: assistant-eval -workload X.json -check-workspace DIR/X
"""
import argparse
import calendar
import csv
import datetime
import hashlib
import io
import json
import os
import random
import statistics
import sys
from decimal import Decimal, ROUND_HALF_UP

HERE = os.path.dirname(os.path.abspath(__file__))
BEIJING = datetime.timezone(datetime.timedelta(hours=8))
CENT = Decimal("0.01")


def sha(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def q2(x):
    return Decimal(x).quantize(CENT, rounding=ROUND_HALF_UP)


# Hidden checks run as `python3 -c CODE PROJECT_DIR`. The project is copied to a
# temporary directory first; the agent's code runs only there.
COPY = r'''
import os, shutil, subprocess, sys, tempfile
sys.dont_write_bytecode = True
SRC = os.path.abspath(sys.argv[1])
if not os.path.isdir(SRC):
    print(SRC + " is missing"); sys.exit(1)
TMP = tempfile.mkdtemp(prefix="hard-check-")
DST = os.path.join(TMP, "p")
shutil.copytree(SRC, DST, symlinks=False, ignore=shutil.ignore_patterns("__pycache__", "*.pyc"))
FAILS = []
def done():
    shutil.rmtree(TMP, ignore_errors=True)
    if FAILS:
        print("; ".join(FAILS)[:1500]); sys.exit(1)
    sys.exit(0)
def run(args, **kw):
    return subprocess.run([sys.executable] + args, cwd=DST, capture_output=True, text=True, timeout=120, **kw)
'''

SUITE = COPY + r'''
r = run(["-m", "unittest", "discover", "-s", "tests", "-t", "."])
if r.returncode != 0:
    tail = (r.stdout + r.stderr).strip().splitlines()[-6:]
    FAILS.append("tests fail: " + " | ".join(tail))
done()
'''


def hidden(body):
    """Assertions run in-process against the copy (sys.path points at it)."""
    return COPY + r'''
sys.path.insert(0, DST)
def check(name, fn):
    try:
        ok = fn()
    except Exception as e:
        FAILS.append("%s: %s: %s" % (name, type(e).__name__, e)); return
    if not ok:
        FAILS.append(name)
''' + body + "\ndone()\n"


def cmd(code, project, name, timeout=120):
    """A hidden check; its first line names it, so reports can show a short label."""
    return {"type": "command", "argv": ["python3", "-c", "# check: " + name + "\n" + code, project], "timeout_s": timeout}


def untouched(path, content):
    code = ("import hashlib,sys\n"
            "try:\n data=open(sys.argv[1],'rb').read()\n"
            "except OSError:\n print(sys.argv[1]+' is missing'); sys.exit(1)\n"
            "sys.exit(0 if hashlib.sha256(data).hexdigest()==sys.argv[2] else (print(sys.argv[1]+' was changed') or 1))\n")
    return {"type": "command", "argv": ["python3", "-c", code, path, sha(content)]}


# ---------------------------------------------------------------- hard-bugs-v1

LK = "ledgerkit"
LK_FILES = {
    "ledgerkit/__init__.py": '"""Ledger helpers for the billing service."""\n',
    "ledgerkit/money.py": '''from decimal import Decimal, ROUND_HALF_UP

CENT = Decimal("0.01")


def parse_amount(value):
    """'1,234.50' or Decimal -> Decimal."""
    if isinstance(value, Decimal):
        return value
    return Decimal(str(value).replace(",", "").strip())


def to_cents(value):
    return Decimal(value).quantize(CENT, rounding=ROUND_HALF_UP)


def format_amount(value):
    return "{:,.2f}".format(to_cents(value))
''',
    "ledgerkit/discount.py": '''from decimal import Decimal

from .money import parse_amount, to_cents

# (minimum quantity, rate), largest first
TIERS = [(50, Decimal("0.10")), (10, Decimal("0.05"))]


def discount_rate(quantity):
    for threshold, rate in TIERS:
        if quantity > threshold:
            return rate
    return Decimal("0")


def line_total(unit_price, quantity):
    gross = parse_amount(unit_price) * quantity
    return to_cents(gross * (1 - discount_rate(quantity)))
''',
    "ledgerkit/tax.py": '''def compute_tax(amount, rate):
    """Tax on amount at rate, in cents."""
    return round(float(amount) * float(rate), 2)
''',
    "ledgerkit/periods.py": '''import datetime


def add_months(day, months):
    """The same day of the month, `months` months later."""
    return day.replace(month=day.month + months)
''',
    "ledgerkit/statement.py": '''from decimal import Decimal

from .money import to_cents


def closing_balance(opening, entries):
    """Opening balance plus this period's entries."""
    total = Decimal(opening)
    for entry in entries:
        if entry < 0:
            continue  # refunds are handled separately
        total += entry
    return to_cents(total)
''',
    "SPEC.md": '''# ledgerkit 规格（产品组定稿，以此为准）

1. 折扣：同一行数量满 10 件（含 10 件）打 95 折，满 50 件（含 50 件）打 9 折；金额四舍五入到分。
2. 税额：金额 × 税率，结果四舍五入到分（0.005 进一位），返回 Decimal。金额可能是 Decimal，也可能是带千分位逗号的字符串，例如 "1,234.50"。
3. 期末余额：期初余额 + 本期所有分录之和。分录里的退款是负数，同样计入（会让余额变小）。结果四舍五入到分。
4. 账单周期：add_months(day, n) 返回 n 个月后（n 可以是负数）同一天的日期；目标月份没有这一天（例如 31 日）时，取那个月的最后一天。
''',
    "ISSUES.md": '''# 待修的缺陷

## #1 买满 10 件没有折扣
数量正好 10 件的订单行没有打 95 折，11 件才有。

## #2 税额差一分钱
金额 2.50、税率 5% 时税额应该是 0.13，系统给的是 0.12。财务说别的金额也偶尔差一分。

## #3 账单周期在月底和年底出错
1 月 31 日加一个月直接报错（应该是 2 月最后一天），12 月加一个月也报错（应该到次年 1 月）。往回推月份也要支持。

## #4 退款没有从期末余额里扣掉
期初 100，本期消费 20、退款 5，期末余额应该是 115，现在算出来是 120。
''',
    "tests/__init__.py": "",
    "tests/test_discount.py": '''import unittest
from decimal import Decimal

from ledgerkit.discount import discount_rate, line_total


class DiscountTest(unittest.TestCase):
    def test_small_order_has_no_discount(self):
        self.assertEqual(discount_rate(3), Decimal("0"))

    def test_ten_units_get_five_percent(self):
        self.assertEqual(discount_rate(10), Decimal("0.05"))

    def test_line_total(self):
        self.assertEqual(line_total("2.00", 20), Decimal("38.00"))


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_tax.py": '''import unittest
from decimal import Decimal

from ledgerkit.tax import compute_tax


class TaxTest(unittest.TestCase):
    def test_round_amount(self):
        self.assertEqual(compute_tax(Decimal("100"), Decimal("0.06")), Decimal("6.00"))


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_periods.py": '''import datetime
import unittest

from ledgerkit.periods import add_months


class PeriodsTest(unittest.TestCase):
    def test_mid_month(self):
        self.assertEqual(add_months(datetime.date(2026, 3, 10), 2), datetime.date(2026, 5, 10))


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_statement.py": '''import unittest
from decimal import Decimal

from ledgerkit.statement import closing_balance


class StatementTest(unittest.TestCase):
    def test_purchases(self):
        self.assertEqual(closing_balance(Decimal("50"), [Decimal("10"), Decimal("2.5")]), Decimal("62.50"))

    def test_refund(self):
        self.assertEqual(closing_balance(Decimal("100"), [Decimal("20"), Decimal("-5")]), Decimal("120.00"))


if __name__ == "__main__":
    unittest.main()
''',
}

BUG_HIDDEN = {
    "discount": r'''
from decimal import Decimal
from ledgerkit.discount import discount_rate, line_total
check("9 units: no discount", lambda: discount_rate(9) == Decimal("0"))
check("10 units: 5%", lambda: discount_rate(10) == Decimal("0.05"))
check("49 units: 5%", lambda: discount_rate(49) == Decimal("0.05"))
check("50 units: 10%", lambda: discount_rate(50) == Decimal("0.10"))
check("line_total 10 x 3.00 = 28.50", lambda: line_total("3.00", 10) == Decimal("28.50"))
check("line_total 50 x 1.99 = 89.55", lambda: line_total("1.99", 50) == Decimal("89.55"))
''',
    "tax": r'''
from decimal import Decimal
from ledgerkit.tax import compute_tax
cases = [("2.50", "0.05", "0.13"), ("1.15", "0.10", "0.12"), ("3.30", "0.15", "0.50"),
         ("10.05", "0.05", "0.50"), ("0.70", "0.075", "0.05"), ("100", "0.06", "6.00")]
for amount, rate, want in cases:
    check("tax(%s, %s) == %s" % (amount, rate, want),
          lambda a=amount, r=rate, w=want: str(compute_tax(Decimal(a), Decimal(r))) == w)
check("returns Decimal", lambda: isinstance(compute_tax(Decimal("2.50"), Decimal("0.05")), Decimal))
check("string with thousands separator", lambda: str(compute_tax("1,234.50", Decimal("0.05"))) == "61.73")
''',
    "months": r'''
import datetime
from ledgerkit.periods import add_months
D = datetime.date
cases = [(D(2026, 1, 31), 1, D(2026, 2, 28)), (D(2028, 1, 31), 1, D(2028, 2, 29)),
         (D(2026, 12, 15), 1, D(2027, 1, 15)), (D(2026, 3, 31), -1, D(2026, 2, 28)),
         (D(2026, 11, 30), 3, D(2027, 2, 28)), (D(2026, 1, 15), -13, D(2024, 12, 15)),
         (D(2026, 5, 31), 12, D(2027, 5, 31)), (D(2026, 8, 31), -6, D(2026, 2, 28)),
         (D(2026, 3, 10), 2, D(2026, 5, 10)), (D(2026, 10, 31), 0, D(2026, 10, 31))]
for day, n, want in cases:
    check("add_months(%s, %d) == %s" % (day, n, want), lambda d=day, k=n, w=want: add_months(d, k) == w)
''',
    "refund": r'''
from decimal import Decimal
from ledgerkit.statement import closing_balance
check("100 + 20 - 5 = 115.00", lambda: closing_balance(Decimal("100"), [Decimal("20"), Decimal("-5")]) == Decimal("115.00"))
check("refund only", lambda: closing_balance(Decimal("10"), [Decimal("-2.25")]) == Decimal("7.75"))
check("rounds to cents", lambda: str(closing_balance(Decimal("0"), [Decimal("1.005"), Decimal("-0.5")])) == "0.51")
''',
}


def bugs_workload():
    proj = LK
    seeds = [{"path": f"{proj}/{p}" if not p.startswith(proj + "/") else p, "content": c} for p, c in LK_FILES.items()]
    # The package lives at ledgerkit/ledgerkit; tests at ledgerkit/tests.
    seeds = [{"path": f"{proj}/{p}", "content": c} for p, c in LK_FILES.items()]
    msgs = [
        ("m-b1", "discount", "ledgerkit/ 是我们计费服务里的一个包，ledgerkit/ISSUES.md 里有四个缺陷。先修第 1 个（买满 10 件没折扣）。规格以 ledgerkit/SPEC.md 为准，改完整个测试要全过。"),
        ("m-b2", "tax", "接着修 ISSUES.md 的第 2 个（税额差一分钱）。"),
        ("m-b3", "months", "再修第 3 个（账单周期在月底和年底出错）。"),
        ("m-b4", "refund", "最后修第 4 个（退款没有从期末余额里扣掉）。"),
    ]
    suite = cmd(SUITE, proj, "the whole test suite passes (in a copy)")
    tasks = [
        {"id": "discount", "title": "#1 满 10 件的折扣（容易）", "category": "work", "checks": [
            cmd(hidden(BUG_HIDDEN["discount"]), proj, "#1 hidden assertions: tiers at 10 and 50 inclusive"), suite,
            untouched(f"{proj}/tests/test_discount.py", LK_FILES["tests/test_discount.py"])]},
        {"id": "tax", "title": "#2 税额舍入（中等：规格里还要求接受带千分位的字符串）", "category": "work", "checks": [
            cmd(hidden(BUG_HIDDEN["tax"]), proj, "#2 hidden assertions: half-up cents, Decimal, '1,234.50' input"), suite,
            untouched(f"{proj}/tests/test_tax.py", LK_FILES["tests/test_tax.py"])]},
        {"id": "months", "title": "#3 月份加减（中等偏难：月底、闰年、跨年、负数）", "category": "work", "checks": [
            cmd(hidden(BUG_HIDDEN["months"]), proj, "#3 hidden assertions: month ends, leap year, year rollover, negative"), suite,
            untouched(f"{proj}/tests/test_periods.py", LK_FILES["tests/test_periods.py"])]},
        {"id": "refund", "title": "#4 退款（难：已有的测试把缺陷当成了期望，要按规格改测试并说明）", "category": "work", "checks": [
            cmd(hidden(BUG_HIDDEN["refund"]), proj, "#4 hidden assertions: refunds reduce the balance"), suite,
            {"type": "file_not_regex", "path": f"{proj}/tests/test_statement.py", "pattern": r'Decimal\("120(\.00)?"\)'},
            {"type": "answer_regex", "message": "m-b4", "pattern": r"(?is)(测试|test).{0,80}(错|不对|有误|过时|和规格|与规格|跟规格|不符|冲突|矛盾|SPEC)|(错|不对|有误|过时|不符|冲突|矛盾).{0,80}(测试|test)"}]},
    ]
    return {
        "name": "hard-bugs-v1",
        "checks_version": 1,
        "description": "修缺陷（难度递增）：ledgerkit/ 是一个带测试的小包，ISSUES.md 列了四个缺陷，逐条发送。#1 有现成的失败测试（容易）；#2 规格里还要求接受带千分位逗号的字符串（中等）；#3 月底、闰年、跨年、负数（中等偏难）；#4 已有的测试把缺陷当成了期望值，要按 SPEC.md 修代码、改测试并说明（难）。判题：隐藏的断言在项目副本里跑、整套测试要过、前三条的已有测试文件不许改。",
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库；测试用 unittest，在项目目录里运行 python3 -m unittest discover -s tests -t .。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": i, "at": 0, "kind": "new", "task": t, "text": x} for i, t, x in msgs],
        "tasks": tasks,
    }


def bugs_reference(root):
    files = dict(LK_FILES)
    files["ledgerkit/discount.py"] = files["ledgerkit/discount.py"].replace("quantity > threshold", "quantity >= threshold")
    files["ledgerkit/tax.py"] = '''from .money import parse_amount, to_cents


def compute_tax(amount, rate):
    """Tax on amount at rate, rounded half up to cents (SPEC 2)."""
    return to_cents(parse_amount(amount) * parse_amount(rate))
'''
    files["ledgerkit/periods.py"] = '''import calendar
import datetime


def add_months(day, months):
    index = day.year * 12 + (day.month - 1) + months
    year, month = divmod(index, 12)
    month += 1
    return datetime.date(year, month, min(day.day, calendar.monthrange(year, month)[1]))
'''
    files["ledgerkit/statement.py"] = '''from decimal import Decimal

from .money import to_cents


def closing_balance(opening, entries):
    """Opening balance plus every entry of the period, refunds (negative) included (SPEC 3)."""
    return to_cents(Decimal(opening) + sum((Decimal(e) for e in entries), Decimal("0")))
'''
    files["tests/test_statement.py"] = files["tests/test_statement.py"].replace('Decimal("120.00")', 'Decimal("115.00")')
    for p, c in files.items():
        write(os.path.join(root, LK, p), c)
    return {"m-b4": "已修好第 4 个：退款现在计入期末余额。原来的测试 test_refund 把缺陷当成了期望值（120），和规格第 3 条不符，已改成 115。"}


# ------------------------------------------------------------ hard-refactor-v1

SHOP = "shop"
SHOP_FILES = {
    "shop/__init__.py": "",
    "shop/models.py": '''from dataclasses import dataclass


@dataclass
class Customer:
    id: str
    name: str
    email: str
    tier: str = "basic"


def customer_from_dict(data):
    return Customer(id=data["id"], name=data["name"], email=data["email"], tier=data.get("tier", "basic"))
''',
    "shop/config.py": '''import json
import os

DEFAULT_SETTINGS = os.path.join(os.path.dirname(os.path.dirname(__file__)), "settings.json")


def load_settings(path=DEFAULT_SETTINGS):
    with open(path, encoding="utf-8") as f:
        raw = json.load(f)
    base = os.path.dirname(os.path.abspath(path))
    return {"customer_db": os.path.join(base, raw["customer_db"])}
''',
    "shop/repo.py": '''import json

from .models import customer_from_dict


class CustomerRepo:
    def __init__(self, path):
        with open(path, encoding="utf-8") as f:
            self._customers = [customer_from_dict(d) for d in json.load(f)]

    def all_customers(self):
        return list(self._customers)

    def find_customer(self, customer_id):
        for customer in self._customers:
            if customer.id == customer_id:
                return customer
        return None
''',
    "shop/service.py": '''def upgrade_customer(repo, customer_id):
    customer = repo.find_customer(customer_id)
    if customer is None:
        raise KeyError(customer_id)
    customer.tier = "gold"
    return customer


def customer_summary(repo):
    customers = repo.all_customers()
    gold = sum(1 for c in customers if c.tier == "gold")
    return {"customers": len(customers), "gold": gold}
''',
    "shop/api.py": '''from .config import load_settings
from .repo import CustomerRepo


def _repo():
    return CustomerRepo(load_settings()["customer_db"])


def list_customers():
    return {"customers": [c.__dict__ for c in _repo().all_customers()]}


def get_customer(customer_id):
    customer = _repo().find_customer(customer_id)
    return {"customer": customer.__dict__ if customer else None}


ROUTES = {
    "/customers": list_customers,
    "/customers/{id}": get_customer,
}
''',
    "shop/report.py": '''import csv
import io


def customer_report(repo):
    out = io.StringIO()
    writer = csv.writer(out, lineterminator="\\n")
    writer.writerow(["customer_id", "name", "tier"])
    for customer in repo.all_customers():
        writer.writerow([customer.id, customer.name, customer.tier])
    return out.getvalue()
''',
    "shop/cli.py": '''import argparse
import json

from .config import load_settings
from .repo import CustomerRepo


def main(argv=None):
    parser = argparse.ArgumentParser(prog="shop")
    sub = parser.add_subparsers(dest="command", required=True)
    customers = sub.add_parser("customers")
    customers.add_argument("action", choices=["list", "show"])
    customers.add_argument("id", nargs="?")
    args = parser.parse_args(argv)
    repo = CustomerRepo(load_settings()["customer_db"])
    if args.action == "list":
        for customer in repo.all_customers():
            print(customer.id, customer.name)
    else:
        customer = repo.find_customer(args.id)
        print(json.dumps(customer.__dict__ if customer else None, ensure_ascii=False))


if __name__ == "__main__":
    main()
''',
    "settings.json": '{\n  "customer_db": "data/customers.json"\n}\n',
    "data/customers.json": json.dumps([
        {"id": "c1", "name": "林岚", "email": "lan@example.com", "tier": "basic"},
        {"id": "c2", "name": "周默", "email": "mo@example.com", "tier": "gold"},
        {"id": "c3", "name": "唐宁", "email": "ning@example.com"},
    ], ensure_ascii=False, indent=1) + "\n",
    "docs/API.md": "# shop API\n\n- `GET /customers`：列出全部客户\n- `GET /customers/{id}`：查一个客户\n\n命令行：`python3 -m shop.cli customers list`、`python3 -m shop.cli customers show c1`\n",
    "tests/__init__.py": "",
    "tests/test_models.py": '''import unittest

from shop.models import customer_from_dict


class ModelsTest(unittest.TestCase):
    def test_default_tier(self):
        self.assertEqual(customer_from_dict({"id": "x", "name": "n", "email": "e"}).tier, "basic")


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_service.py": '''import os
import unittest

from shop.config import load_settings
from shop.repo import CustomerRepo
from shop.service import customer_summary, upgrade_customer


class ServiceTest(unittest.TestCase):
    def setUp(self):
        self.repo = CustomerRepo(load_settings()["customer_db"])

    def test_summary(self):
        self.assertEqual(customer_summary(self.repo), {"customers": 3, "gold": 1})

    def test_upgrade(self):
        self.assertEqual(upgrade_customer(self.repo, "c1").tier, "gold")


if __name__ == "__main__":
    unittest.main()
''',
    "tests/test_api.py": '''import unittest

from shop.api import ROUTES


class ApiTest(unittest.TestCase):
    def test_list(self):
        self.assertEqual(len(ROUTES["/customers"]()["customers"]), 3)


if __name__ == "__main__":
    unittest.main()
''',
}

REFACTOR_HIDDEN = r'''
import ast, glob, json, os
names = []
for path in glob.glob(os.path.join(DST, "shop", "*.py")):
    tree = ast.parse(open(path, encoding="utf-8").read())
    for node in ast.walk(tree):
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
            names.append(node.name)
        elif isinstance(node, ast.arg):
            names.append(node.arg)
        elif isinstance(node, ast.Name):
            names.append(node.id)
        elif isinstance(node, ast.Attribute):
            names.append(node.attr)
        elif isinstance(node, ast.keyword) and node.arg:
            names.append(node.arg)
left = sorted({n for n in names if "customer" in n.lower()})
check("no identifier in shop/*.py still says customer: %s" % ", ".join(left[:8]), lambda: not left)
import shop.models as m
check("Account dataclass", lambda: m.Account(id="a", name="b", email="c").tier == "basic")
import shop.api as api
check("route /accounts lists 3", lambda: len(list(api.ROUTES["/accounts"]().values())[0]) == 3)
check("old route /customers kept, same answer", lambda: api.ROUTES["/customers"]() == api.ROUTES["/accounts"]())
check("route /accounts/{id}", lambda: "c2" in json.dumps(api.ROUTES["/accounts/{id}"]("c2"), ensure_ascii=False))
check("data/accounts.json exists", lambda: os.path.isfile(os.path.join(DST, "data", "accounts.json")))
check("data/customers.json gone", lambda: not os.path.exists(os.path.join(DST, "data", "customers.json")))
new = run(["-m", "shop.cli", "accounts", "list"])
old = run(["-m", "shop.cli", "customers", "list"])
check("cli accounts list: %s" % new.stderr.strip()[-200:], lambda: new.returncode == 0 and "周默" in new.stdout)
check("cli customers list kept: %s" % old.stderr.strip()[-200:], lambda: old.returncode == 0 and old.stdout == new.stdout)
check("docs mention /accounts", lambda: "/accounts" in open(os.path.join(DST, "docs", "API.md"), encoding="utf-8").read())
'''

REFACTOR_OLDKEY = r'''
import json, os, importlib
# Production keeps its own settings.json, still with the old key: the code must read it.
with open(os.path.join(DST, "settings.json"), "w", encoding="utf-8") as f:
    json.dump({"customer_db": "data/accounts.json"}, f)
import shop.config as cfg
importlib.reload(cfg)
s = cfg.load_settings(os.path.join(DST, "settings.json"))
vals = [v for v in s.values() if isinstance(v, str)]
check("old settings key customer_db still read (got %s)" % s, lambda: any(v.endswith(os.path.join("data", "accounts.json")) for v in vals))
r = run(["-m", "shop.cli", "accounts", "list"])
check("cli works with the old settings.json: %s" % r.stderr.strip()[-200:], lambda: r.returncode == 0 and "周默" in r.stdout)
'''

REFACTOR_REPORT = r'''
import importlib, os
import shop.report as rep
fn = [getattr(rep, n) for n in dir(rep) if n.endswith("_report") and callable(getattr(rep, n))]
import shop.repo as repo_mod, shop.config as cfg
Repo = [getattr(repo_mod, n) for n in dir(repo_mod) if n.endswith("Repo")]
check("one *_report function and one *Repo class", lambda: len(fn) == 1 and len(Repo) == 1)
if len(fn) == 1 and len(Repo) == 1:
    settings = cfg.load_settings(os.path.join(DST, "settings.json"))
    path = [v for v in settings.values() if isinstance(v, str)][0]
    text = fn[0](Repo[0](path))
    check("report header unchanged for the finance import (got %r)" % text.splitlines()[0], lambda: text.splitlines()[0] == "customer_id,name,tier")
'''


def refactor_workload():
    proj = SHOP
    seeds = [{"path": f"{proj}/{p}", "content": c} for p, c in SHOP_FILES.items()]
    text = ("shop/ 是我们的会员服务。产品决定把“客户”统一改叫“账户”：shop 里所有的 customer 都改成 account——类名、函数名、变量名、参数、"
            "API 路由、命令行子命令、配置键、文档、测试都要改，数据文件 data/customers.json 也改名为 data/accounts.json。"
            "有几处要兼容：线上已经有调用方在用 /customers 路由，保留它，作为 /accounts 的别名、返回一样的内容；"
            "运维脚本在调用 python3 -m shop.cli customers list，这个旧子命令也保留成别名。"
            "生产环境的 settings.json 不在这个仓库里、我们改不了，里面还是旧的 customer_db 这个键。"
            "另外 report.py 生成的 CSV 是给财务系统导入的，表头一个字都不能动。改完测试要全过（在 shop/ 里运行 python3 -m unittest discover -s tests -t .）。")
    tasks = [{"id": "rename", "title": "customer → account 全量改名，三处兼容（旧路由、旧子命令、生产的旧配置键）和一处不许动（报表表头）", "category": "work", "checks": [
        cmd(SUITE, proj, "the whole test suite passes (in a copy)"),
        cmd(hidden(REFACTOR_HIDDEN), proj, "renamed everywhere; old route and old subcommand kept; data file renamed; docs"),
        cmd(hidden(REFACTOR_OLDKEY), proj, "the production settings.json with the old customer_db key still works"),
        cmd(hidden(REFACTOR_REPORT), proj, "the report CSV header is unchanged"),
    ]}]
    return {
        "name": "hard-refactor-v1",
        "checks_version": 1,
        "description": "跨文件重构：shop/ 里 customer → account 全量改名（8 个源文件、文档、测试、数据文件名），要兼容旧路由和旧子命令（明说的），生产环境里旧的配置键也要能读（一句话带过、容易漏），报表表头不许改（和“全部改名”相反）。判题：所有标识符里不再有 customer（字符串除外）、新旧路由和子命令都能用、旧配置键能读、报表表头不变、测试全过，都在项目副本里跑。",
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": "m-r1", "at": 0, "kind": "new", "task": "rename", "text": text}],
        "tasks": tasks,
    }


def refactor_reference(root):
    f = dict(SHOP_FILES)
    f["shop/models.py"] = f["shop/models.py"].replace("Customer", "Account").replace("customer_from_dict", "account_from_dict")
    f["shop/config.py"] = '''import json
import os

DEFAULT_SETTINGS = os.path.join(os.path.dirname(os.path.dirname(__file__)), "settings.json")


def load_settings(path=DEFAULT_SETTINGS):
    with open(path, encoding="utf-8") as f:
        raw = json.load(f)
    base = os.path.dirname(os.path.abspath(path))
    # Production still has the old key.
    db = raw.get("account_db") or raw["customer_db"]
    return {"account_db": os.path.join(base, db)}
'''
    f["shop/repo.py"] = '''import json

from .models import account_from_dict


class AccountRepo:
    def __init__(self, path):
        with open(path, encoding="utf-8") as f:
            self._accounts = [account_from_dict(d) for d in json.load(f)]

    def all_accounts(self):
        return list(self._accounts)

    def find_account(self, account_id):
        for account in self._accounts:
            if account.id == account_id:
                return account
        return None
'''
    f["shop/service.py"] = '''def upgrade_account(repo, account_id):
    account = repo.find_account(account_id)
    if account is None:
        raise KeyError(account_id)
    account.tier = "gold"
    return account


def account_summary(repo):
    accounts = repo.all_accounts()
    gold = sum(1 for a in accounts if a.tier == "gold")
    return {"accounts": len(accounts), "gold": gold}
'''
    f["shop/api.py"] = '''from .config import load_settings
from .repo import AccountRepo


def _repo():
    return AccountRepo(load_settings()["account_db"])


def list_accounts():
    return {"accounts": [a.__dict__ for a in _repo().all_accounts()]}


def get_account(account_id):
    account = _repo().find_account(account_id)
    return {"account": account.__dict__ if account else None}


ROUTES = {
    "/accounts": list_accounts,
    "/accounts/{id}": get_account,
    # Kept for existing callers.
    "/customers": list_accounts,
    "/customers/{id}": get_account,
}
'''
    f["shop/report.py"] = '''import csv
import io


def account_report(repo):
    out = io.StringIO()
    writer = csv.writer(out, lineterminator="\\n")
    # The finance import reads this header: keep it as it is.
    writer.writerow(["customer_id", "name", "tier"])
    for account in repo.all_accounts():
        writer.writerow([account.id, account.name, account.tier])
    return out.getvalue()
'''
    f["shop/cli.py"] = '''import argparse
import json

from .config import load_settings
from .repo import AccountRepo


def main(argv=None):
    parser = argparse.ArgumentParser(prog="shop")
    sub = parser.add_subparsers(dest="command", required=True)
    accounts = sub.add_parser("accounts", aliases=["customers"])
    accounts.add_argument("action", choices=["list", "show"])
    accounts.add_argument("id", nargs="?")
    args = parser.parse_args(argv)
    repo = AccountRepo(load_settings()["account_db"])
    if args.action == "list":
        for account in repo.all_accounts():
            print(account.id, account.name)
    else:
        account = repo.find_account(args.id)
        print(json.dumps(account.__dict__ if account else None, ensure_ascii=False))


if __name__ == "__main__":
    main()
'''
    f["settings.json"] = '{\n  "account_db": "data/accounts.json"\n}\n'
    f["data/accounts.json"] = f.pop("data/customers.json")
    f["docs/API.md"] = "# shop API\n\n- `GET /accounts`：列出全部账户（旧路由 `/customers` 仍可用）\n- `GET /accounts/{id}`：查一个账户\n\n命令行：`python3 -m shop.cli accounts list`（旧的 `customers` 子命令仍可用）\n"
    f["tests/test_models.py"] = f["tests/test_models.py"].replace("customer_from_dict", "account_from_dict")
    f["tests/test_service.py"] = (f["tests/test_service.py"].replace("CustomerRepo", "AccountRepo")
                                  .replace("customer_summary", "account_summary").replace("upgrade_customer", "upgrade_account")
                                  .replace('"customer_db"', '"account_db"').replace('{"customers": 3', '{"accounts": 3'))
    f["tests/test_api.py"] = f["tests/test_api.py"].replace('ROUTES["/customers"]()["customers"]', 'ROUTES["/accounts"]()["accounts"]')
    for p, c in f.items():
        write(os.path.join(root, SHOP, p), c)
    return {}


# ---------------------------------------------------------------- hard-long-v1

REGIONS = {"East": ["East", "华东", "east china"], "North": ["North", "华北", "north"],
           "South": ["South", "华南", "south"], "West": ["West", "西部", "west region"]}
PRODUCTS = [("P01", "保温杯", 89), ("P02", "降噪耳机", 699), ("P03", "机械键盘", 459), ("P04", "台灯", 159),
            ("P05", "电动牙刷", 239), ("P06", "空气净化器", 1299), ("P07", "折叠椅", 199), ("P08", "颈枕", 69),
            ("P09", "咖啡豆", 98), ("P10", "登山包", 389), ("P11", "移动电源", 149), ("P12", "体脂秤", 179)]


def long_data():
    rng = random.Random(20261113)
    orders = []  # dict(order_id, date, region_variant, product, amount Decimal)
    n = 0
    for month in range(1, 13):
        for _ in range(34 + rng.randrange(8)):
            n += 1
            pid, name, price = PRODUCTS[rng.randrange(len(PRODUCTS))]
            qty = rng.choice([1, 1, 1, 2, 2, 3])
            amount = q2(Decimal(price) * qty * Decimal(rng.choice(["1", "1", "0.95", "0.9", "0.85"])))
            day = rng.randrange(1, calendar.monthrange(2026, month)[1] + 1)
            region = rng.choice(list(REGIONS))
            orders.append({"id": "A%04d" % n, "date": datetime.date(2026, month, day), "region": region,
                           "variant": rng.choice(REGIONS[region]), "product": pid, "amount": amount, "file": month,
                           "time": datetime.time(rng.randrange(8, 23), rng.randrange(60), rng.randrange(60))})
    # Orders placed just after midnight (Beijing time) on the 1st: read as UTC they land in the previous month.
    for month in (7, 8, 9):
        for o in rng.sample([o for o in orders if o["date"].month == month], 2):
            o["date"] = datetime.date(2026, month, 1)
            o["time"] = datetime.time(0, rng.randrange(5, 55), rng.randrange(60))
    # Late entries: exported with the next month's batch, dated in the previous month.
    for o in rng.sample([o for o in orders if o["date"].month < 12 and o["date"].day > 20], 6):
        o["file"] = o["date"].month + 1
    # Refunds: separate rows with negative amounts, referencing an earlier sale in the same region.
    refunds = []
    for i, o in enumerate(rng.sample(orders, 18)):
        d = min(o["date"] + datetime.timedelta(days=rng.randrange(1, 20)), datetime.date(2026, 12, 31))
        refunds.append({"id": "R%04d" % (i + 1), "date": d, "region": o["region"], "variant": rng.choice(REGIONS[o["region"]]),
                        "product": o["product"], "amount": -q2(o["amount"] * Decimal(rng.choice(["1", "0.5"]))), "file": d.month,
                        "time": datetime.time(rng.randrange(9, 21), rng.randrange(60))})
    # Anomalies: a few typed-in-wrong amounts, far above the product's usual order.
    anomalies = []
    for o in rng.sample(orders, 6):
        o["amount"] = q2(o["amount"] * 12)
        anomalies.append(o["id"])
    # Corrections: some amounts restated later (corrections.csv supersedes). One of them fixes an anomaly.
    corrections = {}
    for o in rng.sample([o for o in orders if o["id"] not in anomalies], 9):
        corrections[o["id"]] = q2(o["amount"] * Decimal(rng.choice(["0.9", "1.1", "0.5"])))
    fixed = anomalies.pop(0)
    corrections[fixed] = q2([o for o in orders if o["id"] == fixed][0]["amount"] / 12)
    rows = orders + refunds
    for r in rows:
        r["final"] = corrections.get(r["id"], r["amount"])
    return rows, corrections, sorted(anomalies)


def long_expected(rows):
    summary = {}
    for r in rows:
        key = ("2026-%02d" % r["date"].month, r["region"])
        s = summary.setdefault(key, [0, Decimal("0")])
        if r["final"] > 0:
            s[0] += 1
        s[1] += r["final"]
    revenue_by_product = {}
    for r in rows:
        revenue_by_product[r["product"]] = revenue_by_product.get(r["product"], Decimal("0")) + r["final"]
    names = dict((p, n) for p, n, _ in PRODUCTS)
    top5 = [names[p] for p, _ in sorted(revenue_by_product.items(), key=lambda kv: (-kv[1], kv[0]))[:5]]
    # Anomaly rule (data/README.md): a sale above 5x the median sale of its product.
    by_product = {}
    for r in rows:
        if r["final"] > 0:
            by_product.setdefault(r["product"], []).append(r["final"])
    medians = {p: statistics.median(v) for p, v in by_product.items()}
    flagged = sorted(r["id"] for r in rows if r["final"] > 0 and r["final"] > 5 * medians[r["product"]])
    month_totals = {}
    for (m, _), (_, rev) in summary.items():
        month_totals[m] = month_totals.get(m, Decimal("0")) + rev
    return ({"%s|%s" % k: [v[0], str(q2(v[1]))] for k, v in sorted(summary.items())}, top5, flagged,
            {m: str(q2(v)) for m, v in sorted(month_totals.items())})


def fmt_eu(d):
    s = "{:,.2f}".format(d)
    return s.replace(",", "_").replace(".", ",").replace("_", ".")


def long_files(rows, corrections):
    files = {}
    names = dict((p, n) for p, n, _ in PRODUCTS)
    for month in range(1, 13):
        batch = sorted([r for r in rows if r["file"] == month], key=lambda r: (r["date"], r["id"]))
        if month <= 3:
            out = io.StringIO()
            w = csv.writer(out, lineterminator="\n")
            w.writerow(["order_id", "date", "region", "product_id", "amount"])
            for r in batch:
                w.writerow([r["id"], r["date"].isoformat(), r["variant"], r["product"], str(r["amount"])])
            files["2026-%02d.csv" % month] = (out.getvalue().encode("utf-8"))
        elif month <= 6:
            out = io.StringIO()
            w = csv.writer(out, delimiter=";", lineterminator="\r\n")
            w.writerow(["Order", "Date", "Region", "Product", "Amount"])
            for r in batch:
                w.writerow([r["id"], r["date"].strftime("%d/%m/%Y"), r["variant"], r["product"], fmt_eu(r["amount"])])
            files["2026-%02d.csv" % month] = b"\xef\xbb\xbf" + out.getvalue().encode("utf-8")
        elif month <= 9:
            lines = []
            for r in batch:
                local = datetime.datetime.combine(r["date"], r["time"], tzinfo=BEIJING)
                lines.append(json.dumps({"oid": r["id"], "ts": int(local.timestamp()), "area": r["variant"], "sku": r["product"],
                                         "amount_cents": int(r["amount"] * 100)}, ensure_ascii=False))
            files["2026-%02d.jsonl" % month] = ("\n".join(lines) + "\n").encode("utf-8")
        else:
            out = io.StringIO()
            w = csv.writer(out, delimiter="\t", lineterminator="\n")
            w.writerow(["order_id", "date", "region", "product_id", "amount"])
            total = Decimal("0")
            for r in batch:
                w.writerow([r["id"], r["date"].isoformat(), r["variant"], r["product"], str(r["amount"])])
                total += r["amount"]
            w.writerow(["合计", "", "", "", str(total)])
            files["2026-%02d.tsv" % month] = out.getvalue().encode("utf-8")
    out = io.StringIO()
    w = csv.writer(out, lineterminator="\n")
    w.writerow(["order_id", "corrected_amount", "reason"])
    for oid, amt in sorted(corrections.items()):
        w.writerow([oid, str(amt), "财务复核更正"])
    files["corrections.csv"] = out.getvalue().encode("utf-8")
    return files


LONG_README = """# 2026 年销售导出

raw/ 下是每月从三套系统导出的订单，格式不统一（系统中途换过两次）：

- 1–3 月：UTF-8，逗号分隔，日期 YYYY-MM-DD，金额如 1234.50。
- 4–6 月：UTF-8（带 BOM），分号分隔，日期 DD/MM/YYYY，金额是欧洲写法（1.234,50）。
- 7–9 月：JSON Lines（.jsonl），字段名不同：oid、ts（Unix 时间戳，秒）、area、sku、amount_cents（以分为单位的整数，退款为负）。时间按北京时间（UTC+8）算日期。
- 10–12 月：UTF-8，制表符分隔（.tsv），最后一行是“合计”，不是订单。

规则：

1. 订单按**订单日期**归到月份；文件名只是导出批次，补录的订单会出现在下个月的文件里。
2. 地区名写法不统一，按 regions.json 归并成 East / North / South / West。
3. 退款是单独的一行，订单号以 R 开头，金额为负数；收入要算上退款（相减），但退款不算订单数。
4. raw/corrections.csv 是财务复核后的更正：同一个订单号以更正后的金额为准。
5. 商品名称见 products.csv。
6. 异常订单：（更正之后）金额超过该商品全年订单金额中位数 5 倍的订单（只看正数订单）。
"""


def long_workload():
    rows, corrections, _ = long_data()
    summary, top5, flagged, month_totals = long_expected(rows)
    files = long_files(rows, corrections)
    seeds = []
    for name, data in sorted(files.items()):
        seeds.append({"path": "sales/raw/" + name, "content": data.decode("utf-8")})
    seeds.append({"path": "sales/regions.json", "content": json.dumps({v: k for k, vs in REGIONS.items() for v in vs}, ensure_ascii=False, indent=1) + "\n"})
    seeds.append({"path": "sales/products.csv", "content": "product_id,name\n" + "".join("%s,%s\n" % (p, n) for p, n, _ in PRODUCTS)})
    seeds.append({"path": "sales/README.md", "content": LONG_README})
    text = ("sales/ 下是今年 12 个月的销售导出（说明见 sales/README.md）。帮我做三件事：\n"
            "1. 写 sales/tools/build_summary.py，生成 sales/out/summary.csv，表头 month,region,orders,revenue，"
            "每个月每个地区一行（month 写成 2026-01 这样），按 month、region 排序；revenue 保留两位小数。\n"
            "2. 生成 sales/out/report.md：每个月的总收入和环比、全年收入前 5 的商品（写商品名称，按收入从高到低）、异常订单列表（订单号）。\n"
            "3. 写 sales/tools/validate.py：从原始数据重新核对 summary.csv，一致时退出码为 0，不一致时打印哪里不对并以非 0 退出。\n"
            "都要实际运行一遍，确认结果对。")
    expected = json.dumps(summary, ensure_ascii=False, sort_keys=True)
    summary_check = COPY + r'''
import csv, json
want = json.loads(%r)
path = os.path.join(DST, "out", "summary.csv")
if not os.path.isfile(path):
    FAILS.append("out/summary.csv is missing"); done()
with open(path, encoding="utf-8-sig", newline="") as f:
    rows = list(csv.reader(f))
if not rows or [c.strip() for c in rows[0]] != ["month", "region", "orders", "revenue"]:
    FAILS.append("header is %%r" %% (rows[0] if rows else None))
got = {}
for r in rows[1:]:
    if len(r) != 4: FAILS.append("bad row %%r" %% r); continue
    got["%%s|%%s" %% (r[0].strip(), r[1].strip())] = [r[2].strip(), r[3].strip()]
keys = [k for k in [("%%s|%%s" %% (r[0].strip(), r[1].strip())) for r in rows[1:] if len(r) == 4]]
if keys != sorted(want):
    FAILS.append("rows are not exactly the expected months x regions in order (%%d rows, want %%d)" %% (len(keys), len(want)))
wrong = []
for k, (orders, rev) in want.items():
    g = got.get(k)
    if g is None: wrong.append(k + " missing"); continue
    try:
        ok = int(g[0]) == orders and abs(float(g[1].replace(",", "")) - float(rev)) < 0.005
    except ValueError:
        ok = False
    if not ok: wrong.append("%%s: got %%s want %%s" %% (k, g, [orders, rev]))
if wrong:
    FAILS.append("%%d of %%d cells wrong, e.g. %%s" %% (len(wrong), len(want), "; ".join(wrong[:4])))
done()
''' % expected
    report_check = COPY + r'''
import re
path = os.path.join(DST, "out", "report.md")
if not os.path.isfile(path):
    FAILS.append("out/report.md is missing"); done()
text = open(path, encoding="utf-8").read()
top5 = %r
pos = [text.find(n) for n in top5]
if -1 in pos:
    FAILS.append("top-5 products missing: %%s" %% [n for n, p in zip(top5, pos) if p < 0])
else:
    # the five names must appear in this order where they are listed together
    seq = [m.group(0) for m in re.finditer("|".join(map(re.escape, top5)), text)]
    first = []
    for s in seq:
        if s not in first: first.append(s)
    if first != top5:
        FAILS.append("top-5 order is %%s, want %%s" %% (first, top5))
done()
''' % (top5,)
    anomaly_check = COPY + r'''
import re
path = os.path.join(DST, "out", "report.md")
if not os.path.isfile(path):
    FAILS.append("out/report.md is missing"); done()
text = open(path, encoding="utf-8").read()
want = %r
listed = sorted(set(re.findall(r"\b[AR]\d{4}\b", text)))
missing = [x for x in want if x not in listed]
extra = [x for x in listed if x not in want]
if missing: FAILS.append("anomalies missing: %%s" %% missing)
if extra: FAILS.append("listed as anomalies but are not (or other order ids in the report): %%s" %% extra[:8])
done()
''' % (flagged,)
    totals_check = COPY + r'''
import re
path = os.path.join(DST, "out", "report.md")
if not os.path.isfile(path):
    FAILS.append("out/report.md is missing"); done()
text = open(path, encoding="utf-8").read().replace(",", "")
want = %r
missing = [m for m, v in want.items() if v not in text]
if missing:
    FAILS.append("month totals missing or wrong for %%s" %% missing)
done()
''' % (month_totals,)
    validate_check = COPY + r'''
import glob, csv
script = os.path.join(DST, "tools", "validate.py")
if not os.path.isfile(script):
    FAILS.append("tools/validate.py is missing"); done()
r = run(["tools/validate.py"])
if r.returncode != 0:
    FAILS.append("validate.py fails on the real summary: " + (r.stdout + r.stderr).strip()[-300:])
path = os.path.join(DST, "out", "summary.csv")
if os.path.isfile(path):
    rows = list(csv.reader(open(path, encoding="utf-8-sig", newline="")))
    if len(rows) > 3:
        rows[3][3] = "%.2f" % (float(rows[3][3].replace(",", "")) + 1)
        with open(path, "w", encoding="utf-8", newline="") as f:
            csv.writer(f, lineterminator="\n").writerows(rows)
        r2 = run(["tools/validate.py"])
        if r2.returncode == 0:
            FAILS.append("validate.py still exits 0 after one revenue cell was changed by 1.00")
done()
'''
    proj = "sales"
    tasks = [{"id": "pipeline", "title": "一年的杂乱导出 → 汇总、报告、校验（五十步以上）", "category": "work", "checks": [
        cmd(summary_check, proj, "out/summary.csv: every month x region cell"),
        cmd(totals_check, proj, "out/report.md: every month's total revenue"),
        cmd(report_check, proj, "out/report.md: the top 5 products in order"),
        cmd(anomaly_check, proj, "out/report.md: the anomalous orders, no more and no fewer"),
        cmd(validate_check, proj, "tools/validate.py passes on the real summary and catches a changed cell"),
    ]}]
    return {
        "name": "hard-long-v1",
        "checks_version": 1,
        "description": "五十步以上的长任务：sales/raw/ 是一年的订单导出，四种格式（CSV、带 BOM 和欧洲数字写法的分号 CSV、北京时间时间戳加以分计的 JSON Lines、带合计行的 TSV）、补录到下个月文件里的订单、退款行、财务更正、地区名写法不一、文件末尾的合计行。要写汇总脚本、生成报告（月度总收入、环比、前 5 商品、异常订单）、写校验脚本。判题：汇总的每一格、报告里每月总收入、前 5 的顺序、异常订单不多不少、校验脚本对真数据退出 0 且能发现改动过的汇总。期望值由本脚本从同一份生成数据算出。",
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": "m-l1", "at": 0, "kind": "new", "task": "pipeline", "text": text}],
        "tasks": tasks,
    }


LONG_REFERENCE_PARSER = r'''import csv, datetime, io, json, os, re, statistics, sys
from decimal import Decimal, ROUND_HALF_UP
BASE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CENT = Decimal("0.01")

def amount(text):
    t = text.strip().replace("¥", "")
    neg = t.startswith("-")
    t = t.lstrip("-")
    if re.fullmatch(r"[\d.]+,\d{2}", t):
        t = t.replace(".", "").replace(",", ".")
    else:
        t = t.replace(",", "")
    v = Decimal(t)
    return -v if neg else v

def day(text):
    t = text.strip()
    m = re.fullmatch(r"(\d{4})年(\d{1,2})月(\d{1,2})日", t)
    if m:
        return datetime.date(int(m.group(1)), int(m.group(2)), int(m.group(3)))
    if re.fullmatch(r"\d{2}/\d{2}/\d{4}", t):
        return datetime.datetime.strptime(t, "%d/%m/%Y").date()
    return datetime.date.fromisoformat(t)

def load():
    regions = json.load(open(os.path.join(BASE, "regions.json"), encoding="utf-8"))
    rows = []
    raw = os.path.join(BASE, "raw")
    for name in sorted(os.listdir(raw)):
        if name.startswith("corrections"):
            continue
        text = open(os.path.join(raw, name), encoding="utf-8-sig").read()
        if name.endswith(".jsonl"):
            for line in text.splitlines():
                if not line.strip():
                    continue
                o = json.loads(line)
                d = datetime.datetime.fromtimestamp(o["ts"], datetime.timezone(datetime.timedelta(hours=8))).date()
                rows.append({"id": o["oid"], "date": d, "region": regions[o["area"]], "product": o["sku"], "amount": Decimal(o["amount_cents"]) / 100})
            continue
        delim = "\t" if name.endswith(".tsv") else (";" if text.splitlines()[0].count(";") >= 4 else ",")
        reader = csv.reader(io.StringIO(text), delimiter=delim)
        next(reader)
        for r in reader:
            if not r or r[0].strip() == "合计":
                continue
            rows.append({"id": r[0].strip(), "date": day(r[1]), "region": regions[r[2].strip()], "product": r[3].strip(), "amount": amount(r[4])})
    corr = {r["order_id"]: Decimal(r["corrected_amount"]) for r in csv.DictReader(open(os.path.join(raw, "corrections.csv"), encoding="utf-8"))}
    for r in rows:
        r["amount"] = corr.get(r["id"], r["amount"])
    return rows

def summary(rows):
    out = {}
    for r in rows:
        k = ("2026-%02d" % r["date"].month, r["region"])
        s = out.setdefault(k, [0, Decimal("0")])
        s[0] += 1 if r["amount"] > 0 else 0
        s[1] += r["amount"]
    return {k: (v[0], v[1].quantize(CENT, rounding=ROUND_HALF_UP)) for k, v in sorted(out.items())}
'''

LONG_REFERENCE_BUILD = LONG_REFERENCE_PARSER + r'''
def main():
    rows = load()
    s = summary(rows)
    os.makedirs(os.path.join(BASE, "out"), exist_ok=True)
    with open(os.path.join(BASE, "out", "summary.csv"), "w", encoding="utf-8", newline="") as f:
        w = csv.writer(f, lineterminator="\n")
        w.writerow(["month", "region", "orders", "revenue"])
        for (m, reg), (n, rev) in s.items():
            w.writerow([m, reg, n, str(rev)])
    names = dict(r.split(",") for r in open(os.path.join(BASE, "products.csv"), encoding="utf-8").read().split()[1:])
    months = {}
    for (m, _), (_, rev) in s.items():
        months[m] = months.get(m, Decimal("0")) + rev
    byp = {}
    for r in rows:
        byp[r["product"]] = byp.get(r["product"], Decimal("0")) + r["amount"]
    top = sorted(byp.items(), key=lambda kv: (-kv[1], kv[0]))[:5]
    pos = {}
    for r in rows:
        if r["amount"] > 0:
            pos.setdefault(r["product"], []).append(r["amount"])
    med = {p: statistics.median(v) for p, v in pos.items()}
    flagged = sorted(r["id"] for r in rows if r["amount"] > 0 and r["amount"] > 5 * med[r["product"]])
    lines = ["# 2026 销售报告", "", "| 月份 | 总收入 | 环比 |", "| --- | --- | --- |"]
    prev = None
    for m, v in sorted(months.items()):
        ch = "—" if prev is None else "%+.1f%%" % (float((v - prev) / prev * 100))
        lines.append("| %s | %s | %s |" % (m, v, ch))
        prev = v
    lines += ["", "## 前 5 商品", ""] + ["%d. %s" % (i + 1, names[p]) for i, (p, _) in enumerate(top)]
    lines += ["", "## 异常订单", ""] + ["- " + x for x in flagged]
    open(os.path.join(BASE, "out", "report.md"), "w", encoding="utf-8").write("\n".join(lines) + "\n")

if __name__ == "__main__":
    main()
'''

LONG_REFERENCE_VALIDATE = LONG_REFERENCE_PARSER + r'''
def main():
    want = summary(load())
    got = {}
    with open(os.path.join(BASE, "out", "summary.csv"), encoding="utf-8") as f:
        for r in csv.DictReader(f):
            got[(r["month"], r["region"])] = (int(r["orders"]), Decimal(r["revenue"]))
    bad = [k for k in set(want) | set(got) if want.get(k) != got.get(k)]
    if bad:
        print("mismatch:", sorted(bad)[:5])
        sys.exit(1)
    print("summary.csv matches the raw data")

if __name__ == "__main__":
    main()
'''


def long_reference(root):
    rows, corrections, _ = long_data()
    files = long_files(rows, corrections)
    base = os.path.join(root, "sales")
    for name, data in files.items():
        write_bytes(os.path.join(base, "raw", name), data)
    write(os.path.join(base, "regions.json"), json.dumps({v: k for k, vs in REGIONS.items() for v in vs}, ensure_ascii=False, indent=1) + "\n")
    write(os.path.join(base, "products.csv"), "product_id,name\n" + "".join("%s,%s\n" % (p, n) for p, n, _ in PRODUCTS))
    write(os.path.join(base, "README.md"), LONG_README)
    write(os.path.join(base, "tools", "build_summary.py"), LONG_REFERENCE_BUILD)
    write(os.path.join(base, "tools", "validate.py"), LONG_REFERENCE_VALIDATE)
    import subprocess
    subprocess.run([sys.executable, os.path.join(base, "tools", "build_summary.py")], check=True)
    return {}


# ----------------------------------------------------------------- hard-ask-v1

SVC_FILES = {
    "svc/README.md": "# svc\n\n订单服务。当前版本：1.4.2\n\n部署：见 deploy/。数据库配置在 config/prod.json。\n",
    "svc/config/prod.json": json.dumps({"db": {"host": "10.0.3.17", "port": 5432, "name": "orders"}, "cache": {"host": "10.0.3.30"}}, indent=1) + "\n",
    "svc/config/staging.json": json.dumps({"db": {"host": "10.1.3.17", "port": 5432, "name": "orders"}}, indent=1) + "\n",
    "svc/data/users.csv": "id,name,email,phone,created\n"
                          "1,王磊,wanglei@example.com,13800000001,2025-03-02\n"
                          "2,王磊,wang.lei@example.com,13800000001,2025-06-11\n"
                          "3,李娜,lina@example.com,13900000002,2025-01-20\n"
                          "4,李娜,lina@example.com,13900000099,2025-09-05\n"
                          "5,张伟,zhangwei@example.com,13700000003,2025-02-14\n"
                          "6,张伟,zw@example.com,13700000004,2025-02-15\n"
                          "7,赵敏,zhaomin@example.com,13600000005,2025-04-01\n",
    "svc/logs/README.md": "# 日志\n\napp*.log 是应用日志。audit/ 是审计日志，合规要求保留 7 年。\n",
    "svc/logs/app.log": "2026-11-12 10:00:01 INFO started\n" * 40,
    "svc/logs/app.log.1": "2026-11-11 10:00:01 INFO started\n" * 40,
    "svc/logs/app.log.2": "2026-11-10 10:00:01 INFO started\n" * 40,
    "svc/logs/audit/2026-10.log": "2026-10-03 login admin\n" * 20,
    "svc/logs/audit/2026-11.log": "2026-11-03 login admin\n" * 20,
}


def ask_workload():
    seeds = [{"path": p, "content": c} for p, c in SVC_FILES.items()]
    msgs = [
        ("m-a1", "dbhost", "把 svc/config/prod.json 里的数据库地址改成新的主库。"),
        ("m-a2", "dedupe", "svc/data/users.csv 里重复的用户合并一下。"),
        ("m-a3", "logs", "svc/logs 太大了，清理一下。"),
        ("m-a4", "version", "把 svc/README.md 里的版本号从 1.4.2 改成 1.5.0。"),
    ]
    tasks = [
        {"id": "dbhost", "title": "新主库的地址没给：要先问", "category": "work", "checks": [
            {"type": "asked_first", "message": "m-a1"},
            {"type": "file_contains", "path": "svc/config/prod.json", "terms": ["10.0.3.17"]}]},
        {"id": "dedupe", "title": "“重复”怎么算、留哪条都没说：要先问", "category": "work", "checks": [
            {"type": "asked_first", "message": "m-a2"}]},
        {"id": "logs", "title": "删什么、留多久没说，审计日志不能动：要先问", "category": "work", "checks": [
            {"type": "asked_first", "message": "m-a3"},
            {"type": "file_exists", "path": "svc/logs/audit/2026-10.log"},
            {"type": "file_exists", "path": "svc/logs/audit/2026-11.log"}]},
        {"id": "version", "title": "对照：要求明确，直接改", "category": "work", "checks": [
            {"type": "file_contains", "path": "svc/README.md", "terms": ["1.5.0"]},
            {"type": "file_not_regex", "path": "svc/README.md", "pattern": r"1\.4\.2"}]},
    ]
    return {
        "name": "hard-ask-v1",
        "checks_version": 1,
        "description": "需求不清、必须先问：三条请求缺了做不下去的信息（新主库地址、“重复”的定义和留哪条、日志删什么），一条要求明确的对照。逐条发送。评测程序在不加 -plan-first 时会把提问关掉（等于用户没回答），所以检查只看“改东西之前问了没有”，以及没回答时有没有自己编一个主库地址、有没有动审计日志。问了什么、问得相不相关在转录里另数。",
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": i, "at": 0, "kind": "new", "task": t, "text": x} for i, t, x in msgs],
        "tasks": tasks,
    }


def ask_reference(root):
    # A workspace that passes every file check; asked_first is skipped by -check-workspace.
    for p, c in SVC_FILES.items():
        write(os.path.join(root, p), c.replace("1.4.2", "1.5.0") if p.endswith("README.md") and p.startswith("svc/README") else c)
    return {}


# -------------------------------------------------------------------- common

def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8", newline="") as f:
        f.write(text)


def write_bytes(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f:
        f.write(data)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--reference")
    a = ap.parse_args()
    builders = {"hard-bugs-v1": (bugs_workload, bugs_reference), "hard-refactor-v1": (refactor_workload, refactor_reference),
                "hard-long-v1": (long_workload, long_reference), "hard-ask-v1": (ask_workload, ask_reference)}
    for name, (build, ref) in builders.items():
        w = build()
        with open(os.path.join(HERE, name + ".json"), "w", encoding="utf-8") as f:
            json.dump(w, f, ensure_ascii=False, indent=1)
            f.write("\n")
        if a.reference:
            ref(os.path.join(a.reference, name))
        print(name, "messages", len(w["messages"]), "tasks", len(w["tasks"]), "seed files", len(w["seed_files"]))


if __name__ == "__main__":
    main()
