#!/usr/bin/env python3
"""Unbalanced inputs: party 0 holds 2^14 elements, the other
N-1 parties hold 2^8 each. SPRUCE runs on the actual sizes; DZBC25 and PULSE
need equal input sizes, so every party is padded to 2^14.

  scripts/unbalanced.py                       # N=6 on this machine
  scripts/unbalanced.py --network wan40       # after `sudo scripts/netem_lo.py setup wan40`
  scripts/cluster.py unbalanced               # on the machines in cluster_hosts.txt

Writes <outdir>/unbalanced.csv and <outdir>/report.md (default outdir results/unbalanced).
"""
import argparse, csv, os, pathlib, statistics, subprocess, sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
RUN = [sys.executable, str(ROOT / 'scripts' / 'run_local.py')]


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('--parties', '-N', type=int, default=6)
    ap.add_argument('--large', type=int, default=14, help='log2 of party 0\'s input size (default 14)')
    ap.add_argument('--small', type=int, default=8, help='log2 of the other parties\' input size (default 8)')
    ap.add_argument('--repeat', type=int, default=1, help='repetitions per point (default 1)')
    ap.add_argument('--network', default=os.environ.get('NETWORK_LABEL', 'loopback'),
                    help='label for the results, e.g. wan40 after `sudo scripts/netem_lo.py setup wan40`')
    ap.add_argument('--hosts', default=os.environ.get('SPRUCE_HOSTS', ''),
                    help='comma-separated machines, party i on host i mod len (default: all on this machine)')
    ap.add_argument('--outdir', default=str(ROOT / 'results' / 'unbalanced'))
    a = ap.parse_args()

    N, big, small = a.parties, 2 ** a.large, 2 ** a.small
    runs = [('SPRUCE 64-bit', ['spruce', '--bits', 64, '--worker-inputs', small]),
            ('SPRUCE 128-bit', ['spruce', '--bits', 128, '--worker-inputs', small]),
            (f'DZBC25 64-bit (padded to 2^{a.large})', ['dzbc']),
            (f'PULSE 128-bit (padded to 2^{a.large})', ['pulse'])]
    out = pathlib.Path(a.outdir)
    out.mkdir(parents=True, exist_ok=True)
    csv_path = out / 'unbalanced.csv'
    failures = 0
    for _ in range(a.repeat):
        for _, args in runs:
            argv = RUN + [str(x) for x in args] + ['-N', str(N), '-n', str(big), '--out', str(csv_path),
                                                  '--network', a.network] + (['--hosts', a.hosts] if a.hosts else [])
            print('$ ' + ' '.join(argv[1:]), flush=True)
            failures += subprocess.run(argv).returncode != 0

    rows = [r for r in csv.DictReader(open(csv_path)) if r['status'] == 'OK' and r['parties'] == str(N)
            and r['inputs'] == str(big) and r['network'] == a.network] if csv_path.exists() else []

    def online(args):
        proto, bits = args[0], str(args[2]) if args[0] == 'spruce' else {'dzbc': '64', 'pulse': '128'}[args[0]]
        v = [float(r['online_s']) for r in rows if r['protocol'] == proto and r['bits'] == bits
             and r['worker_inputs'] == (str(small) if proto == 'spruce' else '')]
        return f'{statistics.median(v):.3f}' if v else '–'

    report = ['# Unbalanced inputs', '',
              f'N={N}, party 0 holds 2^{a.large} elements and the others 2^{a.small}; network `{a.network}`. '
              'Online time in seconds (median).', '',
              '| protocol | online s |', '|---|---|'] + [f'| {name} | {online(args)} |' for name, args in runs]
    (out / 'report.md').write_text('\n'.join(report) + '\n')
    print('\n' + '\n'.join(report))
    return 1 if failures else 0


if __name__ == '__main__':
    sys.exit(main())
