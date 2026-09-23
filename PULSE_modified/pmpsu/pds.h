#pragma once
#include <iostream>
#include <coproto/Socket/AsioSocket.h>
#include "../common/util.h"
#include <chrono>
#include <thread>
#include <iostream>
#include <algorithm>
#include <random>
#include "ec_elgamal.h"
#include <mutex>
void ods(u64 myIdx,u64 nParties,u64 nInputs,std::vector<Socket> chl,u64 setSize, ElGamalParams params, std::vector<ElGamalCiphertext> &ctx, std::vector<ElGamalCiphertext> &encZeros,BIGNUM* private_key, u64 numThreads);

void oldds(u64 myIdx,u64 nParties,u64 nInputs, std::vector<Socket> chl,u64 setSize, ElGamalParams params, std::vector<ElGamalCiphertext> &ciphertexts, std::vector<ElGamalCiphertext> &encZeros,BIGNUM* private_key, u64 numThreads);

void pds_test(u64 nParties,u64 setSize,u64 nInputs);