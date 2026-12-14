# DZBC modified

This directory contains the DZBC/SK-MPSU comparison implementation. Vole-PSI is an external dependency maintained by the upstream DZBC/MPSU project.

## Requirements

- Linux on amd64
- CMake 3.15 or newer
- A C++17 compiler
- Git and Python 3
- Internet access for the initial dependency build

## Dependency build

From this directory, `./build_dependencies.sh` implements the public [MPSU Vole-PSI instructions](https://github.com/real-world-cryptography/MPSU#building-vole-psi): it enables Boost and GMW, disables CPSI and OPPRF, installs Vole-PSI, and copies the generated `config.h`. A clean build downloads and compiles the complete Vole-PSI dependency stack and may take 20–60 minutes on a modest machine.

DZBC and Vole-PSI compatibility is governed by the upstream baseline. Changes in Vole-PSI or its transitive libOTe dependency may require the upstream build instructions or DZBC source to be adjusted. `test.sh` and `run_experiments.sh` invoke the local helper automatically when Vole-PSI is absent.

## Experiment grid

Run every combination of `N = {3, 4, 6}` and `inputs = {2^12, 2^14, 2^16}` on loopback:

```bash
./run_experiments.sh loopback
```

Run a single point with `./run_experiments.sh loopback 3 4096`. Each `RESULT` line reports party 0's online time and communication together with benchmark preprocessing time and communication.

## Supplied LAN or WAN machines

DZBC requires identical share-correlation files on every machine. Generate the complete set once, then copy the resulting directory unchanged to every machine:

```bash
./run_experiments.sh prepare-sc ./correlations
```

After copying the source tree and `correlations` directory, start the script concurrently with distinct party IDs and the same ordered host list:

```bash
NETWORK_PROFILE=LAN ./run_experiments.sh server 0 host0,host1,host2,host3,host4,host5 ./correlations
NETWORK_PROFILE=LAN ./run_experiments.sh server 1 host0,host1,host2,host3,host4,host5 ./correlations
# Start IDs 2 through 5 in the same way.
```

Use `NETWORK_PROFILE=WAN` for WAN measurements. Parties outside the current `N` skip that point. Set `BIND_HOST`, `PRE_BASE_PORT`, `ONLINE_BASE_PORT`, `THREADS`, or `BUILD_JOBS` when needed. The selected pairwise TCP port ranges must be reachable between machines.

The original quick smoke test remains available as `./test.sh`.

## Changes in this copy

- **Online timer** (`mpsu/mpsu.cpp`): every party first connects and loads its
  offline material, then all parties exchange one byte with every peer, and
  only then the online timer starts; it stops at the timer point `end`.
- **Dependency build** (`build_dependencies.sh`, `compat/`, `CMakeLists.txt`):
  the pinned Vole-PSI chain no longer builds as published (a moved coproto
  repository, an unpinned macoro, a removed Boost mirror, and GCC 13 header
  changes). The script fetches the same pinned revisions from their current
  locations; no dependency source is changed.

## License

MIT, see `LICENSE` (upstream: <https://github.com/real-world-cryptography/MPSU>).
