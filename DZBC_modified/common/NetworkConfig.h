#pragma once

#include <algorithm>
#include <cctype>
#include <cstdint>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

// Network layout shared by the SK- and PK-MPSU executables.
// For each pair, the higher-index party listens and the lower-index party
// connects to it. This means each party only needs inbound ports for peers
// whose indices are smaller than its own.
class NetworkConfig {
public:
    static constexpr std::uint32_t DefaultBasePort = 1212;

    NetworkConfig(std::uint32_t numParties,
                  const std::string& hostList = "",
                  std::uint32_t basePort = DefaultBasePort,
                  const std::string& bindHost = "0.0.0.0")
        : mHosts(parseHosts(hostList)), mBindHost(bindHost), mBasePort(basePort)
    {
        if (numParties < 2) {
            throw std::invalid_argument("-k must be at least 2");
        }
        if (mHosts.empty()) {
            mHosts.assign(numParties, "localhost");
        }
        if (mHosts.size() != numParties) {
            throw std::invalid_argument("-hosts must contain exactly " +
                                        std::to_string(numParties) +
                                        " comma-separated entries");
        }
        if (mBindHost.empty()) {
            throw std::invalid_argument("-bind must not be empty");
        }
        formatHost(mBindHost);
        for (const auto& host : mHosts) formatHost(host);
        const std::uint64_t largestPort = static_cast<std::uint64_t>(mBasePort) +
                                          static_cast<std::uint64_t>(numParties - 1) * 100 +
                                          numParties - 2;
        if (largestPort > 65535) {
            throw std::invalid_argument("party count and -port produce a port above 65535");
        }
    }

    bool isServer(std::uint32_t myIdx, std::uint32_t peerIdx) const
    {
        return myIdx > peerIdx;
    }

    std::string endpoint(std::uint32_t myIdx, std::uint32_t peerIdx) const
    {
        if (myIdx >= mHosts.size() || peerIdx >= mHosts.size() || myIdx == peerIdx) {
            throw std::out_of_range("invalid party index for network endpoint");
        }
        const auto serverIdx = std::max(myIdx, peerIdx);
        const auto clientIdx = std::min(myIdx, peerIdx);
        const auto port = mBasePort + serverIdx * 100 + clientIdx;
        const auto& host = isServer(myIdx, peerIdx) ? mBindHost : mHosts[serverIdx];
        return formatHost(host) + ":" + std::to_string(port);
    }

private:
    static std::vector<std::string> parseHosts(const std::string& value)
    {
        std::vector<std::string> result;
        if (value.empty()) return result;

        std::stringstream input(value);
        std::string host;
        while (std::getline(input, host, ',')) {
            host.erase(host.begin(), std::find_if(host.begin(), host.end(), [](unsigned char c) {
                return !std::isspace(c);
            }));
            host.erase(std::find_if(host.rbegin(), host.rend(), [](unsigned char c) {
                return !std::isspace(c);
            }).base(), host.end());
            if (host.empty()) {
                throw std::invalid_argument("-hosts contains an empty entry");
            }
            result.push_back(host);
        }
        return result;
    }

    static std::string formatHost(const std::string& host)
    {
        // The coproto version used by this project splits endpoints at the
        // first colon, so its address parser does not support IPv6 literals.
        if (host.find(':') != std::string::npos) {
            throw std::invalid_argument("IPv6 literals are not supported by this coproto endpoint parser");
        }
        return host;
    }

    std::vector<std::string> mHosts;
    std::string mBindHost;
    std::uint32_t mBasePort;
};
