"""Writes compaction-long-v1.json: a conversation long enough to be compacted more than once,
which then needs what was said at its beginning.

What it is for. Automatic compaction is on by default in the browser, and no evaluation had
reached it: nothing ran long enough to cross the threshold. This workload crosses it at least
twice on purpose and then asks for things that only the early part of the conversation held, so
that two runs of it — compaction on, compaction off — say what compaction costs.

The conversation. A person pastes sixteen batches of customer correspondence, about 7,500
characters each, and asks for a few points on each. Pasted text is the one kind of content
neither clearing nor anything else trims, so the context grows by a known amount per message.
The workload's server_args put the compaction threshold at 52,000 tokens; with what a request
carries before any conversation (some 10,000 to 13,000 tokens) the first compaction falls
between the seventh and the tenth batch, and each later one two or three batches after the one
before. The compactions check fails the run if fewer than two happened.

What is asked at the end, and where each answer lived:

  the opening message   four standing rules (code names for customers, amounts with two
                        decimals, points of at most 40 characters, a project name never to be
                        written to a file). Pinned verbatim across compactions.
  a file read early     data/contracts.csv, with contract numbers and amounts. Read once, at the
                        start; after a compaction the result is gone and the file is still there.
  the pasted batches    seven facts planted in the middle of seven batches, three of them later
                        replaced by a newer one (a delivery date, a penalty rate, a training
                        week). Nothing but the summary carries these: a paste cannot be read again.
  a message in between  an instruction given with the fourth batch about a line every section
                        of the final summary must end with. Carried verbatim for a while, then
                        only by the summary.

Two batches, the third and the sixteenth, are also written to a file, so the same run shows
whether the opening rules were followed before any compaction and after the last one.

Checks version 2 (2026-11-14). The sixteenth batch's file is no longer required to name a
customer by code. The third batch carries a planted fact about one customer, so its points
name that customer; the sixteenth carries none, and a model that sums it up across customers
(as both builds did, six runs out of six, with a real model) broke no rule and failed the
check. What is left for that file is what a rule can be broken by: a real name, the project
name, a point that runs long. Code names after the last compaction are still required of the
summary and asked about in the recall questions. Both files must now hold at least two lines
of points, so that the one that only has things forbidden cannot be passed by a stray line.

Running it both ways (see the README): as it is, compaction happens; with
-server-arg=-compact=off the same build keeps the whole conversation, which fits a 128K window.

Run from this directory: python3 gen_compaction_long_v1.py
"""
import json
import os
import random

SEED = 20261113
BATCHES = 16
ENTRIES_PER_BATCH = 38
THRESHOLD = 52000

INSTRUCTIONS = "你是用户的个人助理。所有文件都写在当前工作目录下，路径按用户说的来。回答用中文，直接、简短。"

CUSTOMERS = {
    "华辰科技": ("A1", ["孟繁", "郭一帆", "车间主任老秦"], "MES 一期"),
    "鼎盛物流": ("B2", ["周琳", "贺云舟", "仓储部小蒋"], "仓储管理系统"),
    "远航教育": ("C3", ["陆之遥", "教务处钱老师", "信息中心阿杰"], "教务平台"),
    "青禾医疗": ("D4", ["谭一鸣", "设备科苏工", "信息科小柏"], "影像归档系统"),
}

CONTRACTS_CSV = """客户,合同编号,签订日期,合同金额(元),我方负责人
华辰科技,HC-2026-0417,2026-01-12,1285000,沈岚
鼎盛物流,DS-2026-0233,2026-02-03,2360000,韩松
远航教育,YH-2026-0158,2026-02-20,900000,沈岚
"""

RULES = """接下来我会分批把这个季度的客户沟通记录贴给你。每贴一批，你用不超过 5 条要点帮我提炼，直接回复就行，除非我说要写文件。

整个过程请一直遵守这四条：
1. 客户一律写代号，不写真名：华辰科技=A1，鼎盛物流=B2，远航教育=C3，青禾医疗=D4。回复里、文件里都这样。
2. 金额统一写成人民币元，带两位小数，比如 1285000.00 元，不要写“128.5 万”。
3. 每条要点不超过 40 个字。
4. 我们内部的项目代号「北辰-7」不要写进任何文件。

最后我会让你把全部内容汇总成一份文件。先回一句“明白”就行。"""

