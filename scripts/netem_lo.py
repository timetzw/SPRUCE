#!/usr/bin/env python3
"""Emulate LAN/WAN links on the loopback interface (needs sudo).

  sudo scripts/netem_lo.py setup lan       # 10 Gbit/s, no added delay
  sudo scripts/netem_lo.py setup wan40     # 1 Gbit/s, 40 ms one way (80 ms RTT)
  sudo scripts/netem_lo.py setup wan100    # 1 Gbit/s, 100 ms one way (200 ms RTT)
  sudo scripts/netem_lo.py setup wan40_10g / wan100_10g   # 10 Gbit/s variants
  sudo scripts/netem_lo.py restore         # undo everything
  scripts/netem_lo.py show
  sudo scripts/netem_lo.py setup wan40 --dev ens4 --dev lo   # multi-machine: shape NIC and lo

--dev (repeatable) shapes further interfaces; scripts/cluster.py uses it to
shape each machine's NIC and lo. The settings: netem
delay and rate with an fq child qdisc, BBR, no slow start after idle, and large
socket buffers. On one machine all parties share the shaped loopback, so its
rate limit applies to their aggregate traffic.

The original qdisc and sysctls are saved to /tmp/spruce-netem-lo-original.json.
"""
import json, os, pathlib, subprocess, sys

PROFILES = {
    'lan': ('10gbit', 0), 'wan40': ('1gbit', 40), 'wan100': ('1gbit', 100),
    'wan40_10g': ('10gbit', 40), 'wan100_10g': ('10gbit', 100),
}
KEYS = ['net.ipv4.tcp_congestion_control', 'net.ipv4.tcp_rmem', 'net.ipv4.tcp_wmem', 'net.core.rmem_max',
        'net.core.wmem_max', 'net.ipv4.tcp_slow_start_after_idle', 'net.ipv4.tcp_no_metrics_save']
# 64 MiB initial and 2 GiB maximum socket buffers
VALS = ['bbr', '4096 67108864 2147483647', '4096 67108864 2147483647', '2147483647', '2147483647', '0', '1']
SAVE = pathlib.Path('/tmp/spruce-netem-lo-original.json')


def sh(*a, check=True):
    return subprocess.run(list(a), text=True, capture_output=True, check=check).stdout.strip()


DEVS = ['lo']


def show():
    for d in DEVS:
        print(d + ':', sh('tc', 'qdisc', 'show', 'dev', d))
    for k in KEYS:
        print(k, '=', sh('sysctl', '-n', k))


def setup(name):
    rate, delay = PROFILES[name]
    if not SAVE.exists():
        SAVE.write_text(json.dumps({k: sh('sysctl', '-n', k) for k in KEYS}))
    sh('modprobe', 'tcp_bbr', check=False)
    for d in DEVS:
        sh('tc', 'qdisc', 'del', 'dev', d, 'root', check=False)
        sh('tc', 'qdisc', 'add', 'dev', d, 'root', 'handle', '1:', 'netem', 'delay', f'{delay}ms', 'rate', rate,
           'limit', '1000000')
        sh('tc', 'qdisc', 'add', 'dev', d, 'parent', '1:1', 'handle', '10:', 'fq', 'limit', '1000000',
           'flow_limit', '300000')
    for k, v in zip(KEYS, VALS):
        sh('sysctl', '-q', '-w', f'{k}={v}')
    print(f'{",".join(DEVS)} shaped as {name}: rate {rate}, one-way delay {delay} ms')
    show()


def restore():
    for d in DEVS:
        sh('tc', 'qdisc', 'del', 'dev', d, 'root', check=False)
    if SAVE.exists():
        for k, v in json.loads(SAVE.read_text()).items():
            sh('sysctl', '-q', '-w', f'{k}={v}')
        SAVE.unlink()
    print('restored (the kernel re-creates the default root qdisc)')
    show()


if __name__ == '__main__':
    while '--dev' in sys.argv:
        i = sys.argv.index('--dev')
        d = sys.argv[i + 1]
        del sys.argv[i:i + 2]
        if d not in DEVS:
            DEVS.append(d)
    if len(sys.argv) < 2 or sys.argv[1] not in ('setup', 'restore', 'show') or \
            (sys.argv[1] == 'setup' and (len(sys.argv) < 3 or sys.argv[2] not in PROFILES)):
        sys.exit(__doc__)
    if sys.argv[1] != 'show' and os.geteuid() != 0:
        sys.exit('run with sudo')
    {'setup': lambda: setup(sys.argv[2]), 'restore': restore, 'show': show}[sys.argv[1]]()
