// SPRUCE preprocessing: semi-honest generation of single-side random triples
// ([a], [r], [c = a*r]) over F_p (p = SPRUCE_PRIME, default 31) with r != 0, for N parties with additive
// sharing and up to N-1 corruptions.
//
// Construction (per triple t, per ordered pair (S, R), S != R; shown for
// p = 31, where an element has 5 bits; p = 251 uses 8):
//   * Silent random OT (libOTe, Expand-Accumulate code) yields 5 ROTs per
//     triple. R derandomises the choice bits to the 5 bits of its share r_R.
//   * Gilboa OLE: S sends tau_k = M0 - M1 + 2^k * a_S for k = 0..4 and gets
//     share -sum M0; R gets sum (M_b + b * tau_k) = sum M0 + a_S * r_R.
//   * The same choice bits carry a second sender input r'_S, so the zero test
//     operand [r * r'] costs 25 extra bits per ordered pair and no extra OT.
//   * [r * r'] is opened at party 0. Positions with r*r' = 0 are discarded;
//     for kept positions r*r' is uniform on F_31^* and independent of r.
//
// Cost per triple and ordered pair: 5 silent ROTs, 5 + 2*25 = 55 bits of
// derandomisation traffic. Opening costs 5 bits up and 1 bit down per party.

#include <libOTe/TwoChooseOne/Silent/SilentOtExtReceiver.h>
#include <libOTe/TwoChooseOne/Silent/SilentOtExtSender.h>
#include <libOTe/TwoChooseOne/SoftSpokenOT/SoftSpokenShOtExt.h>
#include <libOTe/TwoChooseOne/Iknp/IknpOtExtReceiver.h>
#include <libOTe/TwoChooseOne/Iknp/IknpOtExtSender.h>

#include <coproto/Socket/AsioSocket.h>
#include <cryptoTools/Common/BitVector.h>
#include <cryptoTools/Common/CLP.h>
#include <cryptoTools/Crypto/PRNG.h>

#include <array>
#include <chrono>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <fstream>
#include <iomanip>
#include <iostream>
#include <memory>
#include <stdexcept>
#include <string>
#include <thread>
#include <type_traits>
#include <vector>

#include "NetworkConfig.h"

using oc::block;
using oc::BitVector;
using oc::PRNG;
using u8 = std::uint8_t;
using u32 = std::uint32_t;
using u64 = std::uint64_t;

