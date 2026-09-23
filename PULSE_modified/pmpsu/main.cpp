#include "batch_sspmt.h"
#include <fstream>
#include <iostream>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>
#include "ec_curve.h"
#include "pmpsu.h"
#include "pds.h"

namespace {

void usage(const char* program)
{
    std::cerr
        << "Usage:\n"
        << "  " << program << " [num party] [num element] [num threads=4]\n"
        << "  " << program << " --party-id ID --num-parties N --num-elements M [--threads T]\n"
        << "      [--hosts h0,h1,... | --host-file hosts.txt] [--listen-host 0.0.0.0]\n"
        << "      [--base-port 1212] [--small-party-elements Msmall]\n";
}

std::string trim(const std::string& value)
{
    const auto begin = value.find_first_not_of(" \t\r\n");
    if (begin == std::string::npos) {
        return "";
    }
    const auto end = value.find_last_not_of(" \t\r\n");
    return value.substr(begin, end - begin + 1);
}

std::vector<std::string> splitHosts(const std::string& value)
{
    std::vector<std::string> hosts;
    std::stringstream ss(value);
    std::string item;
    while (std::getline(ss, item, ',')) {
        item = trim(item);
        if (!item.empty()) {
            hosts.push_back(item);
        }
    }
    return hosts;
}

std::vector<std::string> readHosts(const std::string& path)
{
    std::ifstream input(path);
    if (!input) {
        throw std::runtime_error("failed to open host file: " + path);
    }

    std::vector<std::string> hosts;
    std::string line;
    while (std::getline(input, line)) {
        auto comment = line.find('#');
        if (comment != std::string::npos) {
            line = line.substr(0, comment);
        }
        line = trim(line);
        if (!line.empty()) {
            hosts.push_back(line);
        }
    }
    return hosts;
}

u64 parseU64(const std::string& value,const std::string& name)
{
    size_t pos = 0;
    u64 parsed = std::stoull(value, &pos);
    if (pos != value.size()) {
        throw std::runtime_error("invalid integer for " + name + ": " + value);
    }
    return parsed;
}

std::string requireValue(int& idx,int argc,char** argv,const std::string& flag)
{
    if (idx + 1 >= argc) {
        throw std::runtime_error("missing value for " + flag);
    }
    return argv[++idx];
}

}

int main(int argc, char** argv){
    try {
        if (argc == 2 && std::string(argv[1]) == "--help") {
            usage(argv[0]);
            return 0;
        }

        if (argc >= 3 && argv[1][0] != '-') {
            if (argc > 4) {
                usage(argv[0]);
                return 1;
            }

            u64 nParties = parseU64(argv[1], "num party");
            u64 setSize = parseU64(argv[2], "num element");
            u64 numThreads = argc == 4 ? parseU64(argv[3], "num threads") : 4;

            pmpsu_test(nParties,setSize,numThreads);
            return 0;
        }

        u64 myIdx = 0;
        u64 nParties = 0;
        u64 setSize = 0;
        u64 numThreads = 4;
        u64 smallPartySetSize = 0;
        u32 basePort = PORT;
        bool havePartyId = false;
        bool haveNumParties = false;
        bool haveSetSize = false;
        std::string listenHost = "0.0.0.0";
        std::vector<std::string> hosts;

        for (int i = 1; i < argc; ++i) {
            std::string arg = argv[i];
            if (arg == "--party-id") {
                myIdx = parseU64(requireValue(i, argc, argv, arg), arg);
                havePartyId = true;
            } else if (arg == "--num-parties") {
                nParties = parseU64(requireValue(i, argc, argv, arg), arg);
                haveNumParties = true;
            } else if (arg == "--num-elements") {
                setSize = parseU64(requireValue(i, argc, argv, arg), arg);
                haveSetSize = true;
            } else if (arg == "--small-party-elements") {
                smallPartySetSize = parseU64(requireValue(i, argc, argv, arg), arg);
            } else if (arg == "--threads") {
                numThreads = parseU64(requireValue(i, argc, argv, arg), arg);
            } else if (arg == "--hosts") {
                hosts = splitHosts(requireValue(i, argc, argv, arg));
            } else if (arg == "--host-file") {
                hosts = readHosts(requireValue(i, argc, argv, arg));
            } else if (arg == "--listen-host") {
                listenHost = requireValue(i, argc, argv, arg);
            } else if (arg == "--base-port") {
                basePort = static_cast<u32>(parseU64(requireValue(i, argc, argv, arg), arg));
            } else {
                throw std::runtime_error("unknown argument: " + arg);
            }
        }

        if (!havePartyId || !haveNumParties || !haveSetSize) {
            usage(argv[0]);
            return 1;
        }
        if (myIdx >= nParties) {
            throw std::runtime_error("party id must be smaller than number of parties");
        }
        if (hosts.empty()) {
            hosts.assign(nParties, "localhost");
        }
        if (hosts.size() < nParties) {
            throw std::runtime_error("host list must contain at least one host per party");
        }

        pmpsu_party_test(myIdx,nParties,setSize,numThreads,hosts,listenHost,basePort,smallPartySetSize);
        return 0;
    } catch (const std::exception& e) {
        std::cerr << "error: " << e.what() << std::endl;
        return 1;
    }

}
