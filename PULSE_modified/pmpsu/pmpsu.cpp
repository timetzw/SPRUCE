#include "pmpsu.h"

#include <algorithm>
#include <stdexcept>

namespace {

std::vector<std::string> defaultHosts(u64 nParties)
{
    return std::vector<std::string>(nParties, "localhost");
}

std::string endpoint(const std::string& host, u32 port)
{
    return host + ":" + std::to_string(port);
}

u32 connectionPort(u32 highParty, u32 lowParty, u32 basePort)
{
    return basePort + highParty * 100 + lowParty;
}

std::vector<Socket> connectParties(u64 myIdx,u64 nParties,const std::vector<std::string>& hosts,const std::string& listenHost,u32 basePort)
{
    if (myIdx >= nParties) {
        throw std::runtime_error("party id must be smaller than number of parties");
    }
    if (hosts.size() < nParties) {
        throw std::runtime_error("host list must contain at least one host per party");
    }

    std::vector<Socket> chl(nParties);
    for (u32 i = 0; i < nParties; ++i){
        if (i < myIdx){
            u32 port = connectionPort(static_cast<u32>(myIdx), i, basePort);
            chl[i] = coproto::asioConnect(endpoint(listenHost, port), true);
        } else if (i > myIdx){
            u32 port = connectionPort(i, static_cast<u32>(myIdx), basePort);
            chl[i] = coproto::asioConnect(endpoint(hosts[i], port), false);
        }
    }
    return chl;
}

std::vector<block> makeTestSet(u64 partyIdx,u64 setSize,u64 smallPartySetSize = 0)
{
    std::vector<block> set(setSize);
    if (smallPartySetSize != 0 && smallPartySetSize < setSize) {
        if (partyIdx == 0) {
            for (u64 j = 0; j < setSize; ++j) {
                set[j] = oc::toBlock(j + 2);
            }
        } else {
            const u64 padding = setSize - smallPartySetSize;
            for (u64 j = 0; j < setSize; ++j) {
                if (j < padding) {
                    set[j] = oc::toBlock(j + 2);
                } else {
                    set[j] = oc::toBlock(setSize + (partyIdx - 1) * smallPartySetSize + (j - padding) + 2);
                }
            }
        }
        return set;
    }
    oc::PRNG prngSame(oc::toBlock(12138));
    oc::PRNG prngDiff(oc::toBlock(12138 + partyIdx));

    for (u32 j = 0; j < setSize; j++){
        if(j < setSize / 2){
            set[j] = prngSame.get<block>();
        }
        else{
            set[j] = prngDiff.get<block>();
        }
    }
    return set;
}

std::vector<EC_POINT*> makeTestPoints(u64 setSize)
{
    EC_GROUP* group = create_group(NID_X9_62_prime256v1);
    if (group == nullptr) {
        throw std::runtime_error("failed to create EC group for curve secp256r1");
    }

    ElGamalParams params = setup_elgamal(group);
    std::vector<EC_POINT*> setPoint(setSize);
    for (u32 j = 0; j < setSize; j++){
        setPoint[j] = EC_POINT_new(params.group);
        if (EC_POINT_mul(params.group, setPoint[j], BN_value_one(), NULL, NULL, NULL) != 1) {
            handleErrors();
        }
    }
    return setPoint;
}

void printRunHeader(u64 nParties,u64 setSize)
{
    std::cout << "================================================" << std::endl;
    std::cout<<"Number of parties:"<< nParties << std::endl;
    std::cout<<"Size of input set:"<< setSize << std::endl;
    std::cout << "================================================" << std::endl;
}

}

void pmpsu(u64 myIdx,u64 nParties,u64 setSize,std::vector<block> set, std::vector<EC_POINT*> set_point,u64 numThreads){
    pmpsu(myIdx,nParties,setSize,std::move(set),std::move(set_point),numThreads,defaultHosts(nParties),"localhost",PORT);
}