namespace {

// The prime is a compile-time constant so that every reduction compiles to
// multiplications; CMake builds one binary per supported prime.
#ifndef SPRUCE_PRIME
#define SPRUCE_PRIME 31
#endif
constexpr u32 kP = SPRUCE_PRIME;
static_assert(kP > 2 && kP < 256, "elements are stored in one byte");
constexpr u32 bitsFor(u32 p)
{
    u32 b = 0;
    while ((1u << b) < p) ++b;
    return b;
}
constexpr u32 kBits = bitsFor(kP);   // bits per element = ROTs per triple
constexpr u32 kTauBits = 2 * kBits;  // two sender inputs per ROT
constexpr u32 kMask = (1u << kBits) - 1;
constexpr std::array<u8, kBits> kPow2 = [] {
    std::array<u8, kBits> v{};
    for (u32 k = 0; k < kBits; ++k) v[k] = static_cast<u8>((1u << k) % kP);
    return v;
}();

inline u8 red(u64 x) { return static_cast<u8>(x % kP); }
inline u8 addp(u32 x, u32 y) { return static_cast<u8>((x + y) % kP); }
inline u8 subp(u32 x, u32 y) { return static_cast<u8>((x + kP - y) % kP); }
inline u8 mulp(u32 x, u32 y) { return static_cast<u8>((x * y) % kP); }

// Little-endian bit stream with up to 57 bits per put.
class BitWriter {
public:
    explicit BitWriter(u64 totalBits) { mBuf.reserve((totalBits + 7) / 8 + 8); }
    void put(u64 v, u32 bits)
    {
        mAcc |= v << mFill;
        mFill += bits;
        while (mFill >= 8) {
            mBuf.push_back(static_cast<u8>(mAcc));
            mAcc >>= 8;
            mFill -= 8;
        }
    }
    std::vector<u8> finish()
    {
        if (mFill) mBuf.push_back(static_cast<u8>(mAcc));
        mAcc = 0;
        mFill = 0;
        return std::move(mBuf);
    }

private:
    std::vector<u8> mBuf;
    u64 mAcc = 0;
    u32 mFill = 0;
};

class BitReader {
public:
    explicit BitReader(const std::vector<u8>& buf) : mBuf(buf) {}
    u64 get(u32 bits)
    {
        while (mFill < bits) {
            u64 byte = mPos < mBuf.size() ? mBuf[mPos] : 0;
            ++mPos;
            mAcc |= byte << mFill;
            mFill += 8;
        }
        u64 v = mAcc & ((u64(1) << bits) - 1);
        mAcc >>= bits;
        mFill -= bits;
        return v;
    }

private:
    const std::vector<u8>& mBuf;
    u64 mPos = 0;
    u64 mAcc = 0;
    u32 mFill = 0;
};

std::vector<u8> packElems(const std::vector<u8>& v)
{
    BitWriter w(v.size() * kBits);
    for (u8 x : v) w.put(x, kBits);
    return w.finish();
}

void unpackElemsAdd(const std::vector<u8>& packed, std::vector<u8>& acc)
{
    BitReader r(packed);
    for (auto& x : acc) x = addp(x, static_cast<u32>(r.get(kBits)));
}

void sampleField(PRNG& prng, std::vector<u8>& out, u64 n)
{
    // 64-bit draws reduced mod 31: statistical distance below 2^-58 per element.
    std::vector<u64> raw(n);
    prng.get(raw.data(), n);
    out.resize(n);
    for (u64 i = 0; i < n; ++i) out[i] = red(raw[i]);
}

template <typename Task>
void run(Task&& t)
{
    coproto::sync_wait(std::forward<Task>(t));
}

// Concurrent send and receive on one socket, so large symmetric messages
// cannot deadlock on full TCP buffers.
// Newer coproto returns an awaitable from close(); older versions return void.
template <typename S>
void closeSocket(S& s)
{
    if constexpr (std::is_void_v<decltype(s.close())>) s.close();
    else run(s.close());
}

template <typename A, typename B>
void runBoth(A&& a, B&& b)
{
    auto res = coproto::sync_wait(macoro::when_all_ready(std::forward<A>(a), std::forward<B>(b)));
    std::get<0>(res).result();
    std::get<1>(res).result();
}

void exchange(coproto::Socket& sock, std::vector<u8> out, std::vector<u8>& in)
{
    runBoth(sock.send(std::move(out)), sock.recvResize(in));
}

// 64-byte-aligned allocator: SoftSpoken requires 32-byte-aligned OT buffers.
template <typename T>
struct Aligned64 {
    using value_type = T;
    Aligned64() = default;
    template <typename U> Aligned64(const Aligned64<U>&) {}
    T* allocate(std::size_t n) { return static_cast<T*>(::operator new(n * sizeof(T), std::align_val_t(64))); }
    void deallocate(T* p, std::size_t) { ::operator delete(p, std::align_val_t(64)); }
    template <typename U> bool operator==(const Aligned64<U>&) const { return true; }
    template <typename U> bool operator!=(const Aligned64<U>&) const { return false; }
};

struct Peer {
    u32 id = 0;
    coproto::Socket sock;
    coproto::Socket sockB;  // fork of sock for the second OT direction
    oc::SilentOtExtSender sender;
    oc::SilentOtExtReceiver receiver;
    // Non-silent backends (SoftSpoken, IKNP): standard random-OT extension.
    std::unique_ptr<oc::OtExtSender> xs;
    std::unique_ptr<oc::OtExtReceiver> xr;
    PRNG prngS, prngR;
    std::vector<u8> pc, pz;  // this pair's additive contribution to c and z
    double otMs = 0, derandMs = 0;  // -trace accounting
};

// Runs both OLE directions with one peer for a chunk of T candidates.
void pairChunk(Peer& ps, u32 me, u64 T, u64 otThreads, const std::vector<u8>& a,
               const std::vector<u8>& r, const std::vector<u8>& rp)
{
    const u64 n = kBits * T;
    std::vector<std::array<block, 2>, Aligned64<std::array<block, 2>>> sMsg(n);
    std::vector<block, Aligned64<block>> rMsg(n);
    BitVector rChoice(n);

    // Both OT directions run interleaved on one thread: the lower index is the
    // OT sender on sock and the receiver on sockB, and vice versa.
    const bool lo = me < ps.id;
    const auto tOt = std::chrono::steady_clock::now();
    coproto::Socket& sockS = lo ? ps.sock : ps.sockB;
    coproto::Socket& sockR = lo ? ps.sockB : ps.sock;
    if (!ps.xs) {
        ps.sender.configure(n, 2, otThreads);
        ps.receiver.configure(n, 2, otThreads);
        runBoth(ps.sender.silentSend(sMsg, ps.prngS, sockS),
                ps.receiver.silentReceive(rChoice, rMsg, ps.prngR, sockR, oc::OTType::Random));
    } else {
        // Choice bits are sampled uniformly so that the derandomisation step
        // below is identical for every backend.
        if (!ps.xs->hasBaseOts())
            runBoth(ps.xs->genBaseOts(ps.prngS, sockS), ps.xr->genBaseOts(ps.prngR, sockR));
        rChoice.randomize(ps.prngR);
        runBoth(ps.xs->send(sMsg, ps.prngS, sockS), ps.xr->receive(rChoice, rMsg, ps.prngR, sockR));
    }

    const auto tDerand = std::chrono::steady_clock::now();
    ps.otMs += std::chrono::duration<double, std::milli>(tDerand - tOt).count();

    // Receiver role: derandomise choice bits to the bits of r_me.
    BitVector myD(n);
    for (u64 t = 0; t < T; ++t)
        for (u32 k = 0; k < kBits; ++k)
            myD[kBits * t + k] = rChoice[kBits * t + k] ^ ((r[t] >> k) & 1);
    std::vector<u8> peerDbytes;
    exchange(ps.sock, std::vector<u8>(myD.data(), myD.data() + myD.sizeBytes()), peerDbytes);
    if (peerDbytes.size() != (n + 7) / 8) throw std::runtime_error("bad derandomisation message size");
    BitVector peerD(peerDbytes.data(), n);

    // Sender role: Gilboa corrections for inputs a_me and r'_me.
    ps.pc.assign(T, 0);
    ps.pz.assign(T, 0);
    BitWriter tw(T * kBits * kTauBits);
    for (u64 t = 0; t < T; ++t) {
        u32 sc = 0, sz = 0;
        for (u32 k = 0; k < kBits; ++k) {
            const u64 ot = kBits * t + k;
            const u8 d = peerD[ot];
            const auto m0 = sMsg[ot][d].get<u64>();
            const auto m1 = sMsg[ot][d ^ 1].get<u64>();
            const u8 x0a = red(m0[0]), x1a = red(m1[0]);
            const u8 x0z = red(m0[1]), x1z = red(m1[1]);
            const u8 ta = addp(subp(x0a, x1a), mulp(kPow2[k], a[t]));
            const u8 tz = addp(subp(x0z, x1z), mulp(kPow2[k], rp[t]));
            sc += x0a;
            sz += x0z;
            tw.put(u64(ta) | (u64(tz) << kBits), kTauBits);
        }
        ps.pc[t] = subp(0, sc % kP);
        ps.pz[t] = subp(0, sz % kP);
    }
    std::vector<u8> peerTau;
    exchange(ps.sock, tw.finish(), peerTau);
    if (peerTau.size() != (T * kBits * kTauBits + 7) / 8) throw std::runtime_error("bad correction message size");

    // Receiver role: y_k = M_b + b * tau_k.
    BitReader tr(peerTau);
    for (u64 t = 0; t < T; ++t) {
        u32 yc = 0, yz = 0;
        for (u32 k = 0; k < kBits; ++k) {
            const u64 ot = kBits * t + k;
            const u32 b = (r[t] >> k) & 1;
            const auto m = rMsg[ot].get<u64>();
            const u64 word = tr.get(kTauBits);
            const u32 ta = word & kMask;
            const u32 tz = (word >> kBits) & kMask;
            yc += red(m[0]) + b * ta;
            yz += red(m[1]) + b * tz;
        }
        ps.pc[t] = addp(ps.pc[t], yc % kP);
        ps.pz[t] = addp(ps.pz[t], yz % kP);
    }
    ps.derandMs += std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - tDerand).count();
}

