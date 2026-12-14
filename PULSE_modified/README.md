# PULSE modified

This directory contains the PULSE comparison implementation. Its pinned Vole-PSI and EC-ElGamal dependencies can be generated on Linux amd64 with the repository build script.

## Requirements

- Linux on amd64
- CMake 3.15 or newer
- A C++17 compiler
- OpenSSL and OpenMP development packages
- Git and Python 3
- Internet access for the initial dependency build

## Dependency build

From this directory, run `./build_dependencies.sh` to download and build PULSE's pinned Vole-PSI and EC-ElGamal revisions. The Vole-PSI portion follows the public [MPSU instructions](https://github.com/real-world-cryptography/MPSU#building-vole-psi): it enables Boost and GMW, disables CPSI and OPPRF, installs Vole-PSI, and copies the generated `config.h`. The script uses a temporary neutral path, strips debug metadata, scans generated binaries for local identity strings, and installs the results here. `test.sh` and `run_experiments.sh` invoke it automatically when either dependency is absent.

## Experiment grid

Run every combination of `N = {3, 4, 6}` and `inputs = {2^12, 2^14, 2^16}` on loopback:

```bash
./run_experiments.sh loopback
```

Run a single point with `./run_experiments.sh loopback 3 4096`. Each `RESULT` line reports the selected party's online time and sent-plus-received communication in MiB.

## Supplied LAN or WAN machines

Copy the same tree to every machine and run the script concurrently with distinct party IDs. The comma-separated host list must be in party-ID order.

```bash
NETWORK_PROFILE=LAN ./run_experiments.sh server 0 host0,host1,host2,host3,host4,host5
NETWORK_PROFILE=LAN ./run_experiments.sh server 1 host0,host1,host2,host3,host4,host5
# Start IDs 2 through 5 in the same way.
```

Use `NETWORK_PROFILE=WAN` for WAN measurements. Parties outside the current value of `N` skip that point. Set `BIND_HOST`, `BASE_PORT`, `THREADS`, or `BUILD_JOBS` when the defaults are unsuitable. Permit the pairwise TCP ports described by `./run_experiments.sh --help` and the selected base-port range.

The original quick smoke test remains available as `./test.sh`.

## License

MIT, see `LICENSE.txt` (upstream: <https://github.com/asu-crypto/Pulse>).
