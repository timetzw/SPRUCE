#pragma once
#include "iostream"
#include "simpletable.h"
#include "cuckootable.h"
#include "cryptoTools/Crypto/PRNG.h"
#include <cryptoTools/Common/Timer.h>
#include <coproto/Socket/AsioSocket.h>
#include "../common/util.h"
#include "import.h"

void batch_sspmt_sender(Socket chl, SimpleTable simple, BitVector &out);

void batch_sspmt_receiver(Socket chl,CuckooTable cuckoo, BitVector &out);

void batch_sspmt_test(u64 nParties, u64 setSize);