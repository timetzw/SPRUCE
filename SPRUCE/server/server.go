package main

import (
	"bufio"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"psu/modp"
	"psu/mycrypto"

	"sync/atomic"

	bloom "github.com/bits-and-blooms/bloom/v3"
)

type Params struct {
	Parties             int
	ThreadsPerParty     int
	ConnectionsPerParty int
	InputsPerParty      int
	InputLen            int
	BitsPerLayer        int
	FilterFPRate        float64
	Address             string
	ListenAddress       string
	BloomM              uint
	BloomK              uint
}

var bytesSent, bytesRecv atomic.Uint64

type countingConn struct {
	net.Conn
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	bytesSent.Add(uint64(n))
	return n, err
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	bytesRecv.Add(uint64(n))
	return n, err
}

// phaseLog records the wall-clock duration of each one-way communication phase
// so they can be micro-benchmarked from party 0's vantage. add() is called with
// the time captured immediately before the phase's send/recv fan-out block.
type phaseLog struct {
	names []string
	durs  []time.Duration
}

func (p *phaseLog) add(name string, since time.Time) {
	p.names = append(p.names, name)
	p.durs = append(p.durs, time.Since(since))
}

func (p *phaseLog) print() {
	var total time.Duration
	for i, name := range p.names {
		fmt.Printf("phase %d %s: %.3f ms\n", i+1, name, float64(p.durs[i].Microseconds())/1000)
		total += p.durs[i]
	}
	fmt.Printf("phase total (comm only): %.3f ms\n", float64(total.Microseconds())/1000)
}

func parseParams(path string) Params {
	f, err := os.Open(path)
	if err != nil {
		log.Fatalf("could not open params file: %v", err)
	}
	defer f.Close()

	raw := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			log.Fatalf("malformed line in params file: %q", line)
		}
		raw[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}
	if err := scanner.Err(); err != nil {
		log.Fatalf("error reading params file: %v", err)
	}

	parseInt := func(key string) int {
		v, err := strconv.Atoi(raw[key])
		if err != nil {
			log.Fatalf("invalid value for %s: %v", key, err)
		}
		return v
	}
	parseFloat := func(key string) float64 {
		v, err := strconv.ParseFloat(raw[key], 64)
		if err != nil {
			log.Fatalf("invalid value for %s: %v", key, err)
		}
		return v
	}

	addr, ok := raw["address_0"]
	if !ok {
		log.Fatal("missing address_0 in params file")
	}

	p := Params{
		Parties:             parseInt("parties"),
		ThreadsPerParty:     parseInt("threads_per_party"),
		ConnectionsPerParty: parseInt("connections_per_party"),
		InputsPerParty:      parseInt("inputs_per_party"),
		InputLen:            parseInt("input_len"),
		BitsPerLayer:        parseInt("bits_per_layer"),
		FilterFPRate:        parseFloat("filter_fp_rate"),
		Address:             addr,
		ListenAddress:       raw["listen_address_0"],
	}
	if p.ListenAddress == "" {
		p.ListenAddress = p.Address
	}
	// With the 0/1 input encoding, the merged value at a bloom position is the
	// number of parties that set it. The union is read off as "nonzero", so the
	// count must never wrap to zero mod q. q is only 61 here, so this stops
	// being true well before the party count becomes otherwise interesting.
	if q := modp.Modulus().Uint64(); uint64(p.Parties) >= q {
		log.Fatalf("parties=%d must be < the field modulus %d: the merged "+
			"bloom counts would wrap to zero and drop positions from the union",
			p.Parties, q)
	}

	p.BloomM, p.BloomK = bloom.EstimateParameters(uint(p.InputsPerParty*p.Parties), p.FilterFPRate)
	// TODO: could add a line of testing real fpr (after the protocl is finished)
	return p
}

