# SPRUCE: Scalable Multiparty Private Set Union in Constant Rounds

This repository contains the implementation of SPRUCE and of the two protocols
it is compared against, DZBC25 and PULSE.

| Directory | Contents |
|---|---|
| `SPRUCE/` | SPRUCE online protocol (Go) |
| `preprocessing/` | SPRUCE's OT-based Beaver-triple generation (C++, libOTe) |
| `DZBC_modified/` | DZBC25 / SK-MPSU baseline (C++, Vole-PSI) |
| `PULSE_modified/` | PULSE baseline (C++, Vole-PSI, EC-ElGamal) |
| `scripts/` | build, run and network-emulation scripts |

### Environment

This code and the following instructions are tested on Ubuntu 24.04 with
g++ 13.3, CMake 3.28 and Go 1.25.7, on Google Cloud `c2d-standard-16` VMs
(AMD EPYC 7B13).

### Requirements

- Linux on x86-64 with at least 8 cores and 16 GB of RAM
- [Go](https://go.dev/) 1.25.7 or newer
- a C++20 compiler, CMake 3.15 or newer, Git, Python 3, curl, rsync
- [OpenSSL](https://www.openssl.org/) and [OpenMP](https://www.openmp.org/)

On Ubuntu, all of them can be installed with

```bash
scripts/install_deps_ubuntu.sh
```

### Compilation

```bash
scripts/build_all.sh
```

This builds the pinned dependencies (Vole-PSI, libOTe, EC-ElGamal) and the
four programs into `bin/`: `spruce_server` (SPRUCE online), `spruce_prep`
(SPRUCE preprocessing), `dzbc` and `pulse`. The C++ programs are compiled for
the CPU of the build machine. A quick check:

```bash
scripts/run_local.py spruce -N 3 -n 4096 --bits 64
```

### Running the code

All commands below run the N parties as separate processes, on this machine
or, with `scripts/cluster.py`, on several machines. Results are written to
`results/` together with a `report.md` that summarizes them.

#### Network setup

```bash
# on one machine: emulate the network on the loopback interface
sudo scripts/netem_lo.py setup lan       # 10 Gbit/s
sudo scripts/netem_lo.py setup wan40     # 1 Gbit/s, 80 ms RTT
sudo scripts/netem_lo.py setup wan100    # 1 Gbit/s, 200 ms RTT
sudo scripts/netem_lo.py restore         # turn off
```

#### Small-scale run without preprocessing

SPRUCE's online phase for N ∈ {3, 4, 6} parties and set sizes
n ∈ {2^12, 2^14, 2^16}, against PULSE (128-bit elements) and DZBC25 (64-bit
elements):

```bash
scripts/reproduce_small.py online
scripts/reproduce_small.py online --network wan40 --outdir results/wan40   # after `netem_lo.py setup wan40`
```

A single point, e.g. 6 parties with $2^{14}$ elements each:

```bash
scripts/run_local.py spruce -N 6 -n 16384 --bits 128
scripts/run_local.py pulse  -N 6 -n 16384
scripts/run_local.py dzbc   -N 6 -n 16384
```

#### Small-scale run with preprocessing

SPRUCE end to end: OT-based triple generation among all parties, followed by
the online phase on the generated triples, on the same grid:

```bash
scripts/reproduce_small.py e2e
scripts/run_local.py spruce -N 6 -n 16384 --bits 128 --prep real    # a single point
```

`scripts/reproduce_small.py` without arguments runs both small-scale runs.
Points that would not fit in memory are skipped (PULSE with 6 parties and
2^16 elements needs about 40 GB on one machine)


#### Multiple machines and full-scale runs

List the machines in `cluster_hosts.txt`, starting with the machine that runs
the commands (party i runs on line i mod the number of lines). The first
machine needs key-based ssh access to the others, and TCP ports 17000–22000
must be open between them.

```bash
cp cluster_hosts.example cluster_hosts.txt     # then edit
scripts/cluster.py check                       # ssh access, CPUs, memory, ports
scripts/cluster.py deploy                      # copy bin/ and scripts/ to every machine
scripts/cluster.py net setup lan               # network emulation on every machine (needs sudo)
scripts/cluster.py run                         # the small-scale runs
scripts/cluster.py run --parties 8,12,18,24 --outdir results/large-N
scripts/cluster.py unbalanced                  # the unbalanced-input run
scripts/cluster.py point spruce -N 6 -n 65536 --bits 128 --prep real
scripts/cluster.py net restore
```

The full-scale grid is N ∈ {3, 4, 6, 8, 12, 18, 24},
n ∈ {2^12, 2^14, 2^16}, six machines, and the network profiles `lan`,
`wan40`, `wan100`, `wan40_10g` and `wan100_10g`. See `--help` of each script
for further options.

### Benchmark Run

We ran this code on six Google Cloud `c2d-standard-16` VMs (16 vCPUs, AMD EPYC
7B13, 64 GB of RAM), one party per VM. Here is SPRUCE's online runtime in
seconds and its total communication on the small-scale grid. The full results,
including the end-to-end runtime with preprocessing, are in the paper.

**64-bit elements**

| | Set size | $N=3$ | $N=4$ | $N=6$ |
|---|---|---|---|---|
| **LAN** | $2^{12}$ | 0.03 | 0.04 | 0.06 |
|  | $2^{14}$ | 0.12 | 0.15 | 0.26 |
|  | $2^{16}$ | 0.42 | 0.57 | 0.96 |
| | | | | |
| **WAN-40** | $2^{12}$ | 1.01 | 1.19 | 1.34 |
|  | $2^{14}$ | 1.54 | 1.78 | 2.17 |
|  | $2^{16}$ | 2.45 | 3.04 | 4.99 |
| | | | | |
| **WAN-100** | $2^{12}$ | 2.45 | 2.75 | 3.18 |
|  | $2^{14}$ | 3.58 | 4.06 | 4.68 |
|  | $2^{16}$ | 5.27 | 5.88 | 7.47 |
| | | | | |
| **Communication (MiB)** | $2^{12}$ | 8.56 | 16.95 | 41.93 |
|  | $2^{14}$ | 33.15 | 66.08 | 164.83 |
|  | $2^{16}$ | 127.88 | 252.93 | 624.71 |

**128-bit elements**

| | Set size | $N=3$ | $N=4$ | $N=6$ |
|---|---|---|---|---|
| **LAN** | $2^{12}$ | 0.06 | 0.08 | 0.14 |
|  | $2^{14}$ | 0.22 | 0.32 | 0.49 |
|  | $2^{16}$ | 0.89 | 1.24 | 2.12 |
| | | | | |
| **WAN-40** | $2^{12}$ | 1.31 | 1.49 | 1.75 |
|  | $2^{14}$ | 2.05 | 2.36 | 3.38 |
|  | $2^{16}$ | 3.69 | 5.31 | 9.18 |
| | | | | |
| **WAN-100** | $2^{12}$ | 3.15 | 3.53 | 4.03 |
|  | $2^{14}$ | 4.73 | 5.23 | 6.04 |
|  | $2^{16}$ | 6.63 | 7.91 | 12.08 |
| | | | | |
| **Communication (MiB)** | $2^{12}$ | 17.99 | 35.81 | 89.01 |
|  | $2^{14}$ | 70.82 | 141.56 | 353.30 |
|  | $2^{16}$ | 278.79 | 554.77 | 1379.06 |

### License

SPRUCE is released under the MIT license (`LICENSE`). `DZBC_modified/` and
`PULSE_modified/` keep their upstream MIT licenses.
