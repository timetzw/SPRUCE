#include "seqeq.h"

void seceqSend(std::vector<oc::block> &in, oc::BitVector &out, volePSI::Socket &chl, u32 numThreads){
	volePSI::Gmw gmw;
	oc::Matrix<block> mIn(in.size(),1);
	auto n = mIn.rows();
	for(u32 i=0; i<n; i++){
		mIn(i,0) = in[i];
	}
	volePSI::BetaCircuit cir = volePSI::isZeroCircuit(128);
	gmw.init(n, cir, numThreads, 0, sysRandomSeed());
	oc::Matrix<u8> mOut(n,1);
	gmw.setInput(0,mIn);
	macoro::sync_wait(gmw.run(chl));
	gmw.getOutput(0, mOut);
	out.resize(n);
    for (u32 i = 0; i < n; ++i){
        out[i] = mOut(i, 0) & 1;
    }
}

void seceqRecv(std::vector<oc::block> &in, oc::BitVector &out, volePSI::Socket &chl, u32 numThreads){
	volePSI::Gmw gmw;
	oc::Matrix<block> mIn(in.size(),1);
	auto n = mIn.rows();
	for(u32 i=0; i<n; i++){
		mIn(i,0) = in[i];
	}

	volePSI::BetaCircuit cir = volePSI::isZeroCircuit(128);
	gmw.init(n, cir, numThreads, 1, sysRandomSeed());
	oc::Matrix<u8> mOut(n,1);
	gmw.setInput(0,mIn);
	macoro::sync_wait(gmw.run(chl));
	gmw.getOutput(0, mOut);
	out.resize(n);
    for (u32 i = 0; i < n; ++i){
        out[i] = mOut(i, 0) & 1;
    }
}
