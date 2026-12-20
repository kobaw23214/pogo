"""Summarise follow-up runs: score.py SNAPSHOTS RUN.jsonl [RUN.jsonl ...] [--judge JUDGE.jsonl ...]"""
import json, re, sys, statistics
args = sys.argv[1:]
snaps = {json.loads(l)['id']: json.loads(l) for l in open(args[0])}
runs, judges, mode = [], [], 'run'
for a in args[1:]:
    if a == '--judge': mode = 'judge'; continue
    (judges if mode == 'judge' else runs).append(a)
han = re.compile(r'[一-鿿]')
pzh = re.compile(r'它|这个|那个|这些|那些|该[^死]|此[处项条]|上述|前面那|刚才那')
pen = re.compile(r'(?i)\b(it|its|this|that|these|those|them|they)\b')
def reply(s):
    for m in reversed(s['messages']):
        if m['role'] == 'assistant':
            t = ''.join(b.get('text', '') for b in m.get('content') or [] if b.get('type') == 'text').strip()
            if t: return t
    return ''
def zh(t): return len(han.findall(t)) * 3 >= len(re.findall(r'[A-Za-z]', t)) and len(han.findall(t)) > 0
def checks(first, rep):
    if not first: return dict(present=False, language=False, no_pronoun=False, length=False)
    z = zh(first)
    length = (len(han.findall(first)) <= 30 and len(first) <= 60) if z else len(first) <= 80
    return dict(present=True, language=z == zh(rep), no_pronoun=not (pzh if z else pen).search(first), length=length and len(first) >= 3)
for path in runs:
    rows = [json.loads(l) for l in open(path)]
    agg = {k: 0 for k in ('present', 'language', 'no_pronoun', 'length')}
    for r in rows:
        for k, v in checks(r['first'], reply(snaps[r['id']])).items(): agg[k] += v
    outs = [r['output_tokens'] for r in rows if not r.get('error')]
    served = sorted({r.get('served', '') for r in rows})
    print(f"{path.split('/')[-1]}: n={len(rows)} served={served} " + ' '.join(f"{k}={v}/{len(rows)}" for k, v in agg.items()) +
          f" chips={statistics.mean(len(r.get('prompts') or []) for r in rows):.1f} out_tokens mean={statistics.mean(outs):.0f} median={statistics.median(outs):.0f} errors={sum(1 for r in rows if r.get('error'))}" +
          f" first_len_mean={statistics.mean(len(r['first']) for r in rows if r['first']):.1f}")
for path in judges:
    rows = [json.loads(l) for l in open(path)]
    ok = [r for r in rows if r.get('winner')]
    w = {k: sum(1 for r in ok if r['winner'] == k) for k in ('a', 'b', 'tie')}
    by = {}
    for r in ok: by.setdefault(r['kind'] + '/' + r['lang'], {'a': 0, 'b': 0, 'tie': 0})[r['winner']] += 1
    print(f"{path.split('/')[-1]}: judged={len(ok)} a(before)={w['a']} b(after)={w['b']} tie={w['tie']} a_answered={sum(r['a_answered'] for r in ok)} b_answered={sum(r['b_answered'] for r in ok)} skipped/errors={len(rows)-len(ok)} served={sorted({r.get('served','') for r in rows})}")
    print('   by kind/lang:', by)
