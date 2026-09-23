#pragma once
#include "volePSI/GMW/Gmw.h"
#include "utl.h"
void seceqSend(std::vector<oc::block> &in, oc::BitVector &out, volePSI::Socket &chl, u32 numThreads);
void seceqRecv(std::vector<oc::block> &in, oc::BitVector &out, volePSI::Socket &chl, u32 numThreads);

