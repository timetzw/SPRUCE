#pragma once
#include <algorithm>
#include <coproto/Socket/AsioSocket.h>
#include "../common/util.h"
#include <chrono>
#include <thread>
#include <iostream>
#include <string>
#include <vector>
#include "../libvolepsi/include/cryptoTools/Crypto/PRNG.h"
#include "simpletable.h"
#include "cuckootable.h"
#include "batch_sspmt.h"
#include "ec_elgamal.h"
#include "import.h"
#include "libOTe/TwoChooseOne/Iknp/IknpOtExtSender.h"
#include "libOTe/TwoChooseOne/Iknp/IknpOtExtReceiver.h"
#include "libOTe/TwoChooseOne/SoftSpokenOT/SoftSpokenShOtExt.h"
#include "pds.h"
#include "libOTe/Tools/LDPC/Util.h"
// #include "libOTe/Tools/EACode/EAChecker.h"
void pmpsu(u64 myIdx,u64 nParties,u64 setSize,std::vector<block> set,std::vector<EC_POINT*> set_point,u64 numThreads);

void pmpsu(u64 myIdx,u64 nParties,u64 setSize,std::vector<block> set,std::vector<EC_POINT*> set_point,u64 numThreads,const std::vector<std::string>& hosts,const std::string& listenHost,u32 basePort);

void pmpsu_test(u64 nParties,u64 setSize,u64 numThreads = 4);

void pmpsu_party_test(u64 myIdx,u64 nParties,u64 setSize,u64 numThreads,const std::vector<std::string>& hosts,const std::string& listenHost = "0.0.0.0",u32 basePort = PORT,u64 smallPartySetSize = 0);
