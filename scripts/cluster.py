#!/usr/bin/env python3
"""Run the benchmarks on several machines.

Setup (once):
  1. Build on the FIRST machine (scripts/install_deps_ubuntu.sh, scripts/build_all.sh).
     All machines should have the same CPU type: the C++ binaries are compiled for
     the build machine's CPU features. `deploy` checks that they start everywhere.
  2. cp cluster_hosts.example cluster_hosts.txt and put the machines' addresses in
     it, first machine first (party i runs on line i mod #lines).
  3. Enable key-based ssh from the first machine to every other machine in the
     list (`ssh -o BatchMode=yes <address> true` must work). TCP ports
     17000-22000 must be open between the machines.

Then, on the first machine:
  scripts/cluster.py check                 # ssh, CPU, memory, reachability of party 0's ports
  scripts/cluster.py deploy                # copy bin/ and scripts/ to the same path everywhere
  scripts/cluster.py net setup lan         # network emulation on every machine (needs sudo)
  scripts/cluster.py run                   # scripts/reproduce_small.py on these machines
  scripts/cluster.py run online --parties 8,12   # with any reproduce_small.py options
  scripts/cluster.py unbalanced            # scripts/unbalanced.py on these machines
  scripts/cluster.py point spruce -N 6 -n 16384 --bits 128   # one point (scripts/run_local.py)
  scripts/cluster.py net restore

Results go to results/cluster/ (unbalanced: results/cluster-unbalanced/) unless
--outdir is given. Network profiles:
lan, wan40, wan100, wan40_10g, wan100_10g (scripts/netem_lo.py); `net setup`
shapes each machine's NIC and lo and labels the results with the profile.
"""
import argparse, concurrent.futures as cf, os, pathlib, shlex, socket, subprocess, sys, tempfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
SSH = ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=accept-new', '-o', 'ConnectTimeout=15', '-o', 'ControlMaster=auto', '-o', 'ControlPersist=600',
       '-o', f'ControlPath={tempfile.gettempdir()}/run_local-ssh-%C']
STATE = ROOT / 'results' / '.cluster_network'
BINARIES = ['spruce_server', 'spruce_prep', 'dzbc', 'pulse']


def read_hosts(path):
    p = pathlib.Path(path)
    if not p.exists():
        sys.exit(f'{p} not found: cp cluster_hosts.example cluster_hosts.txt and edit it')
    hosts = [ln.split('#')[0].strip() for ln in p.read_text().splitlines()]
    hosts = [h for h in hosts if h]
    if len(hosts) < 2:
        sys.exit(f'{p}: list at least two machines, one per line')
    if any(h.startswith('<') or h.endswith('>') for h in hosts):
        sys.exit(f'{p}: replace the <placeholder> lines with the machines\' addresses')
    return hosts


def local_addresses():
    a = {'127.0.0.1', 'localhost', socket.gethostname(), socket.gethostname().split('.')[0]}
    try:
        a |= set(subprocess.check_output(['hostname', '-I'], text=True).split())
    except (OSError, subprocess.CalledProcessError):
        pass
    return a


def is_local(h):
    try:
        return h in local_addresses() or socket.gethostbyname(h) in local_addresses()
    except OSError:
        return False


def run_on(h, cmd, check=False, sudo=False):
    """Run a shell command on host h (locally for this machine); returns (rc, output)."""
    if sudo:
        cmd = 'sudo -n ' + cmd
    argv = ['bash', '-c', cmd] if is_local(h) else SSH + [h, cmd]
    r = subprocess.run(argv, capture_output=True, text=True)
    if check and r.returncode:
        sys.exit(f'{h}: `{cmd}` failed (rc={r.returncode}): {(r.stderr or r.stdout).strip()[-500:]}')
    return r.returncode, (r.stdout + r.stderr).strip()


def each(hosts, fn):
    with cf.ThreadPoolExecutor(max_workers=len(hosts)) as ex:
        return list(ex.map(fn, hosts))


def table(rows):
    w = [max(len(str(r[i])) for r in rows) for i in range(len(rows[0]))]
    for r in rows:
        print('  '.join(str(c).ljust(w[i]) for i, c in enumerate(r)))


