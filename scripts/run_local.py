#!/usr/bin/env python3
"""Run one SPRUCE / DZBC25 / PULSE benchmark point and append one row to a CSV file.

Every party is a separate process. By default all parties run on this machine
and talk over TCP on 127.0.0.1 (scripts/netem_lo.py shapes the loopback like
a LAN or WAN link). The output of each run is checked for correctness.

Examples:
  scripts/run_local.py spruce --parties 3 --inputs 4096 --bits 64            # online only
  scripts/run_local.py spruce --parties 3 --inputs 4096 --bits 64 --prep real
  scripts/run_local.py dzbc   --parties 3 --inputs 4096
  scripts/run_local.py pulse  --parties 3 --inputs 4096

Binaries are taken from bin/ (built by scripts/build_all.sh).

Multiple machines (--hosts H0,H1,...): party i runs on H[i mod len(H)], started
over key-based ssh; H0 should be this machine. Every host needs bin/ at the same
absolute path (scripts/cluster.py deploy). The work directory is copied to each
host and removed afterwards, and each party's output is streamed back to the
local logs. TCP ports --port (default 17000) to --port + 2500 + 101*N must be
open between the machines.
  scripts/run_local.py spruce -N 6 -n 16384 --hosts host1,host2,host3,host4,host5,host6

Metrics:
  SPRUCE  online_s   = party 0 'elapsed' (online phase only, after inputs are loaded)
          online_comm_mib = party 0 sent+received; in the star topology every byte
                       passes through party 0, so this is the total traffic.
          offline_s  = spruce_prep max over parties (real preprocessing only)
          offline_comm_mib = sum of bytes sent by all parties during preprocessing
          offline_p0_comm_mib = party 0 sent+received during preprocessing
  DZBC25  online_s   = 'P1 online-only time' (timer starts after a ready barrier)
          online_p0_comm_mib = leader sent+received (DZBC's own metric)
          online_comm_mib = leader x r(N), the measured ratio of total to leader traffic;
                       DZBC prints only the leader's counters
          offline_s  = '-preGen' time; offline_p0_comm_mib = leader preGen traffic
  PULSE   online_s   = 'P0: online-only time'
          online_comm_mib = sum over parties of bytes sent
          offline_s  = P0 timer point 'hash' (local key generation/encryption/hashing)
"""
import argparse, csv, datetime, math, os, pathlib, platform, re, shlex, shutil, signal, socket, subprocess, sys, \
    tempfile, time

ROOT = pathlib.Path(__file__).resolve().parent.parent
BIN = ROOT / 'bin'
DZBC_TOTAL_RATIO = {3: 1.43, 4: 1.80, 6: 2.46, 8: 3.06, 12: 4.22, 18: 5.88, 24: 7.52}  # total / leader traffic
FIELDS = ['timestamp', 'protocol', 'bits', 'parties', 'inputs', 'worker_inputs', 'threads', 'bits_per_layer',
          'fpr', 'prep', 'network', 'offline_s', 'offline_comm_mib', 'offline_p0_comm_mib', 'online_s',
          'online_comm_mib', 'online_p0_comm_mib', 'e2e_s', 'triples', 'layout', 'correct', 'status', 'note',
          'host', 'cpus', 'workdir']


def log(msg):
    print(f'[run_local {datetime.datetime.now():%H:%M:%S}] {msg}', file=sys.stderr, flush=True)


def need(path):
    if not path.exists():
        sys.exit(f'missing {path}; run scripts/build_all.sh first')
    return str(path)


# One shared ssh connection per host (ControlMaster) instead of a login per call.
SSH = ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=accept-new', '-o', 'ControlMaster=auto', '-o', 'ControlPersist=600',
       '-o', f'ControlPath={tempfile.gettempdir()}/run_local-ssh-%C']


def on_hosts(fn, hosts):
    """Run fn(host) for every host in parallel; returns the results in order."""
    import concurrent.futures as cf
    with cf.ThreadPoolExecutor(max_workers=max(1, len(hosts))) as ex:
        return list(ex.map(fn, hosts))


