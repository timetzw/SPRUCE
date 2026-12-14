#!/usr/bin/env python3
"""Summarize the CSV files of a results directory as tables in report.md.

  scripts/make_report.py [results/small]      -> results/small/report.md
"""
import csv, pathlib, statistics, sys
from collections import defaultdict

ROOT = pathlib.Path(__file__).resolve().parent.parent
D = pathlib.Path(sys.argv[1]) if len(sys.argv) > 1 else ROOT / 'results' / 'small'
EXPERIMENTS = ('online128', 'online64', 'e2e', 'e2e-prefix0')


def load(name):
    p = D / f'{name}.csv'
    return list(csv.DictReader(open(p))) if p.exists() else []


def med(rows, key):
    v = [float(r[key]) for r in rows if r.get(key) not in ('', None) and r['status'] == 'OK']
    return statistics.median(v) if v else None


def group(rows, *keys):
    g = defaultdict(list)
    for r in rows:
        g[tuple(r[k] for k in keys)].append(r)
    return g


def f(x, d=3):
    return '–' if x is None else f'{x:.{d}f}'


def n2(n):
    n = int(n)
    return f'2^{n.bit_length() - 1}' if n & (n - 1) == 0 else str(n)


def points(rows, *keys):
    """Distinct values of keys, sorted numerically."""
    return sorted({tuple(r[k] for k in keys) for r in rows}, key=lambda t: tuple(float(x) for x in t))


out = []


def table(title, header, rows):
    out.extend([f'\n## {title}\n', '| ' + ' | '.join(header) + ' |', '|' + '---|' * len(header)])
    out.extend('| ' + ' | '.join(map(str, r)) + ' |' for r in rows)


def online(name, title, base, base_name):
    rows = load(name)
    if not rows:
        return
    g = group(rows, 'protocol', 'parties', 'inputs')
    body = []
    for n, N in points(rows, 'inputs', 'parties'):
        s, b = g.get(('spruce', N, n), []), g.get((base, N, n), [])
        body.append([N, n2(n), f(med(s, 'online_s')), f(med(b, 'online_s')),
                     f(med(s, 'online_comm_mib'), 2), f(med(b, 'online_comm_mib'), 2)])
    table(title, ['N', 'n', 'SPRUCE s', f'{base_name} s', 'SPRUCE MiB', f'{base_name} MiB'], body)


online('online128', 'Online phase, 128-bit: SPRUCE vs PULSE', 'pulse', 'PULSE')
online('online64', 'Online phase, 64-bit: SPRUCE vs DZBC25', 'dzbc', 'DZBC25')

rows = load('e2e')
if rows:
    base = {64: ('dzbc', group(load('online64'), 'protocol', 'parties', 'inputs')),
            128: ('pulse', group(load('online128'), 'protocol', 'parties', 'inputs'))}
    g = group(rows, 'bits', 'parties', 'inputs')
    body = []
    for b, n, N in points(rows, 'bits', 'inputs', 'parties'):
        rs = g[(b, N, n)]
        name, bg = base[int(b)]
        body.append([b, N, n2(n), f(med(rs, 'triples'), 0), f(med(rs, 'offline_s')), f(med(rs, 'online_s')),
                     f(med(rs, 'e2e_s')), f(med(rs, 'offline_comm_mib'), 1), f(med(bg.get((name, N, n), []), 'e2e_s'))])
    table('End to end with preprocessing',
          ['bits', 'N', 'n', 'triples', 'SPRUCE prep s', 'SPRUCE online s', 'SPRUCE total s', 'SPRUCE prep MiB',
           'DZBC25 (64) / PULSE (128) total s'], body)

rows = load('e2e-prefix0')
if rows:
    g = group(rows, 'bits', 'parties', 'inputs')
    table('SPRUCE preprocessing with exact_prefix_bits=0', ['bits', 'N', 'n', 'triples', 'prep s', 'prep MiB'],
          [[b, N, n2(n), f(med(g[(b, N, n)], 'triples'), 0), f(med(g[(b, N, n)], 'offline_s')),
            f(med(g[(b, N, n)], 'offline_comm_mib'), 1)] for b, n, N in points(rows, 'bits', 'inputs', 'parties')])

all_rows = [r for e in EXPERIMENTS for r in load(e)]
hosts = sorted({h for r in all_rows for h in r.get('host', '').split(',') if h})
failed = [r for r in all_rows if r['status'] != 'OK']
hdr = ['# Results', '',
       f'Directory `{D}`, network `{all_rows[0]["network"] if all_rows else "–"}`, '
       + (f'parties on {len(hosts)} machines (party i on machine i mod {len(hosts)}).' if len(hosts) > 1 else 'all parties on one machine.')
       + ' Times are medians in seconds; communication is the total of all parties in MiB.']
if failed:
    hdr += ['', f'**{len(failed)} run(s) failed**; see the `status` and `note` columns of the CSV files.']
if not all_rows:
    hdr += ['', 'No results found.']
(D / 'report.md').write_text('\n'.join(hdr + out) + '\n')
print('\n'.join(hdr + out))
print(f'\nwrote {D / "report.md"}')
