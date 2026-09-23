#pragma once

#include <coproto/coproto.h>
#include <coproto/Socket/Socket.h>
#include <cryptoTools/Common/BitVector.h>
#include <cryptoTools/Common/Defines.h>
#include <cryptoTools/Common/Timer.h>
#include <cryptoTools/Common/block.h>
#include <cryptoTools/Crypto/PRNG.h>
#include <volePSI/Paxos.h>

namespace oc = osuCrypto;

using namespace osuCrypto;
using namespace volePSI;

using coproto::Socket;

constexpr u32 PORT = 1212;
constexpr u64 binSize = 1ull << 15;
constexpr u64 w = 3;
constexpr u64 ssp = 40;

