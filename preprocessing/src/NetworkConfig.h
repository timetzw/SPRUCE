#pragma once

#include <algorithm>
#include <cctype>
#include <cstdint>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

// Full-mesh layout for pairwise OLE. For each unordered pair the higher-index
// party listens on basePort + 100*hi + lo and the lower-index party connects.
// This mirrors DZBC_modified/common/NetworkConfig.h so the same firewall rules
// apply; only the default base port differs.
class NetworkConfig {
public:
    static constexpr std::uint32_t DefaultBasePort = 27000;

    NetworkConfig(std::uint32_t numParties, const std::string& hostList,
                  std::uint32_t basePort, const std::string& bindHost)
        : mHosts(parseHosts(hostList)), mBindHost(bindHost), mBasePort(basePort)
    {
        if (numParties < 2) throw std::invalid_argument("-n must be at least 2");
        if (mHosts.empty()) mHosts.assign(numParties, "localhost");
        if (mHosts.size() != numParties)
            throw std::invalid_argument("-hosts must contain exactly " + std::to_string(numParties) + " entries");
        for (const auto& h : mHosts)
            if (h.find(':') != std::string::npos)
                throw std::invalid_argument("IPv6 literals are not supported by the coproto endpoint parser");
        if (std::uint64_t(mBasePort) + std::uint64_t(numParties - 1) * 100 + numParties > 65535)
            throw std::invalid_argument("party count and -port produce a port above 65535");
    }

    bool isServer(std::uint32_t me, std::uint32_t peer) const { return me > peer; }

    std::string endpoint(std::uint32_t me, std::uint32_t peer) const
    {
        const auto hi = std::max(me, peer), lo = std::min(me, peer);
        const auto port = mBasePort + hi * 100 + lo;
        const auto& host = isServer(me, peer) ? mBindHost : mHosts[hi];
        return host + ":" + std::to_string(port);
    }

private:
    static std::vector<std::string> parseHosts(const std::string& value)
    {
        std::vector<std::string> out;
        if (value.empty()) return out;
        std::stringstream in(value);
        std::string h;
        while (std::getline(in, h, ',')) {
            h.erase(h.begin(), std::find_if(h.begin(), h.end(), [](unsigned char c) { return !std::isspace(c); }));
            h.erase(std::find_if(h.rbegin(), h.rend(), [](unsigned char c) { return !std::isspace(c); }).base(), h.end());
            if (h.empty()) throw std::invalid_argument("-hosts contains an empty entry");
            out.push_back(h);
        }
        return out;
    }

    std::vector<std::string> mHosts;
    std::string mBindHost;
    std::uint32_t mBasePort;
};