class Cluster:
    """Where each party runs. Without --hosts every party is local on 127.0.0.1."""

    def __init__(self, hosts, n_parties):
        self.hosts = hosts or []
        local_ips = {'127.0.0.1'}
        try:
            local_ips |= set(subprocess.check_output(['hostname', '-I'], text=True).split())
        except (OSError, subprocess.CalledProcessError):
            pass
        self.ssh, self.ip = [], []          # per party: ssh target (None = local) and address
        for i in range(n_parties):
            if not self.hosts:
                self.ssh.append(None); self.ip.append('127.0.0.1'); continue
            h = self.hosts[i % len(self.hosts)]
            ip = socket.gethostbyname(h)
            local = ip in local_ips or h in (platform.node(), platform.node().split('.')[0], 'localhost')
            self.ssh.append(None if local else h)
            self.ip.append(ip)
        self.remote = sorted({h for h in self.ssh if h})
        # parties sharing a host: slot index on that host and parties per host
        self.slot = [i // len(self.hosts) if self.hosts else i for i in range(n_parties)]
        self.per_host = math.ceil(n_parties / len(self.hosts)) if self.hosts else n_parties

    def push(self, wd):
        """Copy the work directory to every remote host (same absolute path)."""
        rsh = ' '.join(map(shlex.quote, SSH))
        rc = on_hosts(lambda h: subprocess.run(['rsync', '-a', '-e', rsh, '--rsync-path', f'mkdir -p {shlex.quote(str(wd))} && rsync',
                                                     f'{wd}/', f'{h}:{wd}/']).returncode,
                      self.remote)
        if any(rc):
            sys.exit(f'copying {wd} to {self.remote} failed: {rc}')

    def cleanup(self, wd):
        on_hosts(lambda h: subprocess.run(SSH + [h, f'rm -rf {shlex.quote(str(wd))}'], stdout=subprocess.DEVNULL,
                                          stderr=subprocess.DEVNULL), self.remote)

    def check_binaries(self, paths):
        q = ' && '.join(f'test -x {shlex.quote(str(p))}' for p in paths)
        for h, rc in zip(self.remote, on_hosts(lambda h: subprocess.run(SSH + [h, q]).returncode, self.remote)):
            if rc != 0:
                sys.exit(f'{h}: missing {", ".join(map(str, paths))}; copy bin/ there first '
                         f'(rsync -a {BIN}/ {h}:{BIN}/)')


def cpu_sets(cl, threads, pin):
    """Each party is pinned to its own block of `threads` CPUs on its host, when the blocks fit."""
    ncpu = os.cpu_count() or 1
    n = len(cl.ssh)
    if not pin or not shutil.which('taskset') or cl.per_host * threads > ncpu or (cl.hosts and cl.per_host == 1):
        return [None] * n
    return [f'{cl.slot[i] * threads}-{(cl.slot[i] + 1) * threads - 1}' for i in range(n)]


# On a remote host a watcher kills the party when the ssh channel closes, so an
# interrupted run leaves nothing behind. The watcher reads the channel through
# fd 3 because bash gives background jobs /dev/null as stdin.
REMOTE_WRAPPER = ('cd {wd} && exec 3<&0 && {{ env {env} {argv} </dev/null 3<&- & }}; p=$!; '
                  '( cat <&3 >/dev/null; kill -9 $p ) >/dev/null 2>&1 & w=$!; exec 3<&-; '
                  'wait $p; rc=$?; pkill -P $w 2>/dev/null; kill $w 2>/dev/null; exit $rc')


def run_parties(cmds, cwd, logs, env_extra, cpus, timeout, cl=None):
    """Start one process per party (party 0 first), wait for all; returns list of return codes."""
    procs = [None] * len(cmds)
    try:
        for i, argv in enumerate(cmds):
            if cpus[i]:
                argv = ['taskset', '-c', cpus[i]] + argv
            argv = [str(a) for a in argv]
            host = cl.ssh[i] if cl else None
            with open(logs[i], 'w') as f:
                if host is None:
                    env = dict(os.environ, **{k: str(v) for k, v in env_extra.items()})
                    procs[i] = subprocess.Popen(argv, cwd=cwd, stdout=f, stderr=subprocess.STDOUT,
                                                env=env, start_new_session=True)
                else:
                    remote = REMOTE_WRAPPER.format(
                        wd=shlex.quote(str(cwd)), argv=' '.join(map(shlex.quote, argv)),
                        env=' '.join(f'{k}={shlex.quote(str(v))}' for k, v in env_extra.items()))
                    procs[i] = subprocess.Popen(SSH + [host, remote], stdin=subprocess.PIPE,
                                                stdout=f, stderr=subprocess.STDOUT, start_new_session=True)
            if i == 0:
                time.sleep(0.2 if host is None and not (cl and cl.remote) else 1.0)  # let the coordinator bind first
        deadline = time.time() + timeout
        for p in procs:
            p.wait(timeout=max(1, deadline - time.time()))
        return [p.returncode for p in procs]
    except subprocess.TimeoutExpired:
        log(f'timeout after {timeout} s')
        return None
    finally:
        for p in procs:
            if p is not None and p.poll() is None:
                try:
                    os.killpg(p.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                p.wait()


def grab(pattern, text, cast=float):
    m = re.findall(pattern, text, re.M)
    return cast(m[-1]) if m else None


def fail(row, logs, why):
    row.update(status='FAIL', note=why)
    for lp in logs[:3]:
        try:
            tail = pathlib.Path(lp).read_text(errors='replace').splitlines()[-15:]
            log(f'--- tail of {lp}\n' + '\n'.join(tail))
        except OSError:
            pass
    return row


def run_spruce(a, wd, row):
    server, prep = need(BIN / 'spruce_server'), None
    subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-sha256', '-days', '1', '-nodes',
                    '-keyout', wd / 'server.key', '-out', wd / 'server.crt', '-subj', '/CN=bench'],
                   check=True, capture_output=True)
    port, cl = a.port, a.cluster
    params = [f'parties={a.parties}', f'inputs_per_party={a.inputs}', f'input_len={a.bits}',
              f'threads_per_party={a.threads}', 'connections_per_party=4', f'bits_per_layer={a.bits_per_layer}',
              f'filter_fp_rate={a.fpr}', f'exact_prefix_bits={a.exact_prefix_bits}',
              f'address_0={cl.ip[0]}:{port}', f'listen_address_0={cl.ip[0]}:{port}']
    if a.worker_inputs:
        params.append(f'worker_inputs={a.worker_inputs}')
    pf = wd / 'params.txt'
    pf.write_text('\n'.join(params) + '\n')
    nb = int(subprocess.check_output([server, 'count', str(pf)], text=True).strip())
    row['triples'] = nb
    cpus = cpu_sets(cl, a.threads, a.pin)
    cl.check_binaries([server] + ([BIN / 'spruce_prep'] if a.prep == 'real' else []))
    prep_files = [None] * a.parties
    if a.prep == 'real':
        prep = need(BIN / 'spruce_prep')
        out = wd / 'prep'
        out.mkdir()
        cl.push(wd)
        hosts = ','.join(cl.ip)
        cmds = [[prep, '-n', a.parties, '-p', i, '-triples', nb, '-hosts', hosts, '-bind', cl.ip[i],
                 '-port', a.port + 1, '-ot', 'softspoken', '-ss-k', 5, '-ot-threads', 1, '-out', out]
                for i in range(a.parties)]
        logs = [wd / f'prep-p{i}.log' for i in range(a.parties)]
        log(f'SPRUCE preprocessing: {nb} triples among {a.parties} parties')
        rc = run_parties(cmds, wd, logs, {}, cpus, a.timeout, cl)
        if rc is None or any(rc):
            return fail(row, logs, f'preprocessing failed rc={rc}')
        t = logs[0].read_text()
        row['offline_s'] = round(grab(r'prep_ms_max=([0-9.]+)', t) / 1000, 4)
        row['offline_comm_mib'] = grab(r'total_comm_mib=([0-9.]+)', t)
        p0 = re.search(r'^party 0: [0-9.]+ ms, sent ([0-9.]+) MiB, recv ([0-9.]+) MiB', t, re.M)
        row['offline_p0_comm_mib'] = round(float(p0[1]) + float(p0[2]), 2) if p0 else ''
        prep_files = [out / f'spruce_prep_N{a.parties}_P{i}.bin' for i in range(a.parties)]
    cmds = [[server, i, pf] + ([prep_files[i]] if prep_files[i] else []) for i in range(a.parties)]
    logs = [wd / f'online-p{i}.log' for i in range(a.parties)]
    log(f'SPRUCE online ({a.prep} preprocessing)')
    if a.prep != 'real':
        cl.push(wd)
    rc = run_parties(cmds, wd, logs, dict(GOMAXPROCS=a.threads, SPRUCE_INPUT_SEED=a.seed), cpus, a.timeout, cl)
    if a.prep == 'real' and not a.keep:
        shutil.rmtree(wd / 'prep', ignore_errors=True)
    if rc is None or any(rc):
        return fail(row, logs, f'online failed rc={rc}')
    t = logs[0].read_text()
    expect = a.inputs + (a.parties - 1) * (a.worker_inputs or a.inputs)
    mode_ok = ('REAL_PREPROCESSING' in t) == (a.prep == 'real')
    row['correct'] = bool(re.search(rf'^PASS: union has {expect} elements', t, re.M)) and mode_ok
    row['online_s'] = grab(r'^elapsed: ([0-9]+) ms', t) / 1000
    row['online_comm_mib'] = grab(r'^total communication: ([0-9.]+) MiB', t)
    row['online_p0_comm_mib'] = row['online_comm_mib']
    lay = re.search(r'^LAYOUT (.*)$', t, re.M)
    row['layout'] = lay[1] if lay else ''
    if row['offline_s'] != '':
        row['e2e_s'] = round(row['offline_s'] + row['online_s'], 4)
    row['status'] = 'OK' if row['correct'] else 'WRONG_OUTPUT'
    return row


