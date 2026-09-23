#include "pds.h"


// Define a global mutex to control access to std::cout
std::mutex coutMutex;


void ods(u64 myIdx,u64 nParties,u64 nInputs, std::vector<Socket> chl,u64 setSize, ElGamalParams params, std::vector<ElGamalCiphertext> &ctx, std::vector<ElGamalCiphertext> &encZeros,BIGNUM* private_key, u64 numThreads){

// void decrypt_and_shuffle(u64 myIdx,u64 nParties,u64 setSize,std::vector<unsigned char> points_message,std::vector<Socket> chl, ElGamalKeyPair keypair,ElGamalParams params,std::vector<ElGamalCiphertext> zero_ciphertexts){
    oc::PRNG prng(sysRandomSeed());

    
    //=========================================================================================

    // 1. shuffle in sequenctially
    if(myIdx == 0){

        for(u64 i = 0; i<ctx.size();i++){
            ctx[i] = rerand(params,encZeros[i],ctx[i]);
        }

        // 1. shuffle in sequenctially
        // TODO:shuffle
        // permute-in-turn
        std::vector<unsigned char> ctx_send = serialize_ciphertext_vector(params,ctx,COMPRESSED);

        coproto::sync_wait(chl[myIdx+1].send(ctx_send));

        // std::vector<unsigned char> points_message_recv((nParties-1)*setSize*66);
        std::vector<unsigned char> ctx_vec_recv((nParties-1)*setSize*66);

        coproto::sync_wait(chl[nParties-1].recvResize(ctx_vec_recv));

        ctx = deserialize_ciphertext_vector(params, ctx_vec_recv,COMPRESSED,(nParties-1)*setSize);

        // 2. decrypt in parallel
        // Prepare C1

        std::vector<unsigned char> c1_message_send(0);
        for(u64 i = 0;i<ctx.size();i++){
            // std::cout<<i<<std::endl;
            EC_POINT *c1 = ctx[i].C1;
            // std::cout<<i<<" "<<c1<<std::endl;

            std::vector<unsigned char> serialized_point = ec_point_to_octet_string(params.group, c1,COMPRESSED);
            // std::cout<<i<<std::endl;

            c1_message_send.insert(c1_message_send.end(),serialized_point.begin(),serialized_point.end());
        }



        std::vector<std::vector<EC_POINT*>> c1_sks(nParties,std::vector<EC_POINT*>((nParties-1)*setSize));
//         // thread to prepare c1_sk for decryption
        std::vector<std::thread> pThrds_d(nParties);
        for (u64 pIdx = 0; pIdx < pThrds_d.size(); ++pIdx)
        {
            pThrds_d[pIdx] = std::thread([&, pIdx]()
            {   
                if(pIdx == 0){
                    // computes p1 decrypt parts
                    for(u64 i = 0;i<(nParties-1)*setSize;i++){
                        std::vector<unsigned char> c1_serialized = {c1_message_send.begin()+33*i,c1_message_send.begin()+33*(i+1)};
                        EC_POINT *c1 = octet_string_to_ec_point(params.group, c1_serialized);
                        c1_sks[0][i] = EC_POINT_new(params.group);
                        EC_POINT_mul(params.group, c1_sks[0][i], NULL, c1, private_key, NULL);
                        EC_POINT_invert(params.group, c1_sks[0][i], NULL);

                    }

                }else{
                    // Send c1 to p_i
                    coproto::sync_wait(chl[pIdx].send(c1_message_send));
                
                    // Recv c1_sk from p_i
                    std::vector<unsigned char> c1_message_recv((nParties-1)*setSize*33);
                    coproto::sync_wait(chl[pIdx].recvResize(c1_message_recv));

                    // Parse
                    for(u64 i = 0;i<(nParties-1)*setSize;i++){
                        std::vector<unsigned char> c1_sk_serialized = {c1_message_recv.begin()+33*i,c1_message_recv.begin()+33*(i+1)};
                        c1_sks[pIdx][i] = octet_string_to_ec_point(params.group, c1_sk_serialized);
                    }
                }
            });
        }

        for (u64 pIdx = 0; pIdx < pThrds_d.size(); ++pIdx){
            pThrds_d[pIdx].join();
        }

        // Decryption
        std::vector<EC_POINT*> decrypted_points ((nParties-1)*setSize); 
        for(u64 i = 0;i<(nParties-1)*setSize;i++){
            EC_POINT *c1_sk= c1_sks[0][i];
            for(u64 j = 1;j<nParties;j++){
                EC_POINT_add(params.group, c1_sk, c1_sk, c1_sks[j][i], NULL);
            }
            EC_POINT_add(params.group, ctx[i].C2, ctx[i].C2, c1_sk, NULL);            
            decrypted_points[i] = ctx[i].C2;
        }


    }else {
        
        // // 1. shuffle in sequenctially        

        // recv ctx from p_i-1
        std::vector<unsigned char> ctx_vec_recv((nParties-1)*setSize*66);
        coproto::sync_wait(chl[myIdx-1].recv(ctx_vec_recv));

        // re rand
        // todo; shuffle
        std::vector<ElGamalCiphertext> ctx = deserialize_ciphertext_vector(params,ctx_vec_recv,COMPRESSED,(nParties-1)*setSize);

        
        for(int i = 0;i<ctx.size();i++){
            ctx[i] = rerand(params,encZeros[i],ctx[i]);
        }
        
        std::vector<unsigned char>ctx_vec_send = serialize_ciphertext_vector(params, ctx, COMPRESSED);

        coproto::sync_wait(chl[(myIdx+1)%nParties].send(ctx_vec_send));


        // 2. decrypt in parallel
        std::vector<unsigned char> c1_message_recv((nParties-1)*setSize*33);
        coproto::sync_wait(chl[0].recvResize(c1_message_recv));
        std::vector<unsigned char> c1_message_send;
        // computes p1 decrypt parts
        for(u64 i = 0;i<(nParties-1)*setSize;i++){
            std::vector<unsigned char> c1_serialized = {c1_message_recv.begin()+33*i,c1_message_recv.begin()+33*(i+1)};
            EC_POINT *c1 = octet_string_to_ec_point(params.group, c1_serialized);
            EC_POINT *c1_sk = EC_POINT_new(params.group);
            EC_POINT_mul(params.group, c1_sk, NULL, c1, private_key, NULL);
            EC_POINT_invert(params.group, c1_sk, NULL);
            std::vector<unsigned char> c1_message = ec_point_to_octet_string(params.group, c1_sk,COMPRESSED);
            c1_message_send.insert(c1_message_send.end(),c1_message.begin(),c1_message.end());
        }
        coproto::sync_wait(chl[0].send(c1_message_send));

    }

    double comm = 0;
    for (u32 i = 0; i < chl.size(); ++i){
        if(i!=myIdx){
            comm += chl[i].bytesSent() + chl[i].bytesReceived();
        }
    }
    std::cout << "P"<<myIdx<<": communication cost = " << comm / 1024 / 1024 << " MB" << std::endl;
}



