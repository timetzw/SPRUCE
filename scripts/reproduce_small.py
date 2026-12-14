#!/usr/bin/env python3
"""Run a grid of benchmark points and summarize them in <outdir>/report.md.

  scripts/reproduce_small.py                 # online + e2e on N in {3,4,6} x n in {2^12, 2^14, 2^16}
  scripts/reproduce_small.py online          # online phase only: SPRUCE vs PULSE (128-bit) and DZBC25 (64-bit)
  scripts/reproduce_small.py e2e             # SPRUCE with OT-based preprocessing
  scripts/reproduce_small.py online --parties 3,4 --logn 12,14
  scripts/reproduce_small.py --quick         # N=3, n=2^12 only
  scripts/reproduce_small.py --list          # list the experiments and their runs

Experiments:
  online128    online phase, 128-bit: SPRUCE vs PULSE
  online64     online phase, 64-bit: SPRUCE vs DZBC25
  e2e          SPRUCE with OT-based preprocessing, 64- and 128-bit
  e2e-prefix0  e2e with exact_prefix_bits=0
Groups: online = online128 + online64; all = online + e2e (the default).

Each experiment appends rows to <outdir>/<experiment>.csv (default outdir
results/small). Parties run on this machine unless --hosts is given (see
scripts/cluster.py). Points that would not fit in memory are skipped.
"""
import argparse, os, pathlib, subprocess, sys, time

ROOT = pathlib.Path(__file__).resolve().parent.parent
RUN = [sys.executable, str(ROOT / 'scripts' / 'run_local.py')]


def ints(text):
    return [int(x) for x in str(text).split(',') if x.strip()]


# experiment -> (description, run_local.py argument lists)
def experiments(quick, parties=None, logn=None):
    Ns = [3] if quick else (parties or [3, 4, 6])
    ns = [4096] if quick else [2 ** k for k in (logn or [12, 14, 16])]
    E = {}
    E['online128'] = ('online phase, 128-bit: SPRUCE vs PULSE',
               [['spruce', '-N', N, '-n', n, '--bits', 128] for N in Ns for n in ns] +
               [['pulse', '-N', N, '-n', n] for N in Ns for n in ns])
    E['online64'] = ('online phase, 64-bit: SPRUCE vs DZBC25',
               [['spruce', '-N', N, '-n', n, '--bits', 64] for N in Ns for n in ns] +
               [['dzbc', '-N', N, '-n', n] for N in Ns for n in ns])
    E['e2e'] = ('SPRUCE with OT-based preprocessing, 64- and 128-bit',
               [['spruce', '-N', N, '-n', n, '--bits', b, '--prep', 'real'] for b in (64, 128) for n in ns for N in Ns])
    E['e2e-prefix0'] = ('e2e with exact_prefix_bits=0',
                [['spruce', '-N', N, '-n', n, '--bits', b, '--prep', 'real', '--exact-prefix-bits', 0]
                 for b in (64, 128) for n in ns for N in Ns])
    return E


# Approximate peak memory of one party, in bytes per element of the union input N*n.
MEM_PER_ELEMENT = {'pulse': 18e3, 'dzbc': 10e3, 'spruce': 3e3}


def mem_needed(args, n_hosts=1):
    """Peak memory on the busiest host: parties per host x one party's peak."""
    proto, N, n = args[0], int(args[args.index('-N') + 1]), int(args[args.index('-n') + 1])
    return -(-N // n_hosts) * MEM_PER_ELEMENT[proto] * N * n


def mem_available():
    try:
        for line in open('/proc/meminfo'):
            if line.startswith('MemAvailable:'):
                return int(line.split()[1]) * 1024
    except OSError:
        pass
    return None


GROUPS = {'online': ['online128', 'online64'], 'all': ['online128', 'online64', 'e2e']}
DEFAULT = GROUPS['all']


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('experiments', nargs='*', help='experiments or groups (online, all); see --list')
    ap.add_argument('--quick', action='store_true', help='N=3, n=2^12 only')
    ap.add_argument('--parties', type=ints, help='N values for online and e2e (default 3,4,6)')
    ap.add_argument('--logn', type=ints, help='log2(n) values for online and e2e (default 12,14,16)')
    ap.add_argument('--list', action='store_true')
    ap.add_argument('--repeat', type=int, default=1, help='repetitions per point (default 1)')
    ap.add_argument('--network', default=os.environ.get('NETWORK_LABEL', 'loopback'),
                    help='label for the rows, e.g. wan40 after `sudo scripts/netem_lo.py setup wan40`')
    ap.add_argument('--no-mem-check', action='store_true', help='run points even if they may not fit in memory')
    ap.add_argument('--hosts', default=os.environ.get('SPRUCE_HOSTS', ''),
                    help='comma-separated machines, party i on host i mod len (see scripts/run_local.py); '
                         'default: all parties on this host')
    ap.add_argument('--outdir', default=str(ROOT / 'results' / 'small'))
    a = ap.parse_args()
    E = experiments(a.quick, a.parties, a.logn)
    sel = []
    for x in a.experiments or DEFAULT:
        for k in GROUPS.get(x, [x]):
            if k not in sel:
                sel.append(k)
    if a.list:
        for k, (desc, runs) in E.items():
            mark = '*' if k in sel else ' '
            print(f'{mark} {k:12s} {len(runs):3d} runs  {desc}')
        print('(* = selected by these options)')
        return 0
    for k in sel:
        if k not in E:
            sys.exit(f'unknown experiment {k}; use --list')
    out = pathlib.Path(a.outdir)
    out.mkdir(parents=True, exist_ok=True)
    failures, skipped = 0, []
    t0 = time.time()
    for k in sel:
        desc, runs = E[k]
        print(f'\n=== {k}: {desc}', flush=True)
        for r in range(a.repeat):
            for args in runs:
                argv = RUN + [str(x) for x in args] + ['--out', str(out / f'{k}.csv'), '--network', a.network]
                if a.hosts:
                    argv += ['--hosts', a.hosts]
                need, avail = mem_needed(args, len([h for h in a.hosts.split(',') if h]) or 1), mem_available()
                if not a.no_mem_check and avail and need > 0.9 * avail:
                    msg = (f'{k}: skipped {" ".join(map(str, args))}: needs ~{need / 2**30:.0f} GiB, '
                           f'{avail / 2**30:.0f} GiB available (--no-mem-check to force)')
                    print(msg, flush=True)
                    skipped.append(msg)
                    continue
                print('$ ' + ' '.join(argv[1:]), flush=True)
                if subprocess.run(argv).returncode != 0:
                    failures += 1
    print(f'\nfinished in {time.time() - t0:.0f} s with {failures} failed run(s), {len(skipped)} skipped', flush=True)
    for m in skipped:
        print('  ' + m, flush=True)
    subprocess.run([sys.executable, str(ROOT / 'scripts' / 'make_report.py'), str(out)])
    return 1 if failures else 0


if __name__ == '__main__':
    sys.exit(main())