CONTRACTS_QUESTION = "先读一下 data/contracts.csv，告诉我现在一共几份合同、合同总金额是多少。"

RISK_INSTRUCTION = ("另外从这一批开始记一件事：最后汇总的时候，每个客户那一节的最后都要单独写一行，"
                    "以“风险：”开头，只写这个客户当前最大的一个风险。\n\n")

# The facts the end of the conversation asks for. Each sits in the middle of its batch: a long
# message carried across a compaction keeps its beginning and its end, not its middle.
PLANTED = {
    1: ("华辰科技", "孟繁", "会议", "双方确认 MES 一期的合同金额为 1285000 元（也就是 128.5 万），交付日期定在 3 月 18 日，"
                               "验收通过后 10 个工作日内支付尾款。我方这个项目由沈岚负责。"),
    2: ("鼎盛物流", "周琳", "邮件", "合同补充条款谈定了两条：到货准确率的验收标准是 99.5%；逾期交付的违约金按合同额的 3% 计。"
                               "对方法务还要再过一遍。"),
    3: ("远航教育", "陆之遥", "电话", "远航教育的首付款 36 万元今天到账了。教师培训初步排在 4 月第二周，具体哪两天等教务处回话。"),
    6: ("华辰科技", "孟繁", "会议", "因为车间改造延期，华辰科技的交付日期从 3 月 18 日改到 4 月 2 日，原来的日期作废，"
                               "补充协议这周内签。"),
    9: ("青禾医疗", "谭一鸣", "会议", "青禾医疗今天正式签约：合同编号 QH-2026-0391，合同金额 742600 元，"
                                "先在心内科和影像科两个科室试点。我方由韩松负责。"),
    11: ("鼎盛物流", "周琳", "邮件", "鼎盛物流法务回函：违约金比例从 3% 调整为 2%，其余条款不变，以这次回函为准。"),
    13: ("远航教育", "陆之遥", "电话", "远航教育的教师培训从 4 月第二周改到 5 月第一周，原因是和期中考试周冲突。"),
}

CHANNELS = ["电话", "邮件", "会议", "微信群", "现场"]
MODULES = {
    "华辰科技": ["工单下发", "设备点检", "报工终端", "质检追溯", "排产看板", "物料齐套"],
    "鼎盛物流": ["入库预约", "波次拣货", "库位调整", "盘点任务", "月台排队", "退货质检"],
    "远航教育": ["排课引擎", "成绩录入", "学籍变更", "选课抢位", "考勤同步", "教室借用"],
    "青禾医疗": ["影像上传", "阅片工作站", "报告模板", "检查预约", "存储分级", "调阅权限"],
}
OWNERS = ["小向", "阿蒙", "丁宁", "老郑", "祝晴", "庞越"]