def cmd_check(hosts, a):
    if not is_local(hosts[0]):
        print(f'WARNING: the first host ({hosts[0]}) is not this machine; party 0 should run where you start '
              'the scripts.')
    probe = ("echo $(nproc) $(free -g | awk '/Mem:/{print $2}') "
             "$(lscpu | sed -n 's/^Model name: *//p' | tr ' ' '_')")
    res = each(hosts, lambda h: run_on(h, probe))
    rows, ok = [('host', 'ssh', 'cpus', 'mem_GiB', 'cpu model')], True
    for h, (rc, out) in zip(hosts, res):
        parts = out.split() if rc == 0 else []
        if rc or len(parts) < 3:
            ok = False
            rows.append((h, 'FAILED', '', '', out[-80:]))
        else:
            rows.append((h, 'ok', parts[0], parts[1], parts[2].replace('_', ' ')))
    table(rows)
    models = {r[4] for r in rows[1:] if r[1] == 'ok'}
    if len(models) > 1:
        print('WARNING: different CPU models; build on the oldest CPU type or the binaries may not start '
              '(`deploy` checks this).')
    # the other machines must reach party 0's port
    port = 17000
    srv = socket.socket()
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    addr0 = socket.gethostbyname(hosts[0])
    try:
        srv.bind((addr0, port))
        srv.listen(64)
        reach = each(hosts[1:], lambda h: run_on(h, f"timeout 5 bash -c '</dev/tcp/{addr0}/{port}' && echo open"))
        for h, (rc, out) in zip(hosts[1:], reach):
            state = 'open' if rc == 0 and 'open' in out else 'BLOCKED'
            ok &= state == 'open'
            print(f'{h} -> {addr0}:{port}: {state}')
    except OSError as e:
        print(f'could not listen on {addr0}:{port} here ({e}); is the first host this machine?')
        ok = False
    finally:
        srv.close()
    print('check passed' if ok else 'check FAILED (fix the lines above first)')
    return 0 if ok else 1


def cmd_deploy(hosts, a):
    missing = [b for b in BINARIES if not (ROOT / 'bin' / b).exists()]
    if missing:
        sys.exit(f'bin/ lacks {", ".join(missing)}: run scripts/build_all.sh first')
    rsh = ' '.join(map(shlex.quote, SSH))

    def copy(h):
        if is_local(h):
            return 0, 'local'
        for d in ('bin', 'scripts'):
            r = subprocess.run(['rsync', '-a', '--delete', '-e', rsh, '--rsync-path',
                                f'mkdir -p {shlex.quote(str(ROOT / d))} && rsync', f'{ROOT / d}/', f'{h}:{ROOT / d}/'],
                               capture_output=True, text=True)
            if r.returncode:
                return r.returncode, r.stderr.strip()[-300:]
        return 0, 'copied'
    res = each(hosts, copy)
    # every binary must start (exit code 132 = illegal instruction: built for a newer CPU)
    probe = ' ; '.join(f'{shlex.quote(str(ROOT / "bin" / b))} >/dev/null 2>&1 </dev/null; echo {b}=$?'
                       for b in BINARIES if b != 'spruce_server')
    starts = each(hosts, lambda h: run_on(h, probe))
    ok = True
    for h, (rc, out), (_, st) in zip(hosts, res, starts):
        bad = [x for x in st.split() if x.endswith('=132') or x.endswith('=127') or x.endswith('=126')]
        ok &= rc == 0 and not bad
        print(f'{h}: {out}; ' + ('binaries start' if not bad else 'BINARIES DO NOT START: ' + ' '.join(bad) +
                                 ' (132 = CPU lacks instructions used by the build machine)'))
    print('deploy done' if ok else 'deploy FAILED')
    return 0 if ok else 1


def nic_for(h, peer_ip):
    rc, out = run_on(h, f"ip route get {peer_ip} | sed -n 's/.* dev \\([^ ]*\\).*/\\1/p' | head -1")
    return out.strip() if rc == 0 and out.strip() and out.strip() != 'lo' else None


