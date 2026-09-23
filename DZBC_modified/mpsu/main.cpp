
/** @file
*****************************************************************************
This is an implementation of multi-party private set union (MPSU) based on batch ssPMT and mssROT.

Reference implementation for the SK-MPSU protocol described at
<https://eprint.iacr.org/2024/1146>.
*****************************************************************************/

#include <algorithm>
#include <optional>
#include "../offlineGen/TripleGen.h"
#include "../offlineGen/VoleGen.h"
#include "../offlineGen/RotGen.h"
#include "../shuffle/ShareCorrelationGen.h"
#include "mpsu.h"


void SKMPSU_test(u32 idx, u32 numElements, u32 numParties, u32 numThreads,
                 const NetworkConfig& network, u32 smallPartyElements){
    
    oc::CuckooParam params = oc::CuckooIndex<>::selectParams(numElements, ssp, 0, 3);
    u32 numBins = params.numBins();    
    // generate share correlation
    ShareCorrelation sc(numParties, (numParties - 1) * numBins);  
    
    if (!sc.exist(idx)){
        return;
    }
    std::vector<block> set(numElements);

    // In unbalanced benchmark mode, the protocol still pads every party to
    // numElements.  P0 owns numElements logical items; every other party owns
    // smallPartyElements new items and pads with distinct values already in
    // P0's set, so padding does not change the logical union.
    if (smallPartyElements > numElements) {
        throw std::runtime_error("small-party element count exceeds padded set size");
    }
    for (u32 i = 0; i < numElements; i++){
        if (smallPartyElements < numElements && idx > 0) {
            const u32 padding = numElements - smallPartyElements;
            if (i < padding) {
                set[i] = oc::toBlock(i + 2);
            } else {
                set[i] = oc::toBlock(numElements + (idx - 1) * smallPartyElements + (i - padding) + 2);
            }
        } else {
            set[i] = oc::toBlock(idx + i + 2);
        }
    }

    if (idx == 0){
        std::vector<block> out;
        out = MPSUParty(idx, numParties, numElements, set, network, numThreads);
        u32 UNION_CARDINALITY = smallPartyElements < numElements
            ? numElements + (numParties - 1) * smallPartyElements
            : numElements + numParties - 1;
        if(UNION_CARDINALITY == out.size()){
            std::cout << "Success!  union size: " << out.size() << std::endl;
        }
        else
        {
            std::cout << "Failure!  ideal union size: " << UNION_CARDINALITY << std::endl;
            std::cout << "Failure!  real union size: " << out.size() << std::endl;
        }
    } else {
        MPSUParty(idx, numParties, numElements, set, network, numThreads);
    }
    sc.release();
    return ;
}




int main(int agrc, char** argv){
    
    CLP cmd;
    cmd.parse(agrc, argv);
    u32 nn = cmd.getOr("nn", 14);
    u32 n = cmd.getOr("n", 1ull << nn);
    u32 k = cmd.getOr("k", 3);
    u32 nt = cmd.getOr("nt", 1);
    u32 un = cmd.getOr("un", n);
    u32 idx = cmd.getOr("r", -1);

    bool psuTest = cmd.isSet("psu");
    bool scGen = cmd.isSet("genSC");
    bool preGen = cmd.isSet("preGen");
    bool help = cmd.isSet("h");   

    if (help){
    	
        std::cout << "protocols" << std::endl;
        std::cout << "    -genSC:       generate share correlation" << std::endl;
        std::cout << "    -preGen:      generate vole, boolean triples and random OT" << std::endl;        
        std::cout << "    -psu:         multi-party private set union" << std::endl;
        std::cout << "parameters" << std::endl;
        std::cout << "    -n:           number of elements in each set, default 1024" << std::endl;
        std::cout << "    -nn:          logarithm of the number of elements in each set, default 10" << std::endl;
        std::cout << "    -k:           number of parties, default 3" << std::endl;
        std::cout << "    -nt:          number of threads, default 1" << std::endl;
        std::cout << "    -un:          logical elements for each non-P0 party; pads to -n" << std::endl;
        std::cout << "    -r:           index of party" << std::endl;
        std::cout << "    -hosts:       comma-separated party hosts, in party-index order (default: localhost for all)" << std::endl;
        std::cout << "    -bind:        local listen address (default: 0.0.0.0)" << std::endl;
        std::cout << "    -port:        base TCP port (default: 1212)" << std::endl;
        return 0;
    }    

    if ((idx >= k || idx < 0) && !scGen){
        std::cout << "wrong idx of party, please use -h to print help information" << std::endl;
        return 0;
    }


    if (scGen){
        std::cout << "generate sc begin" << std::endl;
    	oc::CuckooParam params = oc::CuckooIndex<>::selectParams(n, ssp, 0, 3);
    	u32 numBins = params.numBins();         
        ShareCorrelation sc(k, (k - 1) * numBins);
        sc.generate();
        sc.writeToFile();
        sc.release();
        std::cout << "generate sc done" << std::endl;
        return 0;
    }

    std::optional<NetworkConfig> network;
    try {
        network.emplace(k,
            cmd.getOr("hosts", std::string()),
            cmd.getOr("port", NetworkConfig::DefaultBasePort),
            cmd.getOr("bind", std::string("0.0.0.0")));
    } catch (const std::exception& e) {
        std::cerr << "network configuration error: " << e.what() << std::endl;
        return 1;
    }

    if (preGen){
        std::vector<double> comm(4);
        std::vector<double> timer(4);
        voleGenParty(idx, k, nn, nt, comm[0], timer[0], *network);
        rotGenParty(idx, k, nn, nt, comm[1], timer[1], *network);
        tripleGenParty(idx, k, nn, nt, comm[2], timer[2], *network);
        comm[3] = comm[0] + comm[1] + comm[2];
        timer[3] = timer[0] + timer[1] + timer[2];
        if(idx == 0)
        {
            std::cout<< " " << std::endl;
            std::cout<< "P1 offline preGen time cost = " << std::fixed << std::setprecision(3) << timer[3]/1000.0 << " s"  << std::endl;
            std::cout << "P1 offline preGen communication cost = "<< std::fixed << std::setprecision(3)  << comm[3] / 1024 / 1024 << " MB" << std::endl;
            std::cout<< " " << std::endl;
        }
    }
    else if(psuTest){
        SKMPSU_test(idx, n, k, nt, *network, un);
    }
    else {
        std::cout << "no protocol chosen, please use -h to print help information" << std::endl;
    }
    return 0;
}
