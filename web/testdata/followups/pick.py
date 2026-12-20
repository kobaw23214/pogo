"""Build snapshots.jsonl: 22 Chinese conversation cuts from real-model eval transcripts, and 8 English
prompts whose assistant reply the harness's seed mode fetches. A cut ends at a run's final answer."""
import json, os, sys, glob, re
EV, OUT = sys.argv[1], sys.argv[2]
cjk = re.compile(r'[一-鿿]')
PLAN = [  # group, kind, how many
    ("gate6", "code", 4), ("hard3-bugs", "code", 2), ("hard3-refactor", "code", 1), ("hard3-ask", "code", 2), ("hard4-etl", "code", 1), ("finish", "code", 1),
    ("mem-web", "research", 3), ("compact-long", "research", 2),
    ("fix-handoff", "dispatch", 2), ("fix-history", "dispatch", 2), ("state-handoff", "dispatch", 1), ("wf", "dispatch", 2),
]
def messages(f):
    out = []
    for line in open(f, encoding='utf-8'):
        try: r = json.loads(line)
        except Exception: continue
        if r.get('type') == 'message' and isinstance(r.get('message'), dict):
            out.append(r['message'])
    return out
def final(m):
    if m.get('role') != 'assistant': return ''
    blocks = m.get('content') or []
    if any(b.get('type') == 'tool_use' for b in blocks): return ''
    return ''.join(b.get('text', '') for b in blocks if b.get('type') == 'text').strip()
snaps = []
for group, kind, n in PLAN:
    cands = []
    for f in sorted(glob.glob(os.path.join(EV, 'out', group, '*-r1', 'sessions', '*.jsonl'))):
        msgs = messages(f)
        for i, m in enumerate(msgs):
            t = final(m)
            if len(t) >= 60 and len(cjk.findall(t)) > len(t) * 0.15:
                cands.append((f, i, msgs))
    if not cands:
        print('no candidates in', group); continue
    step = max(1, len(cands) // n)
    for k in range(n):
        f, i, msgs = cands[min(len(cands) - 1, k * step + step // 2)]
        kept = []
        for m in msgs[max(0, i - 7): i + 1]:
            m = dict(m)
            blocks = []
            for b in m.get('content') or []:
                b = dict(b)
                for key in ('text', 'thinking'):
                    if isinstance(b.get(key), str) and len(b[key]) > 4000:
                        b[key] = b[key][:4000]
                blocks.append(b)
            m['content'] = blocks
            m.pop('call', None)
            kept.append(m)
        snaps.append({"id": f"{group}-{k+1}", "kind": kind, "lang": "zh", "messages": kept})
EN = [
    ("en-code-1", "code", "How do I make a Python dataclass immutable but still have a computed field that is derived from the others?"),
    ("en-code-2", "code", "My Go HTTP server leaks goroutines when clients disconnect in the middle of a streamed response. What should I check?"),
    ("en-code-3", "code", "Write a bash one-liner that lists the 10 largest files under the current directory, skipping anything inside .git."),
    ("en-research-1", "research", "What are the main differences between PostgreSQL logical and physical replication, and when would I pick each?"),
    ("en-research-2", "research", "Summarize the trade-offs of running SQLite in production for a small SaaS with one app server."),
    ("en-research-3", "research", "Explain how HTTP/3 differs from HTTP/2 in ways that matter to a web developer."),
    ("en-plan-1", "dispatch", "I need to move our team's CI from Jenkins to GitHub Actions over the next month. Draft a plan with milestones and owners."),
    ("en-plan-2", "dispatch", "Plan a 3-day trip to Kyoto in late November, focused on gardens and food. I'm staying near Kyoto Station."),
]
for sid, kind, prompt in EN:
    snaps.append({"id": sid, "kind": kind, "lang": "en", "messages": [{"role": "user", "content": [{"type": "text", "text": prompt}]}]})
with open(OUT, 'w', encoding='utf-8') as fh:
    for s in snaps:
        fh.write(json.dumps(s, ensure_ascii=False) + "\n")
print(len(snaps), 'snapshots;', sum(1 for s in snaps if s['lang'] == 'zh'), 'zh', sum(1 for s in snaps if s['lang'] == 'en'), 'en;', os.path.getsize(OUT), 'bytes')
for s in snaps[:22]:
    last = s['messages'][-1]
    print(s['id'], s['kind'], len(s['messages']), ''.join(b.get('text','') for b in last['content'] if b.get('type')=='text')[:70].replace('\n',' '))
