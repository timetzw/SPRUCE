# SPRUCE: Scalable Multiparty Private Set Union in Constant Rounds

This repository contains the SPRUCE multi-party private set union implementation and two comparison implementations. Each implementation has an independent experiment script with the same party and input-size grid.

| Directory | Implementation | Primary command | Additional setup |
| --- | --- | --- | --- |
| `SPRUCE/` | SPRUCE | `./run_experiments.sh` | Go and OpenSSL |
| `PULSE_modified/` | PULSE | `./run_experiments.sh` | Vole-PSI and EC-ElGamal, built automatically when absent |
| `DZBC_modified/` | DZBC/SK-MPSU | `./run_experiments.sh` | Vole-PSI, built automatically when absent |

Protocol-specific requirements, topology details, port settings, and metric definitions are documented in each directory's README.

## Experiment matrix

The script run the following nine points:

- Parties: `N = {3, 4, 6}`
- Inputs per party: `{4096, 16384, 65536}`, corresponding to `{2^12, 2^14, 2^16}`

With no point arguments, a script runs the complete matrix in party-count order and then input-size order. Supplying `N INPUTS` runs one point.

## System requirements

The artifact targets Linux on amd64. SPRUCE requires Go 1.25.7 or newer and OpenSSL. PULSE and DZBC require CMake 3.15 or newer, a C++17 compiler, Git, Python 3, OpenSSL development headers, and OpenMP.

On Ubuntu, the native packages can be installed with:

```bash
sudo apt-get update
sudo apt-get install build-essential gcc g++ git make cmake python3 libssl-dev libomp-dev libtool openssl
```

Install an appropriate Go release separately if the system package does not provide Go 1.25.7 or newer. 

Dependencies may be prepared explicitly:

```bash
(cd PULSE_modified && ./build_dependencies.sh)
(cd DZBC_modified && ./build_dependencies.sh)
```

This step is optional because the corresponding test and experiment scripts invoke the local builder when a required dependency is absent. 

## LAN and WAN reproduction

Use `server` mode to run parties on separate machines. Copy the same source tree to every machine and use a comma-separated host list ordered by party ID. For the complete matrix, start party IDs 0 through 5 concurrently; parties not participating in a smaller-`N` point skip it automatically.

For SPRUCE and PULSE, start the command on every machine with its distinct party ID. For example, party 0 runs:

```bash
NETWORK_PROFILE=LAN ./run_experiments.sh server 0 host0,host1,host2,host3,host4,host5
```

For a WAN deployment, use the same command with `NETWORK_PROFILE=WAN`. The variable labels the resulting measurements; it does not modify latency or bandwidth. Run on the actual target network or configure the desired network conditions independently.

DZBC requires an identical share-correlation directory on every machine. Generate it once for the complete matrix and copy the resulting directory unchanged to every machine:

```bash
cd DZBC_modified
./run_experiments.sh prepare-sc ./correlations
```

Then start one DZBC process per machine with its distinct party ID. For example, party 0 runs:

```bash
NETWORK_PROFILE=LAN ./run_experiments.sh server 0 host0,host1,host2,host3,host4,host5 ./correlations
```

Append `N INPUTS` to every server command to run only one point. Ensure the selected TCP port ranges are reachable between machines. See `./run_experiments.sh --help` in the relevant directory for port, bind-address, thread, and build settings.

## Directory documentation

- `SPRUCE/README.md`: SPRUCE topology, accounting boundary, and runtime controls.
- `PULSE_modified/README.md`: PULSE dependency and network details.
- `DZBC_modified/README.md`: DZBC dependency, share-correlation, and network details.

If a command fails before an experiment begins, run its `--help` form and consult the corresponding directory README.
