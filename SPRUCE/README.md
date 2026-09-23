# SPRUCE MPSU

This directory contains the SPRUCE multi-party private set union implementation. It uses a TLS star topology with party 0 as coordinator. The included preprocessing generator is for reproducible benchmarking only and is marked `FAKE_PREPROCESSING` at runtime.

## Requirements

- Linux on amd64
- Go 1.25.7 or newer
- OpenSSL

## Experiment grid

`run_experiments.sh` measures every combination of `N = {3, 4, 6}` parties and `inputs = {2^12, 2^14, 2^16}` elements per party. Each point prints party 0's online execution time, sent communication, total sent-plus-received communication, and union correctness. Temporary binaries, certificates, parameter files, and logs are removed after the run.

Run all nine points on one machine:

```bash
./run_experiments.sh loopback
```

Run one point during a quick check:

```bash
./run_experiments.sh loopback 3 4096
```

## Supplied LAN or WAN machines

Copy the same source tree to every machine and start the script concurrently with a distinct party ID from 0 through 5. The host list is ordered by party ID; SPRUCE uses its first entry as the coordinator address.

```bash
NETWORK_PROFILE=LAN ./run_experiments.sh server 0 host0,host1,host2,host3,host4,host5
NETWORK_PROFILE=LAN ./run_experiments.sh server 1 host0,host1,host2,host3,host4,host5
# Start IDs 2 through 5 in the same way.
```

Use `NETWORK_PROFILE=WAN` for a WAN deployment. Set `BIND_HOST` when party 0 must listen on a specific local interface; its default is `0.0.0.0`. Parties whose IDs are outside a point's current `N` skip that point automatically. To run only one point, append its party count and input count to every command.

## Communication accounting

`p0_sent_mib` is party 0's online-protocol payload sent over all worker connections. `total_communication_mib` is party 0's sent plus received online-protocol payload. Both use MiB (`2^20` bytes). TLS setup, generated input distribution, and benchmark preprocessing occur before the counters start and are excluded. Randomized inputs can cause small variations in Bloom-filter candidates and communication.

Use `./run_experiments.sh --help` for the complete command and environment-variable reference.