def cmd_net(hosts, a):
    tool = shlex.quote(str(ROOT / 'scripts' / 'netem_lo.py'))
    ips = [socket.gethostbyname(h) for h in hosts]

    def apply(i):
        h = hosts[i]
        if a.action == 'show':
            return h, run_on(h, f'python3 {tool} show')
        nic = nic_for(h, ips[(i + 1) % len(hosts)])
        devs = f'--dev {shlex.quote(nic)} --dev lo' if nic else '--dev lo'
        arg = f'setup {a.profile}' if a.action == 'setup' else 'restore'
        return h, run_on(h, f'python3 {tool} {arg} {devs}', sudo=True)
    if a.action == 'setup' and not a.profile:
        sys.exit('net setup needs a profile: lan, wan40, wan100, wan40_10g, wan100_10g')
    ok = True
    for h, (rc, out) in each(list(range(len(hosts))), apply):
        ok &= rc == 0
        first = out.splitlines()[0] if out else ''
        print(f'{h}: ' + (first if rc == 0 else f'FAILED rc={rc}: {out[-300:]}'))
    if ok and a.action in ('setup', 'restore'):
        STATE.parent.mkdir(parents=True, exist_ok=True)
        if a.action == 'setup':
            STATE.write_text(a.profile)
        elif STATE.exists():
            STATE.unlink()
    if not ok and a.action != 'show':
        print('Shaping needs passwordless sudo for tc/sysctl/modprobe on every machine (and `sudo -v` here).')
    return 0 if ok else 1


def label(a):
    return a.network or (STATE.read_text().strip() if STATE.exists() else 'cluster')


def cmd_run(hosts, a, rest):
    script, outdir = {'run': ('reproduce_small.py', 'cluster'), 'unbalanced': ('unbalanced.py', 'cluster-unbalanced')}[a.command]
    argv = [sys.executable, str(ROOT / 'scripts' / script)] + rest + ['--hosts', ','.join(hosts)]
    if '--network' not in rest:
        argv += ['--network', label(a)]
    if '--outdir' not in rest:
        argv += ['--outdir', str(ROOT / 'results' / outdir)]
    print('$ ' + ' '.join(argv[1:]), flush=True)
    return subprocess.run(argv).returncode


def cmd_point(hosts, a, rest):
    argv = [sys.executable, str(ROOT / 'scripts' / 'run_local.py')] + rest + ['--hosts', ','.join(hosts)]
    if '--network' not in rest:
        argv += ['--network', label(a)]
    if '--out' not in rest:
        argv += ['--out', str(ROOT / 'results' / 'cluster' / 'points.csv')]
    print('$ ' + ' '.join(argv[1:]), flush=True)
    return subprocess.run(argv).returncode


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('--hosts-file', default=str(ROOT / 'cluster_hosts.txt'))
    ap.add_argument('--network', help='label for the results (default: the profile of the last `net setup`)')
    ap.add_argument('command', choices=['check', 'deploy', 'net', 'run', 'unbalanced', 'point'])
    ap.add_argument('action', nargs='?', help='net: setup | restore | show')
    ap.add_argument('profile', nargs='?', help='net setup: lan | wan40 | wan100 | wan40_10g | wan100_10g')
    if len(sys.argv) > 1 and any(c in sys.argv[1:] for c in ('run', 'unbalanced', 'point')):
        # everything after run/unbalanced/point goes to the script it runs
        i = next(i for i, x in enumerate(sys.argv) if x in ('run', 'unbalanced', 'point'))
        a = ap.parse_args(sys.argv[1:i + 1])
        rest = sys.argv[i + 1:]
    else:
        a, rest = ap.parse_args(), []
    hosts = read_hosts(a.hosts_file)
    if a.command == 'check':
        return cmd_check(hosts, a)
    if a.command == 'deploy':
        return cmd_deploy(hosts, a)
    if a.command == 'net':
        if a.action not in ('setup', 'restore', 'show'):
            sys.exit('usage: cluster.py net setup <profile> | net restore | net show')
        return cmd_net(hosts, a)
    return (cmd_point if a.command == 'point' else cmd_run)(hosts, a, rest)


if __name__ == '__main__':
    sys.exit(main())