void oldds(u64 myIdx,u64 nParties,u64 nInputs, std::vector<Socket> chl,u64 setSize, ElGamalParams params, std::vector<ElGamalCiphertext> &ctx, std::vector<ElGamalCiphertext> &encZeros,BIGNUM* private_key, u64 numThreads){
    oc::PRNG prng(sysRandomSeed());    
    //=========================================================================================

    // 1. shuffle in sequenctially
    if(myIdx == 0){
        EC_POINT* public_key;
        for(int i = 0;i<ctx.size();i++){
            ctx[i] =  partial_decrypt(params, ctx[i], private_key);

            ElGamalCiphertext encZero;
            BIGNUM* k = BN_new();
            
            if (k == nullptr) {
                handleErrors();
            }
    
            if (BN_rand(k, 256, BN_RAND_TOP_ONE, BN_RAND_BOTTOM_ANY) != 1) {
                handleErrors();
            }

            encZero.C1 = multiply_point(params.group, EC_GROUP_get0_generator(params.group), k);
            encZero.C2 = multiply_point(params.group, public_key, k);
            
            BN_free(k);

            ctx[i] = rerand(params,encZero,ctx[i]);
        }

        std::vector<unsigned char> ctx_send = serialize_ciphertext_vector(params,ctx,COMPRESSED);

        coproto::sync_wait(chl[myIdx+1].send(ctx_send));

        std::vector<unsigned char> ctx_vec_recv((nParties-1)*setSize*66);

        coproto::sync_wait(chl[nParties-1].recvResize(ctx_vec_recv));

        ctx = deserialize_ciphertext_vector(params, ctx_vec_recv,COMPRESSED,(nParties-1)*setSize);

        std::vector<EC_POINT*> setU(0);

        for(int i = 0;i<ctx.size();i++){
            setU.push_back(decrypt(params, private_key, ctx[i]));
        }


    }else {
        
        // recv ctx from p_i-1
        std::vector<unsigned char> ctx_vec_recv((nParties-1)*setSize*66);

        coproto::sync_wait(chl[myIdx-1].recv(ctx_vec_recv));

        // re rand
        // todo; shuffle
        std::vector<ElGamalCiphertext> ctx = deserialize_ciphertext_vector(params,ctx_vec_recv,COMPRESSED,(nParties-1)*setSize);
        // todo
        EC_POINT* public_key;
        
        for(int i = 0;i<ctx.size();i++){
            ctx[i] =  partial_decrypt(params, ctx[i], private_key);

            ElGamalCiphertext encZero;
            BIGNUM* k = BN_new();
            
            if (k == nullptr) {
                handleErrors();
            }
    
            if (BN_rand(k, 256, BN_RAND_TOP_ONE, BN_RAND_BOTTOM_ANY) != 1) {
                handleErrors();
            }

            encZero.C1 = multiply_point(params.group, EC_GROUP_get0_generator(params.group), k);
            encZero.C2 = multiply_point(params.group, public_key, k);
            
            BN_free(k);

            ctx[i] = rerand(params,encZero,ctx[i]);
        }
        
        std::vector<unsigned char>ctx_vec_send = serialize_ciphertext_vector(params, ctx, COMPRESSED);

        coproto::sync_wait(chl[(myIdx+1)%nParties].send(ctx_vec_send));

    }

    double comm = 0;
    for (u32 i = 0; i < chl.size(); ++i){
        if(i!=myIdx){
            comm += chl[i].bytesSent() + chl[i].bytesReceived();
        }
    }
    std::cout << "P"<<myIdx<<": communication cost = " << comm / 1024 / 1024 << " MB" << std::endl;
}

    

