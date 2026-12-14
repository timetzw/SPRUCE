#!/usr/bin/env bash
# Install the system packages and Go toolchain needed to build this repository.
# Tested on Ubuntu 24.04 LTS (amd64). Requires sudo for apt.
set -euo pipefail
GO_VERSION="${GO_VERSION:-1.25.7}"

sudo apt-get update
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y \
	build-essential gcc g++ git make cmake python3 libssl-dev libomp-dev libtool \
	autoconf automake openssl curl bzip2 ca-certificates binutils iproute2 util-linux

if command -v go >/dev/null && go version | grep -qE 'go1\.(2[5-9]|[3-9][0-9])'; then
	echo "Go already available: $(go version)"
else
	# The go.mod pins go 1.25.7: an older `go` downloads it automatically
	# (GOTOOLCHAIN=auto) if it is >= 1.21. Otherwise install it here.
	if command -v go >/dev/null && go version | grep -qE 'go1\.(2[1-9])'; then
		echo "Go $(go version) will fetch go${GO_VERSION} automatically on first build."
	else
		curl -sfL -o /tmp/go.tgz "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz"
		sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf /tmp/go.tgz
		echo 'Add Go to PATH:  export PATH=/usr/local/go/bin:$PATH'
	fi
fi