def run_dzbc(a, wd, row):
    dz = need(BIN / 'dzbc')
    e = int(math.log2(a.inputs))
    if 2 ** e != a.inputs:
        sys.exit('DZBC needs a power-of-two input size')
    (wd / 'sc').mkdir()
    (wd / 'offline').mkdir()
    subprocess.run([dz, '-genSC', '-k', str(a.parties), '-n', str(a.inputs), '-nn', str(e)], cwd=wd, check=True,
                   stdout=open(wd / 'gensc.log', 'w'), stderr=subprocess.STDOUT)
    cl = a.cluster
    cl.check_binaries([dz])
    cl.push(wd)
    cpus = cpu_sets(cl, a.threads, a.pin)
    hosts = ','.join(cl.ip)
    base = lambda mode, i, port: [dz, mode, '-k', a.parties, '-n', a.inputs, '-nn', e, '-nt', a.threads, '-r', i,
                                  '-hosts', hosts, '-bind', cl.ip[i], '-port', port]
    env = dict(OMP_NUM_THREADS=a.threads)
    logs = [wd / f'pregen-p{i}.log' for i in range(a.parties)]
    log('DZBC25 offline (-preGen)')
    rc = run_parties([base('-preGen', i, a.port) for i in range(a.parties)], wd, logs, env, cpus, a.timeout, cl)
    if rc is None or any(rc):
        return fail(row, logs, f'preGen failed rc={rc}')
    t = logs[0].read_text()
    row['offline_s'] = grab(r'P1 offline preGen time cost = ([0-9.]+) s', t)
    row['offline_p0_comm_mib'] = grab(r'P1 offline preGen communication cost = ([0-9.]+) MB', t)
    logs = [wd / f'psu-p{i}.log' for i in range(a.parties)]
    log('DZBC25 online (-psu)')
    rc = run_parties([base('-psu', i, a.port + 2500) for i in range(a.parties)], wd, logs, env, cpus, a.timeout, cl)
    if rc is None or any(rc):
        return fail(row, logs, f'psu failed rc={rc}')
    t = logs[0].read_text()
    row['correct'] = grab(r'Success!\s+union size: (\d+)', t, int) == a.inputs + a.parties - 1
    row['online_s'] = grab(r'P1 online-only time = ([0-9.]+) ms', t) / 1000
    leader = grab(r'P1 communication cost = ([0-9.]+) MB', t)
    row['online_p0_comm_mib'] = leader
    r = DZBC_TOTAL_RATIO.get(a.parties)
    row['online_comm_mib'] = round(leader * r, 2) if r else ''
    row['note'] = 'online_comm_mib = leader x r(N)' if r else 'no r(N) for this N; see online_p0_comm_mib'
    row['e2e_s'] = round(row['offline_s'] + row['online_s'], 4)
    row['status'] = 'OK' if row['correct'] else 'WRONG_OUTPUT'
    if not a.keep:
        shutil.rmtree(wd / 'offline', ignore_errors=True)
        shutil.rmtree(wd / 'sc', ignore_errors=True)
    return row