// Triple count used by SPRUCE/server/server_helpers.go:numBeavers, with
// bloom.EstimateParameters from bits-and-blooms/bloom/v3.
u64 spruceTripleCount(u64 inputs, u64 parties, u64 inputLen, u64 bitsPerLayer, double fpr)
{
    const double n = static_cast<double>(inputs * parties);
    const u64 m = static_cast<u64>(std::ceil(-1 * n * std::log(fpr) / std::pow(std::log(2.0), 2)));
    const u64 layers = (inputLen + bitsPerLayer - 1) / bitsPerLayer;
    const u64 finalBits = inputLen % bitsPerLayer ? inputLen % bitsPerLayer : bitsPerLayer;
    return m * (layers - 1) + 2 * inputs * parties * (u64(1) << finalBits);
}

void writeShares(const std::string& dir, u32 parties, u32 me, const std::vector<u8>& A,
                 const std::vector<u8>& R, const std::vector<u8>& C)
{
    const std::string path = dir + "/spruce_prep_N" + std::to_string(parties) + "_P" + std::to_string(me) + ".bin";
    std::ofstream f(path, std::ios::binary);
    if (!f) throw std::runtime_error("cannot open " + path);
    const char magic[8] = {'S', 'P', 'R', 'P', 'R', 'E', 'P', '1'};
    const u32 hdr[3] = {kP, parties, me};
    const u64 count = A.size();
    f.write(magic, 8);
    f.write(reinterpret_cast<const char*>(hdr), sizeof(hdr));
    f.write(reinterpret_cast<const char*>(&count), sizeof(count));
    f.write(reinterpret_cast<const char*>(A.data()), count);
    f.write(reinterpret_cast<const char*>(R.data()), count);
    f.write(reinterpret_cast<const char*>(C.data()), count);
    if (!f) throw std::runtime_error("write failed: " + path);
}