void pmpsu(u64 myIdx,u64 nParties,u64 setSize,std::vector<block> set, std::vector<EC_POINT*> set_point,u64 numThreads,const std::vector<std::string>& hosts,const std::string& listenHost,u32 basePort){
    // =========================================================================================

    // Parameters and initialization 
    u64 tableSize = 1.27*setSize;

    // PRG
    oc::PRNG prng(_mm_set_epi32(19249, 4923, 234435, 1231));

    // Public hash function
    oc::RandomOracle hash64(16);


    // Offline
  
    // =========================================================================================
    std::vector<Socket> chl = connectParties(myIdx,nParties,hosts,listenHost,basePort);

    oc::Timer timer;
	timer.reset();
	timer.setTimePoint("start");

    // STEP 1: Key Agreement (simulated. no effect for the performance)
    // Initialize OpenSSL
    initialize_openssl();
    // Create a new EC group for the secp256r1 curve
    EC_GROUP* group = create_group(NID_X9_62_prime256v1);
    if (group == nullptr) {
        std::cerr << "Failed to create EC group for curve secp256r1 (NIST P-256)" << std::endl;
        return;
    }

    // Setup parameters
    ElGamalParams params = setup_elgamal(group);

    // Generate key pair (TODO: KEY SHARE)
    ElGamalKeyPair keypair = generate_keypair(params);
    std::pair<std::vector<BIGNUM*>, EC_POINT*> key_pair = generate_multi_keypair(params, nParties) ;
    
    timer.setTimePoint("keyGen");
    // =========================================================================================
    // STEP 2: ENC and  HASH

    // Enc(0) values are consumed by padding, rerandomization, and the final
    // shuffle/decrypt over all non-leader parties' padded batches.
    uint64_t numZero = std::max(2 * tableSize, (nParties - 1) * setSize * 2);
    std::vector<ElGamalCiphertext> encZeros = fasterEncZero(params, numZero, key_pair.second);
    // std::cout << "encZeros size: " << encZeros.size() << std::endl;
    timer.setTimePoint("enc(0)");

    // X_i || 0^lambda
    // Enc(X_i)
    std::vector<ElGamalCiphertext> encX(setSize);
    for(u64 i =0;i<setSize;i++){
        encX[i] = encrypt( params, key_pair.second, set_point[i], COMPRESSED);
    }
    timer.setTimePoint("enc(x)");
    // Encryptions for random
    std::vector<ElGamalCiphertext> random_ciphertexts = generate_random_ciphertexts(params, 2*tableSize);
    // std::cout << "random_ciphertexts size: " << random_ciphertexts.size() << std::endl;


    timer.setTimePoint("enc(r)");

    // pad zeros
    std::vector<ElGamalCiphertext> encPad = {encZeros.begin(),encZeros.begin()+encX.size()};
    encX.insert(encX.end(),encPad.begin(),encPad.end());
    
    // Hashes tabls
    // simple table
    SimpleTable simple;
    simple.init(1.27,setSize,3);
    for(u64 i = 0;i<setSize;i++){
        simple.insertItems(set[i]);
    }
    // timer.setTimePoint("simple");
    
    CuckooTable cuckoo;
    cuckoo.init(1.27,setSize,3);
    for(u64 i = 0;i<setSize;i++){
        cuckoo.insertItem(set[i],i);
    }
    timer.setTimePoint("hash");
    auto onlineStart = std::chrono::steady_clock::now();

    // =========================================================================================
    // STEP 3: 
    // mOT in parrallel
    std::vector<BitVector> choiceBits(nParties-1);
    std::vector<BitVector> duplicatedChoiceBits(nParties - 1);

    std::vector<std::thread> motThrds(nParties-1);
    for (u64 pIdx = 0; pIdx < motThrds.size(); ++pIdx)
    {
        motThrds[pIdx] = std::thread([&, pIdx]()
        {   
            if(myIdx >pIdx){
                // play as sspmt receiver 
                batch_sspmt_receiver(chl[pIdx],cuckoo,choiceBits[pIdx]);
                duplicatedChoiceBits[pIdx].resize(tableSize * 9);
                for (u64 i = 0; i < tableSize; ++i) {
                    for (u64 j = 0; j < 9; ++j) {
                        duplicatedChoiceBits[pIdx][i * 9 + j] = choiceBits[pIdx][i];
                    }
                }

                
            }
            else{
                // play as sspmt sender
                batch_sspmt_sender(chl[pIdx+1],simple,choiceBits[pIdx]);

               
            }
		});
    }


    for (u64 pIdx = 0; pIdx < motThrds.size(); ++pIdx){
        motThrds[pIdx].join();
    }
    
    timer.setTimePoint("sspmt");


    std::vector<std::thread> otThrds(nParties-1);
    for (u64 pIdx = 0; pIdx < otThrds.size(); ++pIdx)
    {
        otThrds[pIdx] = std::thread([&, pIdx]()
        {   
            if(myIdx >pIdx){
                
                // receive messages by OT
                IknpOtExtReceiver recver;
                // ot messages
                std::vector<block> otmessages(tableSize*9);
                // receive the message based on choiceBits
                oc::PRNG prng(sysRandomSeed());
                // receive messages
                // auto proto = recver.receiveChosen(duplicatedChoiceBits[pIdx],otmessages, prng, chl[pIdx]);
                macoro::sync_wait(recver.receiveChosen(duplicatedChoiceBits[pIdx],otmessages, prng, chl[pIdx]));
                // macoro::sync_wait(chl[pIdx].flush());
            }
            else{
               
                // send messages by OT
                IknpOtExtSender sender;
                // randomly assign the messages
                std::vector<std::array<block,2>> otmessages(tableSize*9);
                // TODO:serialization
                // // Generate a random message
                
                // for (u64 i = 0; i < tableSize; ++i) {
                //     oc::PRNG prng2(sysRandomSeed());
                //     prng2.get(otmessages[i].data(), otmessages[i].size());
                // }
                oc::PRNG prng(sysRandomSeed());
                // // send messages
                // auto proto = sender.sendChosen(otmessages, prng, chl[pIdx+1]);
                // coproto::sync_wait(chl[pIdx+1].send(otmessages));
                macoro::sync_wait(sender.sendChosen(otmessages, prng, chl[pIdx+1]));
                macoro::sync_wait(chl[pIdx+1].flush());
            }
		});
    }


    for (u64 pIdx = 0; pIdx < otThrds.size(); ++pIdx){
        otThrds[pIdx].join();
    }




    timer.setTimePoint("ot");

    // =========================================================================================
    // STEP 4: Ciphertext Generation
    // TODO: updated for Real OT messages.
    // for each bin so in total tableSize*2 ctx
    // rerandomization 
    for(u64 i = 0;i<random_ciphertexts.size();i++){
        random_ciphertexts[i] = rerand(params,encZeros[i],random_ciphertexts[i]);
    }
    
   
    std::vector<std::thread> mmThrds(nParties-1);
    for (u64 pIdx = 0; pIdx < mmThrds.size(); ++pIdx)
    {
        mmThrds[pIdx] = std::thread([&, pIdx]()
        {   
            if(myIdx >pIdx){
                std::vector<unsigned char> ctx_vec_recv(2*tableSize*66);

                coproto::sync_wait(chl[pIdx].recvResize(ctx_vec_recv));
            }
            else{
                std::vector<unsigned char> ctx_send = serialize_ciphertext_vector(params,random_ciphertexts,COMPRESSED);

                coproto::sync_wait(chl[pIdx+1].send(ctx_send));
            }
		});
    }


    for (u64 pIdx = 0; pIdx < mmThrds.size(); ++pIdx){
        mmThrds[pIdx].join();
    }

    // combine
    for(u64 i = 0; i<setSize; i++){
        // perform 2*(i-1) additions
        for(u64 j = 0; j <myIdx;j++){
            encX[i] = add_ctx(group, encX[i],encX[i]);
        }
    }

    std::vector<ElGamalCiphertext> dsCtx;
    if (myIdx == 0) {
        const u64 paddedSetSize = encX.size();
        constexpr u64 compressedCiphertextSize = 66;
        dsCtx.reserve((nParties - 1) * paddedSetSize);

        for (u64 pIdx = 1; pIdx < nParties; ++pIdx) {
            std::vector<unsigned char> ctx_vec_recv;
            coproto::sync_wait(chl[pIdx].recvResize(ctx_vec_recv));

            if (ctx_vec_recv.size() % compressedCiphertextSize != 0) {
                throw std::runtime_error("received malformed ciphertext batch");
            }

            u64 cipherCount = ctx_vec_recv.size() / compressedCiphertextSize;
            if (cipherCount != paddedSetSize) {
                throw std::runtime_error("received ciphertext batch with unexpected size");
            }

            std::vector<ElGamalCiphertext> peerCtx =
                deserialize_ciphertext_vector(params, ctx_vec_recv, COMPRESSED, cipherCount);
            dsCtx.insert(dsCtx.end(), peerCtx.begin(), peerCtx.end());
        }
    } else {
        std::vector<unsigned char> ctx_send = serialize_ciphertext_vector(params, encX, COMPRESSED);
        coproto::sync_wait(chl[0].send(ctx_send));
    }

    timer.setTimePoint("m & m");

    // =========================================================================================
    // STEP 5: Decrypt & Shuffle

    std::vector<ElGamalCiphertext>& odsCtx = myIdx == 0 ? dsCtx : encX;
    ods(myIdx, nParties, nParties, chl, setSize*2, params, odsCtx, encZeros, keypair.private_key, numThreads);
    timer.setTimePoint("d & s");
    timer.setTimePoint("end");
    auto onlineEnd = std::chrono::steady_clock::now();
    double onlineMs = std::chrono::duration<double, std::milli>(onlineEnd - onlineStart).count();

    // =========================================================================================
    // STEP 6: Union computation

    u64 sentBytes = 0;
    u64 receivedBytes = 0;
    for (u32 i = 0; i < chl.size(); ++i){
        if(i!=myIdx){
            sentBytes += chl[i].bytesSent();
            receivedBytes += chl[i].bytesReceived();
        }
    }


    std::mutex aaa;

    if(myIdx == 0) {
        std::cout<<timer<<std::endl;
    }
    std::cout << "P"<<myIdx<<": online-only time = " << onlineMs << " ms" << std::endl;
    std::cout << "P"<<myIdx<<": communication sent bytes = " << sentBytes << std::endl;
    std::cout << "P"<<myIdx<<": communication received bytes = " << receivedBytes << std::endl;
    std::cout << "P"<<myIdx<<": communication cost = "
              << static_cast<double>(sentBytes + receivedBytes) / 1024 / 1024
              << " MB" << std::endl;


    std::lock_guard<std::mutex> lock(aaa);    



}