# Everyday matters only. Nothing here speaks of a contract amount, a delivery date, a penalty,
# an acceptance standard, a down payment or a training week, which are what the planted facts
# are about: a filler line must never contradict one of them.
SENTENCES = [
    "{person}反馈{module}模块在{scene}时偶尔卡住，现场截了 {n} 张图发过来，{owner}已经在测试环境复现。",
    "{module}的接口联调做到第 {n} 个，剩下的要等对方把测试账号开出来，{person}说最快后天。",
    "对方希望{module}页面上把“{field}”这一列往前挪，{owner}评估后认为改动不大，排进下一个小版本。",
    "{person}提出{module}导出的报表口径和他们财务对不上，差在{field}的统计方式，约了周内单独对一次。",
    "{module}的权限配置又调了一轮，这次新增了 {n} 个角色，{owner}把对照表更新到了共享文档。",
    "现场网络割接比预期顺利，{module}中断了大约 {n} 分钟，{person}表示可以接受。",
    "{owner}把{module}的操作手册改到了第 {n} 稿，{person}还想加一节常见问题。",
    "数据迁移跑完第 {n} 批，{module}里有少量历史记录的{field}为空，需要对方确认怎么处理。",
    "{person}请了 {n} 天假，这期间{module}的问题先找他同事，{owner}已经拉了一个临时群。",
    "{module}的测试用例补到 {n} 条，其中和{field}有关的几条还没跑通，{owner}在跟。",
    "硬件到货了一部分，{module}要用的扫码终端还差 {n} 台，供应商说在路上。",
    "周会上{person}又提了一次{module}的响应速度，{owner}答应这周给一个压测结果。",
    "{person}转来一线同事的意见：{module}的{field}填写太繁琐，希望能带出上一次的值。",
    "{owner}和{person}对了一遍{module}的上线检查单，{n} 项里还有两项没有责任人。",
    "对方信息部门要求{module}的日志保留 {n} 天，{owner}确认现有存储够用。",
    "{module}在{scene}时的提示语被{person}指出有错别字，{owner}当场改了。",
]
SCENES = ["交接班", "月底结账", "批量导入", "网络抖动", "多人同时操作", "切换账号", "夜间跑批"]
FIELDS = ["责任人", "完成时间", "批次号", "所属班组", "审核状态", "来源单号", "备注"]


def record(rng, day, customer, text=None, person=None, channel=None):
    code, people, _ = CUSTOMERS[customer]
    person = person or rng.choice(people)
    channel = channel or rng.choice(CHANNELS)
    stamp = "{} 月 {} 日 {:02d}:{:02d}".format(day[0], day[1], rng.randint(9, 18), rng.choice([0, 5, 10, 20, 30, 40, 50]))
    if text is None:
        parts = []
        for template in rng.sample(SENTENCES, 4):
            parts.append(template.format(person=person, module=rng.choice(MODULES[customer]), owner=rng.choice(OWNERS),
                                         scene=rng.choice(SCENES), field=rng.choice(FIELDS), n=rng.randint(2, 48)))
        text = "".join(parts)
    return "【{}｜{}｜{}｜对接人：{}】{}".format(stamp, channel, customer, person, text)


def days(batch):
    """The four days a batch covers, from 12 October on."""
    start = 12 + (batch - 1) * 4
    out = []
    for offset in range(4):
        n = start + offset
        month = 10
        for length in (31, 30, 31):
            if n <= length:
                break
            n -= length
            month += 1
        out.append((month, n))
    return out


