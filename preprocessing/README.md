# SPRUCE preprocessing

Generates the correlated randomness of SPRUCE's online phase: single-side
random triples `([a], [r], [c = a*r])` over F_31 with `r != 0`, additively
shared among N parties. Each party writes one share file,
which `../SPRUCE/server` loads. The number of triples for a configuration is
printed by `server_bin count <params>` in `../SPRUCE`.

## Construction

Semi-honest security against any N-1 of the N parties. For each ordered pair
of parties (S, R) and each triple:

1. Five random OTs (SoftSpoken OT, k = 5, by default), derandomised to the
   five bits of R's share `r_R`.
2. Gilboa OLE on these OTs gives S and R additive shares of `a_S * r_R`, and of
   `r'_S * r_R` for a fresh random `r'`.
3. Each party adds its local terms, which yields shares of `c = a*r` and
   `z = r*r'`.

To ensure `r != 0`, the parties open `z` to party 0, which broadcasts which
triples to keep (`z != 0`); `r'` is then discarded. A kept `z` is uniform on
F_31^* independently of `r`, so it reveals nothing about `r` (Bar-Ilan and
Beaver, PODC 1989). About 6% of the candidates are dropped. The parties are
connected in a full mesh, and the protocol takes a constant number of rounds.

## Build and run

`../scripts/build_all.sh` builds this generator as `bin/spruce_prep`, and
`../scripts/run_local.py spruce --prep real ...` runs it followed by SPRUCE's
online phase. To build and run it on its own:

```bash
./build_dependencies.sh                          # pinned Vole-PSI/libOTe into ./libvolepsi
./run_experiments.sh loopback 6 4096             # N=6, 2^12 inputs per party, on this machine
VERIFY=1 ./run_experiments.sh loopback 3 4096    # also reconstruct and check every triple
./run_experiments.sh server 0 host0,host1,host2 3 4096   # party 0 of 3 on separate machines
```

`./run_experiments.sh -h` lists the options, e.g. `OT_KIND=silent|iknp` for
another OT extension or `PRIME=251` for F_251.

## Output

`prep_ms_max` is the slowest party's time from a start barrier until its
triples are in memory; `total_comm_mib` is the traffic sent by all parties.
With `-out DIR`, party i writes `DIR/spruce_prep_N{N}_P{i}.bin`: the magic
`SPRPREP1`, u32 field, u32 N, u32 party and u64 count (little-endian), then
`count` bytes each of its shares of `a`, `r` and `c`.