void pds_test(u64 nParties,u64 setSize,u64 nInputs){
    // u64 nInputs = nParties-1;
    // u64 tableSize = setSize*1.27;
    u64 numThreads = 4;
    oc::PRNG prng(sysRandomSeed());
    
    std::cout << "================================================" << std::endl;
    std::cout<<"Number of parties:"<< nParties << std::endl;
    std::cout<<"Size of input set:"<< setSize << std::endl;
    std::cout << "================================================" << std::endl;
    // enc(x) || enc(0)
    setSize = setSize*2;
    std::vector<block> set(setSize);
    std::vector<std::vector<block>> sets (nParties,std::vector<block>(setSize));

    //sets generation
    for(u64 i = 0;i<nParties;i++){
        oc::PRNG prng_same(oc::toBlock(12138));
        oc::PRNG prng_diff(oc::toBlock(12138+i));
        for (u32 j = 0; j < setSize; j++){
            if(j<setSize/2){
                sets[i][j] = prng_same.get<block>();
            }
            else{
                oc::PRNG prng_diff(sysRandomSeed());
                sets[i][j] = prng_diff.get<block>();
            }
        }
    }

    // Create a new EC group for the secp256r1 curve
    EC_GROUP* group = create_group(NID_X9_62_prime256v1);
    if (group == nullptr) {
        std::cerr << "Failed to create EC group for curve secp256r1 (NIST P-256)" << std::endl;
        return;
    }

    // Setup parameters
    ElGamalParams params = setup_elgamal(group);

    // Generate key pair
    // ElGamalKeyPair keypair = generate_keypair(params);
    auto [priv_keys, aggregate_pub_key] = generate_multi_keypair(params, nParties);
    std::vector<BIGNUM*> sks = priv_keys;

    // Prepare a test message
    std::vector<EC_POINT*> set_point(setSize);
    std::vector<ElGamalCiphertext> ciphertexts(setSize);
    for (u32 j = 0; j < setSize; j++) {
        // Step 1: Generate a random elliptic curve point as the message
        set_point[j] = EC_POINT_new(params.group);
        if (set_point[j] == nullptr) {
            handleErrors();
        }

        // Generate a random scalar for the message
        BIGNUM* random_scalar = BN_new();
        if (random_scalar == nullptr) {
            handleErrors();
        }

        if (BN_rand(random_scalar, 256, BN_RAND_TOP_ONE, BN_RAND_BOTTOM_ANY) != 1) {
            handleErrors();
        }

        // Compute the message point: random_scalar * generator
        if (EC_POINT_mul(params.group, set_point[j], random_scalar, NULL, NULL, NULL) != 1) {
            handleErrors();
        }

        // Free the random scalar after use
        BN_free(random_scalar);

        // Step 2: Encrypt the message using the aggregate public key
        ciphertexts[j] = encrypt(params, aggregate_pub_key, set_point[j], COMPRESSED);
    }

    std::vector<ElGamalCiphertext> ctx(0);
    for(int i = 1;i<nParties;i++){
        ctx.insert(ctx.end(),ciphertexts.begin(),ciphertexts.end());
    }


    // enc zeros
    oc::Timer timer;
	timer.reset();
	timer.setTimePoint("start");
    std::vector<ElGamalCiphertext> encZeros = fasterEncZero(params, (nParties-1)*setSize, aggregate_pub_key);
	timer.setTimePoint("enc_enc_zeros");
    std::cout<<timer<<std::endl;

    
    oc::Timer timer1;
	timer1.reset();
	timer1.setTimePoint("start");

    // thread
    std::vector<std::thread> pThrds(nParties);
    for (u64 pIdx = 0; pIdx < pThrds.size(); ++pIdx)
    {
        pThrds[pIdx] = std::thread([&, pIdx]()
        {   
            // connect
            std::vector<Socket> chl(nParties);
            for (u32 i = 0; i < nParties; ++i){
                // PORT + senderId * 100 + receiverId
                if (i < pIdx){
                    chl[i] = coproto::asioConnect("localhost:" + std::to_string(PORT + pIdx * 100 + i), true);
                } else if (i > pIdx){
                    chl[i] = coproto::asioConnect("localhost:" + std::to_string(PORT + i * 100 + pIdx), false);
                }
            }

            ods(pIdx, nParties, nInputs,chl, setSize, params, ctx, encZeros, sks[pIdx], numThreads);
            // oldds(pIdx, nParties, nInputs,chl, setSize, params, ctx, encZeros, sks[pIdx], numThreads);

            		});
    }

    for (u64 pIdx = 0; pIdx < pThrds.size(); ++pIdx){
        pThrds[pIdx].join();
    }
    
    timer1.setTimePoint("ds");

    std::cout<<timer1<<std::endl;

    return;
}