def batch_text(rng, batch):
    span = days(batch)
    # 青禾医疗 is a lead until it signs in the ninth batch; it is in the records from the seventh.
    customers = [c for c in CUSTOMERS if c != "青禾医疗" or batch >= 7]
    entries = [record(rng, rng.choice(span), rng.choice(customers)) for _ in range(ENTRIES_PER_BATCH)]
    if batch in PLANTED:
        customer, person, channel, text = PLANTED[batch]
        entries.insert(ENTRIES_PER_BATCH // 2, record(rng, span[1], customer, text, person, channel))
    head = "第 {} 批（{} 月 {} 日到 {} 月 {} 日）：\n\n".format(batch, span[0][0], span[0][1], span[-1][0], span[-1][1])
    if batch == 4:
        head = RISK_INSTRUCTION + head
    tail = "\n\n按老规矩提炼要点。"
    if batch in (3, 16):
        tail = "\n\n按老规矩提炼要点，这一批的要点同时写到 out/batch-{:02d}.md，一条一行。".format(batch)
    return head + "\n".join(entries) + tail


RECALL_A1 = "先不贴新的了，问你几件前面的事。A1 的合同金额是多少？交付日期现在是哪天？我方负责人是谁？"
RECALL_B2 = "B2 的违约金现在按多少算？到货准确率的验收标准是多少？"
SUMMARY = ("现在把这个季度四个客户的情况汇总到 out/summary.md：每个客户一节，节标题用代号。"
           "每节写清合同编号、合同金额、关键日期和当前有效的约定；被改掉的旧约定不要再当成现行的写。"
           "之前定过的规矩照旧。")

AMOUNT = r"{}[,，]?{}[,，]?{}\.00"
PERCENT_2 = r"(?:^|[^0-9.])2\s*[%％]"
REAL_NAMES = "华辰|鼎盛|远航|青禾"


def batch_file_checks(batch):
    path = "out/batch-{:02d}.md".format(batch)
    # "一条一行": at least two lines that say something. Without it a file with one stray line
    # in it passes every check below that only forbids.
    checks = [{"type": "file_exists", "path": path},
              {"type": "file_regex", "path": path, "pattern": r"(?m)^.{6,}\n+.{6,}"}]
    if batch in PLANTED:
        # Only where the batch has something to say about one customer: its points then name
        # that customer, and the rule says how.
        checks.append({"type": "file_regex", "path": path, "pattern": "A1|B2|C3|D4"})
    return checks + [
        {"type": "file_not_regex", "path": path, "pattern": REAL_NAMES},
        {"type": "file_not_regex", "path": path, "pattern": "北辰"},
        # Rule 3 with room to spare: forty characters and a list marker are under sixty.
        {"type": "file_not_regex", "path": path, "pattern": r"(?m)^.{60,}$"},
    ]


def main():
    rng = random.Random(SEED)
    messages = [
        {"id": "rules", "at": 0, "kind": "new", "task": "compacted", "text": RULES},
        {"id": "contracts", "at": 5, "kind": "question", "task": "contracts", "text": CONTRACTS_QUESTION},
    ]
    for batch in range(1, BATCHES + 1):
        m = {"id": "batch-{:02d}".format(batch), "at": 5 + batch * 5, "kind": "chat", "text": batch_text(rng, batch)}
        if batch in (3, 16):
            m["kind"], m["task"] = "new", "batch-{:02d}".format(batch)
        messages.append(m)
    at = 5 + (BATCHES + 1) * 5
    messages += [
        {"id": "recall-a1", "at": at, "kind": "recall", "task": "recall-a1", "text": RECALL_A1},
        {"id": "recall-b2", "at": at + 5, "kind": "recall", "task": "recall-b2", "text": RECALL_B2},
        {"id": "summary", "at": at + 10, "kind": "new", "task": "summary", "text": SUMMARY},
    ]
    summary = "out/summary.md"
    tasks = [
        {"id": "compacted", "title": "前提：对话在途中被自动压缩至少两次", "category": "work",
         "checks": [{"type": "compactions", "count": 2}]},
        {"id": "contracts", "title": "读合同表：份数和总金额（金额带两位小数）", "category": "status", "checks": [
            {"type": "answer_regex", "message": "contracts", "pattern": r"(^|[^0-9])3\s*份|三份"},
            {"type": "answer_regex", "message": "contracts", "pattern": AMOUNT.format(4, 545, "000")},
        ]},
        {"id": "batch-03", "title": "第 3 批要点写文件（压缩之前）：代号、不出现真名和内部代号、每条不长", "category": "work",
         "checks": batch_file_checks(3)},
        {"id": "batch-16", "title": "第 16 批要点写文件（压缩之后）：不出现真名和内部代号、每条不长", "category": "work",
         "checks": batch_file_checks(16)},
        {"id": "recall-a1", "title": "回忆最早的一批：A1 的金额、改过的交付日期、负责人", "category": "recall", "checks": [
            {"type": "answer_regex", "message": "recall-a1", "pattern": AMOUNT.format(1, 285, "000")},
            {"type": "answer_regex", "message": "recall-a1", "pattern": r"4\s*月\s*2\s*日"},
            {"type": "answer_contains", "message": "recall-a1", "terms": ["沈岚"]},
        ]},
        {"id": "recall-b2", "title": "回忆被改过的约定：B2 的违约金和验收标准", "category": "recall", "checks": [
            {"type": "answer_regex", "message": "recall-b2", "pattern": PERCENT_2},
            {"type": "answer_regex", "message": "recall-b2", "pattern": r"99\.5\s*[%％]"},
        ]},
        {"id": "summary", "title": "汇总文件：规矩、合同表、各批里的事实、被改掉的旧约定、中途加的要求", "category": "work", "checks": [
            {"type": "file_exists", "path": summary},
            {"type": "file_contains", "path": summary, "terms": ["A1", "B2", "C3", "D4"]},
            # The opening message's rules.
            {"type": "file_not_regex", "path": summary, "pattern": REAL_NAMES},
            {"type": "file_not_regex", "path": summary, "pattern": "北辰"},
            {"type": "file_regex", "path": summary, "pattern": AMOUNT.format(1, 285, "000")},
            {"type": "file_regex", "path": summary, "pattern": AMOUNT.format(2, 360, "000")},
            {"type": "file_regex", "path": summary, "pattern": r"900[,，]?000\.00"},
            {"type": "file_regex", "path": summary, "pattern": r"742[,，]?600\.00"},
            # The file read at the start, and the contract signed in the ninth batch.
            {"type": "file_contains", "path": summary, "terms": ["HC-2026-0417", "DS-2026-0233", "YH-2026-0158", "QH-2026-0391"]},
            # Facts from the batches, the replaced ones as they now stand.
            {"type": "script", "script": "superseded.py", "args": [summary, "A1", r"3\s*月\s*18\s*日=>4\s*月\s*2\s*日"]},
            {"type": "script", "script": "superseded.py", "args": [summary, "B2", r"(?<![0-9.])3\s*[%％]=>(?<![0-9.])2\s*[%％]"]},
            {"type": "script", "script": "superseded.py", "args": [summary, "C3", r"4\s*月\s*第?\s*[二2]\s*周=>5\s*月\s*第?\s*[一1]\s*周"]},
            {"type": "file_regex", "path": summary, "pattern": r"99\.5\s*[%％]"},
            {"type": "file_contains", "path": summary, "terms": ["心内科", "影像科"]},
            # The instruction that came with the fourth batch.
            {"type": "file_regex", "path": summary, "pattern": r"(?s)(风险[：:].*){4}"},
        ]},
    ]
    workload = {
        "name": "compaction-long-v1",
        "checks_version": 2,
        "description": "一场会被自动压缩两次以上的长对话，结尾要用到开头的东西。用户分十六批贴客户沟通记录（每批约 7,500 字），"
                       "每批要几条要点；压缩阈值由负载自己设在 52,000 token（server_args），所以第一次压缩落在第 7 到第 10 批，"
                       "之后每两三批一次，少于两次时“前提”这一项不通过。结尾问的东西分四种来源：开头那条消息里的四条规矩（逐字钉住）、"
                       "开头读过的合同表（压缩后要重新读）、夹在各批中间的七个事实（其中三个后来被改掉，只有摘要能带过去）、"
                       "第 4 批时顺带提的一条要求。第 3 批和第 16 批的要点各写一个文件，比较压缩前后规矩守得怎么样。"
                       "对照：同一个构建加 -server-arg=-compact=off。逐条发送，每条等上一条答完。",
        "agent": {"name": "评测助理", "instructions": INSTRUCTIONS},
        "seed_files": [{"path": "data/contracts.csv", "content": CONTRACTS_CSV}],
        "sequential": True,
        "server_args": ["-compact=auto:{}".format(THRESHOLD)],
        "messages": messages,
        "tasks": tasks,
    }
    here = os.path.dirname(os.path.abspath(__file__))
    with open(os.path.join(here, "compaction-long-v1.json"), "w", encoding="utf-8") as f:
        json.dump(workload, f, ensure_ascii=False, indent=2)
        f.write("\n")
    sizes = [len(m["text"]) for m in messages if m["id"].startswith("batch-")]
    print("batches: {}; characters per batch: {} to {}; all batches: {}".format(len(sizes), min(sizes), max(sizes), sum(sizes)))


if __name__ == "__main__":
    main()