void usage()
{
    std::cout <<
        "spruce_prep -n N -p ID (-triples M | -inputs INPUTS) [options]\n"
        "  -n N              number of parties (2..p-1); this binary uses p = " + std::to_string(kP) + "\n"
        "  -p ID             this party's index, 0..N-1\n"
        "  -triples M        number of ([a],[r],[c]) triples to produce\n"
        "  -inputs INPUTS    derive M from SPRUCE's numBeavers formula\n"
        "  -input-len B      SPRUCE input_len (default 128)\n"
        "  -bits-per-layer L SPRUCE bits_per_layer (default 4)\n"
        "  -fpr F            SPRUCE filter_fp_rate (default 0.02)\n"
        "  -chunk T          max candidates per OT batch (default 2^19)\n"
        "  -ot KIND          OT extension: softspoken (default), silent, iknp\n"
        "  -ss-k K           SoftSpoken field bits (default 5, as in DZBC)\n"
        "  -ot-threads K     libOTe threads per OT instance (silent, softspoken; default 1)\n"
        "  -hosts H0,H1,...  host per party (default localhost)\n"
        "  -port P           base port (default 27000)\n"
        "  -bind HOST        listen address (default 0.0.0.0)\n"
        "  -out DIR          write this party's shares to DIR (excluded from timing)\n"
        "  -verify           after timing, party 0 reconstructs and checks every triple\n"
        "  -trace            print party 0's per-phase time breakdown\n";
}

}  // namespace