def run_pulse(a, wd, row):
    pb = need(BIN / 'pulse')
    cl = a.cluster
    cl.check_binaries([pb])
    cl.push(wd)
    cpus = cpu_sets(cl, a.threads, a.pin)
    hosts = ','.join(cl.ip)
    cmds = [[pb, '--party-id', i, '--num-parties', a.parties, '--num-elements', a.inputs, '--threads', a.threads,
             '--hosts', hosts, '--listen-host', cl.ip[i], '--base-port', a.port] for i in range(a.parties)]
    logs = [wd / f'pulse-p{i}.log' for i in range(a.parties)]
    log('PULSE (offline + online in one process)')
    rc = run_parties(cmds, wd, logs, dict(OMP_NUM_THREADS=a.threads), cpus, a.timeout, cl)
    if rc is None or any(rc):
        return fail(row, logs, f'PULSE failed rc={rc}')
    t = logs[0].read_text()
    row['online_s'] = grab(r'^P0: online-only time = ([0-9.]+) ms', t) / 1000
    hash_ms = grab(r'^hash\s+([0-9.]+)', t)
    if hash_ms is None:
        tp = {m[1].strip(): float(m[2]) for m in re.finditer(r'^(\S[^\n]*?)\s{2,}([0-9.]+)\s+([0-9.]+)', t, re.M)}
        hash_ms = tp.get('hash')
    row['offline_s'] = round(hash_ms / 1000, 4) if hash_ms is not None else ''
    row['offline_comm_mib'] = 0
    sent = [grab(r'communication sent bytes = (\d+)', lp.read_text(), int) for lp in logs]
    row['online_comm_mib'] = round(sum(sent) / 2 ** 20, 2) if all(s is not None for s in sent) else ''
    row['online_p0_comm_mib'] = grab(r'^P0: communication cost = ([0-9.]+)', t)
    if row['offline_s'] != '':
        row['e2e_s'] = round(row['offline_s'] + row['online_s'], 4)
    row['correct'] = 'NA'  # PULSE neither outputs nor checks the union
    row['status'] = 'OK'
    return row


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('protocol', choices=['spruce', 'dzbc', 'pulse'])
    ap.add_argument('--parties', '-N', type=int, required=True)
    ap.add_argument('--inputs', '-n', type=int, required=True, help='elements per party (n)')
    ap.add_argument('--bits', type=int, default=None,
                    help='SPRUCE input bit length kappa (default 64 vs DZBC, 128 vs PULSE; DZBC is fixed at 64, PULSE at 128)')
    ap.add_argument('--threads', type=int, default=None, help='threads per party (default min(8, cpus/N))')
    ap.add_argument('--prep', choices=['fake', 'real'], default='fake',
                    help="SPRUCE: 'fake' = online phase only, with benchmark triples; "
                         "'real' = run OT-based preprocessing first (end to end)")
    ap.add_argument('--bits-per-layer', type=int, default=4, help='SPRUCE prefix extension f (default 4)')
    ap.add_argument('--fpr', type=float, default=0.02, help='SPRUCE Bloom-filter false-positive rate (default 0.02)')
    ap.add_argument('--exact-prefix-bits', default='auto', help="SPRUCE first-layer bitmap: auto (default) or 0")
    ap.add_argument('--worker-inputs', type=int, default=0,
                    help='SPRUCE: parties 1..N-1 hold this many elements (unbalanced inputs)')
    ap.add_argument('--seed', type=int, default=1, help='SPRUCE_INPUT_SEED for SPRUCE test inputs')
    ap.add_argument('--port', type=int, default=None,
                    help='base TCP port (default: 17000 with --hosts, else chosen per run in 20000-29999)')
    ap.add_argument('--hosts', type=lambda t: [h for h in t.split(',') if h],
                    default=[h for h in os.environ.get('SPRUCE_HOSTS', '').split(',') if h],
                    help='comma-separated machines; party i runs on host i mod len (default: all on this host; '
                         'env SPRUCE_HOSTS)')
    ap.add_argument('--no-pin', dest='pin', action='store_false', help='do not pin parties to disjoint CPU sets')
    ap.add_argument('--network', default=os.environ.get('NETWORK_LABEL', 'loopback'),
                    help='label stored in the CSV (does not change the network; see scripts/netem_lo.py)')
    ap.add_argument('--timeout', type=int, default=1800, help='per-phase timeout in seconds')
    ap.add_argument('--out', default=str(ROOT / 'results' / 'runs.csv'), help='CSV file to append to')
    ap.add_argument('--keep', action='store_true', help='keep the work directory (logs, preprocessing files)')
    a = ap.parse_args()
    # On SIGTERM, stop all parties and clean up the remote work directories.
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))

    if a.bits is None:
        a.bits = {'dzbc': 64, 'pulse': 128}.get(a.protocol, 128)
    if a.protocol == 'dzbc' and a.bits != 64:
        sys.exit('DZBC25 implementation is fixed at 64-bit elements')
    if a.protocol == 'pulse' and a.bits != 128:
        sys.exit('PULSE implementation is fixed at 128-bit elements')
    if a.worker_inputs and a.protocol != 'spruce':
        sys.exit('--worker-inputs is SPRUCE only; DZBC25 and PULSE pad every party to --inputs')
    a.cluster = Cluster(a.hosts, a.parties)
    if a.threads is None:
        a.threads = max(1, min(8, (os.cpu_count() or 1) // a.cluster.per_host))
    if a.port is None:   # stays below the ephemeral port range (32768+)
        a.port = 17000 if a.hosts else 20000 + (os.getpid() % 16) * 500
    if a.port + 2500 + 100 * a.parties + a.parties > 32767:
        sys.exit('--port too high')

    row = {k: '' for k in FIELDS}
    row.update(timestamp=datetime.datetime.now().isoformat(timespec='seconds'), protocol=a.protocol, bits=a.bits,
               parties=a.parties, inputs=a.inputs, worker_inputs=a.worker_inputs or '', threads=a.threads,
               bits_per_layer=a.bits_per_layer if a.protocol == 'spruce' else '',
               fpr=a.fpr if a.protocol == 'spruce' else '',
               prep=a.prep if a.protocol == 'spruce' else 'native', network=a.network,
               host=','.join(a.hosts[:a.parties]) if a.hosts else platform.node(), cpus=os.cpu_count())
    wd = pathlib.Path(tempfile.mkdtemp(prefix=f'{a.protocol}-N{a.parties}-n{a.inputs}-', dir=os.environ.get('TMPDIR')))
    row['workdir'] = str(wd) if a.keep else ''
    log(f'{a.protocol} N={a.parties} n={a.inputs} bits={a.bits} threads={a.threads} workdir={wd}')
    try:
        row = {'spruce': run_spruce, 'dzbc': run_dzbc, 'pulse': run_pulse}[a.protocol](a, wd, row)
    finally:
        a.cluster.cleanup(wd)
        if not a.keep and row.get('status') == 'OK':
            shutil.rmtree(wd, ignore_errors=True)
        elif row.get('status') != 'OK':
            row['workdir'] = str(wd)
    out = pathlib.Path(a.out)
    out.parent.mkdir(parents=True, exist_ok=True)
    new = not out.exists() or out.stat().st_size == 0
    with open(out, 'a', newline='') as f:
        w = csv.DictWriter(f, fieldnames=FIELDS)
        if new:
            w.writeheader()
        w.writerow(row)
    print('RESULT ' + ' '.join(f'{k}={row[k]}' for k in FIELDS if row[k] != '' and k not in ('timestamp', 'host')))
    return 0 if row['status'] == 'OK' else 1


if __name__ == '__main__':
    sys.exit(main())