// runServer listens for connections from the other parties and returns a 2D
// slice of connections indexed by [partyID][connIndex]. Row 0 is nil (party 0
// is self). Each other party opens ConnectionsPerParty connections.
func runServer(params Params) [][]net.Conn {
	cert, err := tls.LoadX509KeyPair("server.crt", "server.key")
	if err != nil {
		log.Fatalf("could not load TLS keypair: %v", err)
	}
	config := &tls.Config{Certificates: []tls.Certificate{cert}}

	ln, err := tls.Listen("tcp", params.ListenAddress, config)
	if err != nil {
		log.Fatalf("could not listen on %s: %v", params.ListenAddress, err)
	}
	defer ln.Close()
	fmt.Printf("Party 0 listening on %s\n", params.ListenAddress)

	conns := make([][]net.Conn, params.Parties)
	for i := 1; i < params.Parties; i++ {
		conns[i] = make([]net.Conn, params.ConnectionsPerParty)
	}

	total := (params.Parties - 1) * params.ConnectionsPerParty
	for i := 0; i < total; i++ {
		conn, err := ln.Accept()
		if err != nil {
			log.Fatalf("accept error: %v", err)
		}
		var id, connIdx uint32
		if err := binary.Read(conn, binary.BigEndian, &id); err != nil {
			log.Fatalf("could not read party id: %v", err)
		}
		if err := binary.Read(conn, binary.BigEndian, &connIdx); err != nil {
			log.Fatalf("could not read connection index: %v", err)
		}
		if int(id) < 1 || int(id) >= params.Parties {
			log.Fatalf("invalid party id received: %d", id)
		}
		if int(connIdx) >= params.ConnectionsPerParty {
			log.Fatalf("invalid connection index %d from party %d", connIdx, id)
		}
		if conns[id][connIdx] != nil {
			log.Fatalf("duplicate connection %d from party %d", connIdx, id)
		}
		conns[id][connIdx] = &countingConn{Conn: conn}
		fmt.Printf("Party %d connection %d connected\n", id, connIdx)
	}

	return conns
}