int main(int argc, char** argv)
try {
    oc::CLP cmd(argc, argv);
    if (cmd.isSet("h") || cmd.isSet("help") || !cmd.isSet("n") || !cmd.isSet("p")) {
        usage();
        return cmd.isSet("h") || cmd.isSet("help") ? 0 : 2;
    }
    const u32 N = cmd.get<u32>("n");
    const u32 me = cmd.get<u32>("p");
    if (N < 2 || N >= kP) throw std::invalid_argument("-n must be in [2, " + std::to_string(kP - 1) + "]");
    if (me >= N) throw std::invalid_argument("-p out of range");

    u64 M;
    if (cmd.isSet("triples")) {
        M = cmd.get<u64>("triples");
    } else if (cmd.isSet("inputs")) {
        M = spruceTripleCount(cmd.get<u64>("inputs"), N, cmd.getOr<u64>("input-len", 128),
                              cmd.getOr<u64>("bits-per-layer", 4), cmd.getOr<double>("fpr", 0.02));
    } else {
        usage();
        return 2;
    }
    const u64 chunk = cmd.getOr<u64>("chunk", u64(1) << 19);
    const u64 otThreads = cmd.getOr<u64>("ot-threads", 1);
    const std::string otKind = cmd.getOr<std::string>("ot", "softspoken");
    const u64 ssK = cmd.getOr<u64>("ss-k", 5);
    if (otKind != "silent" && otKind != "softspoken" && otKind != "iknp")
        throw std::invalid_argument("-ot must be silent, softspoken or iknp");
    const bool verify = cmd.isSet("verify");
    const bool trace = cmd.isSet("trace");
    double pairMs = 0, zeroMs = 0;
    const std::string outDir = cmd.getOr<std::string>("out", "");
    NetworkConfig net(N, cmd.getOr<std::string>("hosts", ""), cmd.getOr<u32>("port", NetworkConfig::DefaultBasePort),
                      cmd.getOr<std::string>("bind", "0.0.0.0"));

    // Connect the mesh. Lower index connects; higher index listens.
    std::vector<std::unique_ptr<Peer>> peers;
    std::vector<std::thread> conn;
    for (u32 j = 0; j < N; ++j) {
        if (j == me) continue;
        peers.push_back(std::make_unique<Peer>());
        peers.back()->id = j;
    }
    for (auto& ps : peers)
        conn.emplace_back([&, p = ps.get()] {
            p->sock = coproto::asioConnect(net.endpoint(me, p->id), net.isServer(me, p->id));
            p->sockB = p->sock.fork();
            p->prngS.SetSeed(oc::sysRandomSeed());
            p->prngR.SetSeed(oc::sysRandomSeed());
            if (otKind == "softspoken") {
                auto xs = std::make_unique<oc::SoftSpokenShOtSender<>>();
                auto xr = std::make_unique<oc::SoftSpokenShOtReceiver<>>();
                xs->init(ssK, true, otThreads);
                xr->init(ssK, true, otThreads);
                p->xs = std::move(xs);
                p->xr = std::move(xr);
            } else if (otKind == "iknp") {
                p->xs = std::make_unique<oc::IknpOtExtSender>();
                p->xr = std::make_unique<oc::IknpOtExtReceiver>();
            }
        });
    for (auto& t : conn) t.join();
    Peer* toP0 = nullptr;
    for (auto& ps : peers) if (ps->id == 0) toP0 = ps.get();

    // Barrier so every party starts the clock together.
    {
        std::vector<u8> tmp;
        if (me == 0) {
            for (auto& ps : peers) run(ps->sock.recvResize(tmp));
            for (auto& ps : peers) run(ps->sock.send(std::vector<u8>{1}));
        } else {
            run(toP0->sock.send(std::vector<u8>{1}));
            run(toP0->sock.recvResize(tmp));
        }
    }

    PRNG prng(oc::sysRandomSeed());
    std::vector<u8> A, R, C;
    A.reserve(M); R.reserve(M); C.reserve(M);
    u64 chunks = 0, candidates = 0;

    const auto t0 = std::chrono::steady_clock::now();
    while (A.size() < M) {
        // Keep probability is (1 - 1/p)^2 (0.9365 for p = 31, 0.992 for
        // p = 251); sizing for 1.5 points less plus slack makes a second
        // round rare. All parties see the same keep mask, so the loop stays
        // in lockstep without extra messages.
        constexpr double keepRate = (1.0 - 1.0 / kP) * (1.0 - 1.0 / kP) - 0.015;
        const u64 need = M - A.size();
        const u64 T = std::min<u64>(chunk, static_cast<u64>(std::ceil(need / keepRate)) + 64);
        std::vector<u8> a, r, rp;
        sampleField(prng, a, T);
        sampleField(prng, r, T);
        sampleField(prng, rp, T);
        std::vector<u8> c(T), z(T);
        for (u64 t = 0; t < T; ++t) {
            c[t] = mulp(a[t], r[t]);
            z[t] = mulp(rp[t], r[t]);
        }

        const auto tPair = std::chrono::steady_clock::now();
        std::vector<std::thread> th;
        for (auto& ps : peers)
            th.emplace_back([&, p = ps.get()] { pairChunk(*p, me, T, otThreads, a, r, rp); });
        for (auto& t : th) t.join();
        for (auto& ps : peers)
            for (u64 t = 0; t < T; ++t) {
                c[t] = addp(c[t], ps->pc[t]);
                z[t] = addp(z[t], ps->pz[t]);
            }

        const auto tZero = std::chrono::steady_clock::now();
        pairMs += std::chrono::duration<double, std::milli>(tZero - tPair).count();

        // Open z = r * r' at party 0 and broadcast the keep mask.
        BitVector keep(T);
        if (me == 0) {
            std::vector<std::vector<u8>> in(peers.size());
            std::vector<std::thread> rt;
            for (u64 i = 0; i < peers.size(); ++i)
                rt.emplace_back([&, i] { run(peers[i]->sock.recvResize(in[i])); });
            for (auto& t : rt) t.join();
            for (auto& v : in) unpackElemsAdd(v, z);
            for (u64 t = 0; t < T; ++t) keep[t] = z[t] != 0;
            for (auto& ps : peers)
                run(ps->sock.send(std::vector<u8>(keep.data(), keep.data() + keep.sizeBytes())));
        } else {
            run(toP0->sock.send(packElems(z)));
            std::vector<u8> kb;
            run(toP0->sock.recvResize(kb));
            if (kb.size() != keep.sizeBytes()) throw std::runtime_error("bad keep mask size");
            std::memcpy(keep.data(), kb.data(), kb.size());
        }
        for (u64 t = 0; t < T && A.size() < M; ++t)
            if (keep[t]) {
                A.push_back(a[t]);
                R.push_back(r[t]);
                C.push_back(c[t]);
            }
        zeroMs += std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - tZero).count();
        ++chunks;
        candidates += T;
    }
    const auto t1 = std::chrono::steady_clock::now();
    const double ms = std::chrono::duration<double, std::milli>(t1 - t0).count();

    u64 sent = 0, recv = 0;
    for (auto& ps : peers) {
        sent += ps->sock.bytesSent();
        recv += ps->sock.bytesReceived();
    }

    // Gather per-party stats at party 0.
    struct Stats { double ms; u64 sent, recv; };
    Stats mine{ms, sent, recv};
    if (me == 0) {
        std::vector<Stats> all(N);
        all[0] = mine;
        for (auto& ps : peers) {
            std::vector<u8> b;
            run(ps->sock.recvResize(b));
            std::memcpy(&all[ps->id], b.data(), sizeof(Stats));
        }
        double maxMs = 0;
        u64 total = 0;
        for (u32 i = 0; i < N; ++i) {
            maxMs = std::max(maxMs, all[i].ms);
            total += all[i].sent;
            std::cout << "party " << i << ": " << std::fixed << std::setprecision(1) << all[i].ms
                      << " ms, sent " << std::setprecision(2) << all[i].sent / 1048576.0 << " MiB, recv "
                      << all[i].recv / 1048576.0 << " MiB\n";
        }
        std::cout << "PREP parties=" << N << " triples=" << M << " candidates=" << candidates
                  << " chunks=" << chunks << " field=" << kP << " ot=" << otKind
                  << (otKind == "softspoken" ? "(k=" + std::to_string(ssK) + ")" : std::string()) << "\n";
        std::cout << std::fixed << std::setprecision(1) << "prep_ms_max=" << maxMs << " prep_ms_p0=" << mine.ms
                  << std::setprecision(2) << " p0_sent_mib=" << sent / 1048576.0
                  << " total_comm_mib=" << total / 1048576.0
                  << " per_triple_bytes=" << double(total) / double(M) << "\n";
        if (trace) {
            double ot = 0, dr = 0;
            for (auto& ps : peers) { ot = std::max(ot, ps->otMs); dr = std::max(dr, ps->derandMs); }
            std::cout << std::setprecision(1) << "trace_p0 pair_phase_ms=" << pairMs << " (slowest pair: ot_ms="
                      << ot << " gilboa_derand_ms=" << dr << ") zero_test_and_compact_ms=" << zeroMs
                      << " local_sampling_and_sum_ms=" << mine.ms - pairMs - zeroMs << "\n";
        }
    } else {
        std::vector<u8> b(sizeof(Stats));
        std::memcpy(b.data(), &mine, sizeof(Stats));
        run(toP0->sock.send(std::move(b)));
    }

    if (verify) {
        if (me == 0) {
            std::vector<u8> a = A, r = R, c = C;
            for (auto& ps : peers) {
                std::vector<u8> pa, pr, pcv;
                run(ps->sock.recvResize(pa));
                run(ps->sock.recvResize(pr));
                run(ps->sock.recvResize(pcv));
                if (pa.size() != M || pr.size() != M || pcv.size() != M) throw std::runtime_error("verify: size mismatch");
                for (u64 t = 0; t < M; ++t) {
                    a[t] = addp(a[t], pa[t]);
                    r[t] = addp(r[t], pr[t]);
                    c[t] = addp(c[t], pcv[t]);
                }
            }
            u64 bad = 0, zeroR = 0;
            std::array<u64, kP> hist{};
            for (u64 t = 0; t < M; ++t) {
                bad += c[t] != mulp(a[t], r[t]);
                zeroR += r[t] == 0;
                ++hist[r[t]];
            }
            u64 lo = ~u64(0), hi = 0;
            for (u32 v = 1; v < kP; ++v) { lo = std::min(lo, hist[v]); hi = std::max(hi, hist[v]); }
            std::cout << (bad == 0 && zeroR == 0 ? "VERIFY PASS" : "VERIFY FAIL") << ": triples=" << M
                      << " c!=a*r: " << bad << " r==0: " << zeroR << " r-histogram min/max over F*: " << lo
                      << "/" << hi << "\n";
            if (bad || zeroR) return 1;
        } else {
            run(toP0->sock.send(std::vector<u8>(A)));
            run(toP0->sock.send(std::vector<u8>(R)));
            run(toP0->sock.send(std::vector<u8>(C)));
        }
    }

    if (!outDir.empty()) writeShares(outDir, N, me, A, R, C);
    for (auto& ps : peers) run(ps->sock.flush());
    for (auto& ps : peers) {
        closeSocket(ps->sockB);
        closeSocket(ps->sock);
    }
    peers.clear();
    return 0;
}
catch (const std::exception& e) {
    std::cerr << "spruce_prep error: " << e.what() << "\n";
    return 1;
}