void pmpsu_test(u64 nParties,u64 setSize,u64 numThreads){
    std::vector<std::vector<block>> sets (nParties,std::vector<block>(setSize));

    printRunHeader(nParties,setSize);

    //sets generation
    for(u64 i = 0;i<nParties;i++){
        sets[i] = makeTestSet(i,setSize);
    }

    std::vector<EC_POINT*> set_point = makeTestPoints(setSize);



    // thread
    std::vector<std::thread> pThrds(nParties);
    for (u64 pIdx = 0; pIdx < pThrds.size(); ++pIdx)
    {
        pThrds[pIdx] = std::thread([&, pIdx]()
        {   
            pmpsu(pIdx, nParties, setSize, sets[pIdx],set_point, numThreads);
		});
    }

    for (u64 pIdx = 0; pIdx < pThrds.size(); ++pIdx){
        pThrds[pIdx].join();
    }
    
    return;
}

void pmpsu_party_test(u64 myIdx,u64 nParties,u64 setSize,u64 numThreads,const std::vector<std::string>& hosts,const std::string& listenHost,u32 basePort,u64 smallPartySetSize){
    printRunHeader(nParties,setSize);
    std::cout << "Party id:" << myIdx << std::endl;

    std::vector<block> set = makeTestSet(myIdx,setSize,smallPartySetSize);
    std::vector<EC_POINT*> set_point = makeTestPoints(setSize);

    pmpsu(myIdx,nParties,setSize,set,set_point,numThreads,hosts,listenHost,basePort);
}