// connectToServer opens ConnectionsPerParty connections to party 0, each
// identifying partyNum and its connection index, and returns the connections.
func connectToServer(partyNum int, params Params) []net.Conn {
	config := &tls.Config{InsecureSkipVerify: true}
	conns := make([]net.Conn, params.ConnectionsPerParty)
	for i := 0; i < params.ConnectionsPerParty; i++ {
		deadline := time.Now().Add(2 * time.Minute)
		var conn *tls.Conn
		var err error
		for {
			conn, err = tls.Dial("tcp", params.Address, config)
			if err == nil || time.Now().After(deadline) {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if err != nil {
			log.Fatalf("could not connect to party 0 at %s within retry window: %v", params.Address, err)
		}
		if err := binary.Write(conn, binary.BigEndian, uint32(partyNum)); err != nil {
			log.Fatalf("could not send party id: %v", err)
		}
		if err := binary.Write(conn, binary.BigEndian, uint32(i)); err != nil {
			log.Fatalf("could not send connection index: %v", err)
		}
		conns[i] = conn
	}
	fmt.Printf("Party %d opened %d connections to party 0\n", partyNum, params.ConnectionsPerParty)
	return conns
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintf(os.Stderr, "usage: %s <party_number> <params_file>\n", os.Args[0])
		os.Exit(1)
	}

	partyNum, err := strconv.Atoi(os.Args[1])
	if err != nil {
		log.Fatalf("invalid party number %q: %v", os.Args[1], err)
	}

	params := parseParams(os.Args[2])

	if partyNum < 0 || partyNum >= params.Parties {
		log.Fatalf("party number %d out of range [0, %d)", partyNum, params.Parties)
	}

	if partyNum != 0 {
		time.Sleep(2 * time.Second)
	}

	nb := numBeavers(params)

	if partyNum == 0 {
		conns := runServer(params)

		var seed [16]byte
		if _, err := rand.Read(seed[:]); err != nil {
			log.Fatalf("could not generate fake preprocessing seeds: %v", err)
		}
		fakeSeeds := mycrypto.FakeTripleSeeds{
			MasterA: binary.BigEndian.Uint64(seed[:8]),
			MasterB: binary.BigEndian.Uint64(seed[8:]),
		}
		myA, myB, myC := mycrypto.GenFakeBeaversSeeded(nb, params.ThreadsPerParty, fakeSeeds)
		fmt.Printf("FAKE_PREPROCESSING security=BENCHMARK_ONLY reserved=%d field=%s\n", nb, modp.Modulus().String())

		blocker := make(chan error, params.Parties-1)
		for i := 1; i < params.Parties; i++ {
			go func(i int) {
				sendPreprocessingPlan(conns[i], nb)
				blocker <- nil
			}(i)
		}
		for range params.Parties - 1 {
			<-blocker
		}

		fmt.Println("Party 0 beaver generation complete")

		allInputs := genInputs(params)
		myInputs := allInputs[0]

		expectedUnion := make(map[string]bool)
		for _, partyInputs := range allInputs {
			for _, elem := range partyInputs {
				expectedUnion[string(elem)] = true
			}
		}

		inputBlocker := make(chan error, params.Parties-1)
		for i := 1; i < params.Parties; i++ {
			go func(i int) {
				sendInputs(conns[i], allInputs[i])
				recvAck(conns[i]) // <-- wait until party i has received everything
				inputBlocker <- nil
			}(i)
		}
		for range params.Parties - 1 {
			<-inputBlocker
		}

		fmt.Printf("Party 0 inputs distributed (%d inputs each)\n", params.InputsPerParty)
		start := time.Now()
		sentAtStart := bytesSent.Load()
		recvAtStart := bytesRecv.Load()
		var phases phaseLog
		var tp time.Time

		myFieldBFs := buildFieldBFs(params, myInputs)
		myEpsilonShare := computeEpsilonShare(params, myFieldBFs, myA[:len(myFieldBFs)])

		tp = time.Now()
		epsilon := recvAndMergeFields(params, conns, myEpsilonShare)
		phases.add("workers->P0 prefix-epsilon-shares", tp)

		tp = time.Now()
		broadcastBlocker := make(chan int, params.Parties-1)
		for i := 1; i < params.Parties; i++ {
			go func(i int) {
				sendField(conns[i], epsilon)
				broadcastBlocker <- i
			}(i)
		}
		for range params.Parties - 1 {
			<-broadcastBlocker
		}
		phases.add("P0->workers opened-prefix-epsilon", tp)

		myProductShare := computeProductShares(params, myFieldBFs, myB, myC, epsilon)

		inputMapCh := make(chan map[string]bool, 1)
		go func() {
			m := make(map[string]bool, len(myInputs))
			for _, elem := range myInputs {
				m[string(elem)] = true
			}
			inputMapCh <- m
		}()

		tp = time.Now()
		mergedFlat := recvAndMergeFields(params, conns, myProductShare)
		phases.add("workers->P0 prefix-product-shares", tp)

		resultBFs := buildResultBFs(params, mergedFlat)

		candidates := mycrypto.BloomTree(resultBFs, params.ThreadsPerParty, params.BitsPerLayer, params.InputLen)

		inputMap := <-inputMapCh

		tp = time.Now()
		candBlocker := make(chan int, params.Parties-1)
		for i := 1; i < params.Parties; i++ {
			go func(i int) {
				sendCandidates(conns[i], candidates)
				candBlocker <- i
			}(i)
		}
		for range params.Parties - 1 {
			<-candBlocker
		}
		phases.add("P0->workers tree-candidates", tp)

		finalSuffixBits := mycrypto.FinalSuffixBits(params.InputLen, params.BitsPerLayer)
		myLastLayerShare := mycrypto.LastLayer(candidates, inputMap, params.ThreadsPerParty, finalSuffixBits, params.InputLen)

		lastBStart := len(myFieldBFs)
		numBeaversLast := len(candidates) * (1 << finalSuffixBits)
		lastBEnd := lastBStart + numBeaversLast
		if lastBEnd > len(myA) {
			log.Fatalf("insufficient preprocessing: reserved=%d required=%d candidates=%d", len(myA), lastBEnd, len(candidates))
		}
		fmt.Printf("BEAVERS reserved=%d consumed=%d headroom=%d candidates=%d\n", len(myA), lastBEnd, len(myA)-lastBEnd, len(candidates))

		lastEpsilonShare := computeEpsilonShare(params, myLastLayerShare, myA[lastBStart:lastBEnd])

		tp = time.Now()
		lastEpsilon := recvAndMergeFields(params, conns, lastEpsilonShare)
		phases.add("workers->P0 final-epsilon-shares", tp)

		tp = time.Now()
		lastBroadcastBlocker := make(chan int, params.Parties-1)
		for i := 1; i < params.Parties; i++ {
			go func(i int) {
				sendField(conns[i], lastEpsilon)
				lastBroadcastBlocker <- i
			}(i)
		}
		for range params.Parties - 1 {
			<-lastBroadcastBlocker
		}
		phases.add("P0->workers opened-final-epsilon", tp)

		myLastProductShare := mycrypto.BeaverRandomize(myB[lastBStart:lastBEnd], myC[lastBStart:lastBEnd], lastEpsilon, params.ThreadsPerParty)

		tp = time.Now()
		lastResult := recvAndMergeFields(params, conns, myLastProductShare)
		phases.add("workers->P0 final-product-shares", tp)

		numSuffixes := 1 << finalSuffixBits
		prefixBits := params.InputLen - finalSuffixBits
		packedLen := (params.InputLen + 7) / 8
		var zero modp.Element
		fullBits := make([]byte, params.InputLen)
		candidateBits := make([]byte, prefixBits)
		packedOut := make([]byte, packedLen)

		var output [][]byte
		for i, candidate := range candidates {
			for b := 0; b < prefixBits; b++ {
				candidateBits[b] = (candidate[b/8] >> (7 - uint(b%8))) & 1
			}
			copy(fullBits, candidateBits)
			for j := 0; j < numSuffixes; j++ {
				if lastResult[i*numSuffixes+j] != zero {
					for b := 0; b < finalSuffixBits; b++ {
						fullBits[prefixBits+b] = byte((j >> (finalSuffixBits - 1 - b)) & 1)
					}
					for b := range packedOut {
						packedOut[b] = 0
					}
					for b, bit := range fullBits {
						if bit != 0 {
							packedOut[b/8] |= 1 << (7 - uint(b%8))
						}
					}
					out := make([]byte, packedLen)
					copy(out, packedOut)
					output = append(output, out)
				}
			}
		}
		sent := bytesSent.Load() - sentAtStart
		recv := bytesRecv.Load() - recvAtStart
		phases.print()
		fmt.Printf("elapsed: %d ms\n", time.Since(start).Milliseconds())
		fmt.Printf("P0 sent: %.2f MiB\n", float64(sent)/(1<<20))
		fmt.Printf("total communication: %.2f MiB\n", float64(sent+recv)/(1<<20))

		outputMap := make(map[string]bool, len(output))
		for _, elem := range output {
			outputMap[string(elem)] = true
		}
		pass := len(outputMap) == len(expectedUnion)
		if pass {
			for k := range expectedUnion {
				if !outputMap[k] {
					pass = false
					break
				}
			}
		}
		if pass {
			fmt.Printf("PASS: union has %d elements\n", len(output))
		} else {
			fmt.Printf("FAIL: expected %d elements, got %d\n", len(expectedUnion), len(output))
		}
	} else {
		conns := connectToServer(partyNum, params)
		planned := recvPreprocessingPlan(conns)
		if planned != nb {
			log.Fatalf("preprocessing plan mismatch: local=%d party0=%d", nb, planned)
		}
		fmt.Printf("FAKE_PREPROCESSING security=BENCHMARK_ONLY party=%d reserved=%d virtual_zero_shares=true\n", partyNum, planned)

		myInputs := recvInputs(conns, params.InputsPerParty, (params.InputLen+7)/8)
		sendAck(conns) // <-- tell party 0 our inputs are fully received
		fmt.Printf("Party %d received %d inputs\n", partyNum, params.InputsPerParty)

		myFieldBFs := buildFieldBFs(params, myInputs)
		epsilonShare := computeEpsilonShareVirtualZero(params, myFieldBFs)
		sendField(conns, epsilonShare)

		epsilon := recvField(conns)
		myProductShare := mycrypto.BeaverRandomizeVirtualZero(epsilon, params.ThreadsPerParty)
		sendField(conns, myProductShare)

		inputMap := make(map[string]bool, len(myInputs))
		for _, elem := range myInputs {
			inputMap[string(elem)] = true
		}

		candidates := recvCandidates(conns, (params.InputLen+7)/8)
		finalSuffixBits := mycrypto.FinalSuffixBits(params.InputLen, params.BitsPerLayer)
		myLastLayerShare := mycrypto.LastLayer(candidates, inputMap, params.ThreadsPerParty, finalSuffixBits, params.InputLen)

		lastEpsilonShare := computeEpsilonShareVirtualZero(params, myLastLayerShare)
		sendField(conns, lastEpsilonShare)

		lastEpsilon := recvField(conns)

		myLastProductShare := mycrypto.BeaverRandomizeVirtualZero(lastEpsilon, params.ThreadsPerParty)
		sendField(conns, myLastProductShare)
	}
}
