#include "batch_sspmt.h"


template<typename T>
std::string bits(T x, u64 width)
{
	std::stringstream ss;
	BitIterator iter((u8*)&x, 0);
	for (u64 i = 0; i < sizeof(T) * 8; ++i)
	{
		if (i && (i % width == 0))
			ss << " ";
		ss << *iter;

		++iter;
	}
	return ss.str();
}

void batch_sspmt_sender(coproto::Socket chl,SimpleTable simple, BitVector &out){

    //okvs
    // okvs keys
    std::vector<osuCrypto::block> okvs_keys;
    std::vector<osuCrypto::block> okvs_values;
    PRNG okvs_prng(sysRandomSeed());
    for(u64 i = 0;i<simple.items.size();i++){
        osuCrypto::block value = okvs_prng.get<osuCrypto::block>();
        for(u64 j = 0;j<simple.items[i].size();j++){
            // okvs_keys.push_back(simple.items[i][j]);                     //TODO
            okvs_keys.push_back(okvs_prng.get<osuCrypto::block>());
            okvs_values.push_back(value);
        }
    }
    //encode
    Baxos baxos;
    baxos.init(okvs_keys.size(), binSize, w, ssp, volePSI::PaxosParam::GF128, ZeroBlock);
    std::vector<block> okvs(baxos.size());
    PRNG prngBaxos(sysRandomSeed());
    baxos.solve<block>(okvs_keys, okvs_values, okvs, &prngBaxos, 1);
    // send okvs
    coproto::sync_wait(chl.send(okvs));
    // TODO:ONE FOR EACH BIN
    std::vector<block> gmw_values = {okvs_values.begin(),okvs_values.begin()+simple.items.size()};
    
    seceqSend(gmw_values, out, chl, 1);

    return;
}

void batch_sspmt_receiver(coproto::Socket chl,CuckooTable cuckoo, BitVector &out){

    // //okvs
    // //keys
    std::vector<oc::block> okvs_keys;
    for(u64 i = 0;i<cuckoo.items.size();i++){
        if(cuckoo.item_idx[i]!=-1){
            okvs_keys.push_back(cuckoo.items[i]);
            okvs_keys.push_back(cuckoo.items[i]);
            okvs_keys.push_back(cuckoo.items[i]);
        }
    }

    std::vector<block> okvs_table;
    coproto::sync_wait(chl.recvResize(okvs_table));
    std::vector<block> okvs_values(okvs_keys.size());
    Baxos pax;
    // okvs must have the same seed to decode correctly
    pax.init(okvs_keys.size(), binSize, w, ssp, volePSI::PaxosParam::GF128, ZeroBlock);
    pax.decode<block>(okvs_keys, okvs_values, okvs_table, 1);
    // TODO:ONE FOR EACH BIN
    std::vector<block> gmw_values = {okvs_values.begin(),okvs_values.begin()+cuckoo.items.size()};

    seceqRecv(gmw_values, out, chl, 1);

    return;
}

void batch_sspmt_test(u64 nParties, u64 setSize){
    // u64 nParties = 2;
    // u64 setSize = 1<<10;
    // u64 numThreads = 1;
    PRNG prng(sysRandomSeed());
    std::vector<block> set(setSize);
    std::vector<std::vector<block>> sets (nParties,std::vector<block>(setSize));

    std::cout << "================================================" << std::endl;
    std::cout << "number of parties: " << nParties << std::endl;
    std::cout << "set size: " << setSize << std::endl;
    std::cout << "================================================" << std::endl;

    //sets generation
    for(u64 i = 0;i<nParties;i++){
        PRNG prng_same(oc::toBlock(12138));
        PRNG prng_diff(oc::toBlock(12138+i));
        for (u32 j = 0; j < setSize; j++){
            if(j<setSize/2){
                sets[i][j] = prng_same.get<block>();
            }
            else{
                PRNG prng_diff(sysRandomSeed());
                sets[i][j] = prng_diff.get<block>();
            }
        }
    }

    

    oc::Timer timer;
	timer.reset();
	timer.setTimePoint("start");


    // thread
    std::vector<std::thread> pThrds(nParties);
    for (u64 pIdx = 0; pIdx < pThrds.size(); ++pIdx)
    {
        pThrds[pIdx] = std::thread([&, pIdx]()
        {   
            std::vector<coproto::Socket> chl(nParties);
            for (u32 i = 0; i < nParties; ++i){
                // PORT + senderId * 100 + receiverId
                if (i < pIdx){
                    chl[i] = coproto::asioConnect("localhost:" + std::to_string(PORT + pIdx * 100 + i), true);
                } else if (i > pIdx){
                    chl[i] = coproto::asioConnect("localhost:" + std::to_string(PORT + i * 100 + pIdx), false);
                }
            }
            BitVector out;
            if(pIdx == 0){
                SimpleTable simple;
                simple.init(1.27,sets[0].size(),3);
                for(u64 i = 0;i<sets[0].size();i++){
                    simple.insertItems(sets[0][i]);
                }
                batch_sspmt_sender(chl[1],simple,out);

                double comm = 0;
                for (u32 i = 0; i < chl.size(); ++i){
                    if(i!=pIdx){
                        comm += chl[i].bytesSent() + chl[i].bytesReceived();
                    }
                }
            
            
                std::mutex aaa;
            
                
                    std::cout << "P"<<pIdx<<": communication cost = " << comm / 1024 / 1024 << " MB" << std::endl;
            
            
                std::lock_guard<std::mutex> lock(aaa);   
            }else{
                PRNG prng(sysRandomSeed());
                CuckooTable cuckoo;
                cuckoo.init(1.27,sets[1].size(),3);
                for(u64 i = 0;i<sets[1].size();i++){
                    cuckoo.insertItem(sets[1][i],i);
                }
                cuckoo.padGlobalItems(prng);
                batch_sspmt_receiver(chl[0],cuckoo,out);
            }
		});
    }

    for (u64 pIdx = 0; pIdx < pThrds.size(); ++pIdx){
        pThrds[pIdx].join();
    }
    
    timer.setTimePoint("end");

    std::cout << "\t"<<timer << std::endl;
    return;
    


}
