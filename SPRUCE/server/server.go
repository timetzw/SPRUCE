package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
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
	InputsPerParty      int // public maximum, used for sizing
	WorkerInputs        int // actual number for each non-leader
	InputLen            int
	BitsPerLayer        int
	FilterFPRate        float64
	Address             string
	ListenAddress       string
	BloomM              uint
	BloomK              uint
	// ReconThreads is the worker count of prefix reconstruction (recon_threads,
	// default threads_per_party). Only party 0 runs that stage.
	ReconThreads int
	// ExactPrefixBits (exact_prefix_bits = 0 | auto | E, default 0) is the
	// width E of the exact bitmap that replaces the first E/bits_per_layer
	// Bloom layers; 0 uses Bloom filters only, auto picks the E <= 20 that
	// minimizes the prefix vector length. It depends only on public parameters.
	ExactPrefixBits int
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

// phaseLog records the duration of each communication phase or local stage at
// party 0.
type phaseLog struct {
	names []string
	durs  []time.Duration
}

func (p *phaseLog) add(name string, since time.Time) {
	p.names = append(p.names, name)
	p.durs = append(p.durs, time.Since(since))
}

func (p *phaseLog) print() { p.printAs("phase", "phase total (comm only)") }

func (p *phaseLog) printAs(label, totalLabel string) {
	var total time.Duration
	for i, name := range p.names {
		fmt.Printf("%s %d %s: %.3f ms\n", label, i+1, name, float64(p.durs[i].Microseconds())/1000)
		total += p.durs[i]
	}
	fmt.Printf("%s: %.3f ms\n", totalLabel, float64(total.Microseconds())/1000)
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
	p.WorkerInputs = p.InputsPerParty
	if raw["worker_inputs"] != "" {
		p.WorkerInputs = parseInt("worker_inputs")
		if p.WorkerInputs <= 0 || p.WorkerInputs > p.InputsPerParty {
			log.Fatal("worker_inputs must be in [1, inputs_per_party]")
		}
	}
	if p.ListenAddress == "" {
		p.ListenAddress = p.Address
	}
	p.ReconThreads = p.ThreadsPerParty
	if v := raw["recon_threads"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			log.Fatalf("invalid recon_threads %q", v)
		}
		p.ReconThreads = n
	}
	// The merged value at a Bloom position is the number of parties that set
	// it, read off as "nonzero"; it must not wrap to zero mod q = 31, so at
	// most 30 parties. For more, regenerate modp/ with a larger prime below
	// 256 (modulus in make_field.go) and use preprocessing built for it.
	if q := modp.Modulus().Uint64(); uint64(p.Parties) >= q {
		log.Fatalf("parties=%d must be < the field modulus %d: the merged "+
			"bloom counts would wrap to zero and drop positions from the union",
			p.Parties, q)
	}

	p.BloomM, p.BloomK = bloom.EstimateParameters(uint(p.InputsPerParty*p.Parties), p.FilterFPRate)
	prefixLayers := mycrypto.TreeDepth(p.InputLen, p.BitsPerLayer) - 1
	switch v := raw["exact_prefix_bits"]; v {
	case "", "0":
	case "auto":
		p.ExactPrefixBits = mycrypto.ChooseExactPrefixBits(prefixLayers, p.BitsPerLayer, int(p.BloomM), mycrypto.MaxExactPrefixBits)
	default:
		e, err := strconv.Atoi(v)
		if err != nil || e < 0 || e > mycrypto.MaxExactPrefixBits || e%p.BitsPerLayer != 0 || e/p.BitsPerLayer > prefixLayers {
			log.Fatalf("exact_prefix_bits=%q must be auto or a multiple of bits_per_layer in [0, %d] covering at most the %d prefix layers",
				v, mycrypto.MaxExactPrefixBits, prefixLayers)
		}
		p.ExactPrefixBits = e
	}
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
	// "count" prints how many triples a params file needs (for ../preprocessing).
	if len(os.Args) == 3 && os.Args[1] == "count" {
		fmt.Println(numBeavers(parseParams(os.Args[2])))
		return
	}
	if len(os.Args) != 3 && len(os.Args) != 4 {
		fmt.Fprintf(os.Stderr, "usage: %s <party_number> <params_file> [preprocessing_file]\n       %s count <params_file>\n", os.Args[0], os.Args[0])
		os.Exit(1)
	}
	// Without a preprocessing file, the benchmark-only fake preprocessing is used.
	prepPath := ""
	if len(os.Args) == 4 {
		prepPath = os.Args[3]
	}
	realPrep := prepPath != ""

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

	// Beaver shares are held as 1-byte canonical field elements (psu/fp8),
	// the same values the file stores and the wire carries.
	var myA, myB, myC []byte
	if realPrep {
		loadStart := time.Now()
		myA, myB, myC, err = loadPreprocessing(prepPath, params, partyNum, nb)
		if err != nil {
			log.Fatalf("could not load preprocessing %s: %v", prepPath, err)
		}
		fmt.Printf("REAL_PREPROCESSING security=SEMI_HONEST party=%d reserved=%d field=%s file=%s load_ms=%d\n",
			partyNum, nb, modp.Modulus().String(), prepPath, time.Since(loadStart).Milliseconds())
	}

	n := prefixVectorLength(params)
	finalSuffixBits := mycrypto.FinalSuffixBits(params.InputLen, params.BitsPerLayer)

	if partyNum == 0 {
		conns := runServer(params)

		if !realPrep {
			var seed [16]byte
			if _, err := rand.Read(seed[:]); err != nil {
				log.Fatalf("could not generate fake preprocessing seeds: %v", err)
			}
			fakeSeeds := mycrypto.FakeTripleSeeds{
				MasterA: binary.BigEndian.Uint64(seed[:8]),
				MasterB: binary.BigEndian.Uint64(seed[8:]),
			}
			myA, myB, myC = mycrypto.GenFakeBeaversSeeded8(field, nb, params.ThreadsPerParty, fakeSeeds)
			fmt.Printf("FAKE_PREPROCESSING security=BENCHMARK_ONLY reserved=%d field=%s\n", nb, modp.Modulus().String())
		}

		blocker := make(chan error, params.Parties-1)
		for i := 1; i < params.Parties; i++ {
			go func(i int) {
				sendPreprocessingPlan(conns[i], nb, realPrep)
				blocker <- nil
			}(i)
		}
		for range params.Parties - 1 {
			<-blocker
		}

		fmt.Println("Party 0 beaver generation complete")

		allInputs := genInputs(params)
		for i := 1; i < params.Parties; i++ {
			allInputs[i] = allInputs[i][:params.WorkerInputs]
		}
		myInputs := allInputs[0]

		inputBlocker := make(chan error, params.Parties-1)
		for i := 1; i < params.Parties; i++ {
			go func(i int) {
				sendInputs(conns[i], allInputs[i])
				recvAck(conns[i])
				inputBlocker <- nil
			}(i)
		}
		for range params.Parties - 1 {
			<-inputBlocker
		}

		fmt.Printf("Party 0 inputs distributed (leader=%d worker=%d capacity=%d)\n", params.InputsPerParty, params.WorkerInputs, params.Parties*params.InputsPerParty)
		fmt.Printf("LAYOUT exact_prefix_bits=%d bloom_layers=%d bloom_m=%d bloom_k=%d prefix_vector=%d reserved=%d\n",
			params.ExactPrefixBits, bloomLayers(params), params.BloomM, params.BloomK, n, nb)
		rssAtStart := peakRSSMiB()
		start := time.Now()
		sentAtStart := bytesSent.Load()
		recvAtStart := bytesRecv.Load()
		var phases, stages phaseLog
		var tp, ts time.Time

		// Prefix-layer epsilon share x - a, written over a[0:n] (a's prefix
		// part is not needed again). x is taken from the Bloom bitsets.
		ts = time.Now()
		epsilon := prefixEpsilonShare(params, myInputs, myA[:n], myA[:n])
		stages.add("bloom build + epsilon share", ts)

		tp = time.Now()
		recvAndMergeFields(params, conns, epsilon)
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

		// Product share epsilon*b + c, in place over epsilon (already sent).
		ts = time.Now()
		myProductShare := epsilon
		mycrypto.BeaverRandomize8(field, myProductShare, myB[:n], myC[:n], epsilon, params.ThreadsPerParty)
		stages.add("product share", ts)

		masksCh := make(chan map[string]uint64, 1)
		go func() {
			masksCh <- mycrypto.SuffixMasks(myInputs, finalSuffixBits, params.InputLen)
		}()

		tp = time.Now()
		mergedFlat := recvAndMergeFields(params, conns, myProductShare)
		phases.add("workers->P0 prefix-product-shares", tp)

		ts = time.Now()
		exactCands, resultBFs := buildResultBFs(params, mergedFlat)
		stages.add("result bloom filters", ts)

		ts = time.Now()
		// Workers sit idle waiting for the candidates, so party 0 may use more
		// threads here; GOMAXPROCS is raised for this stage only if needed.
		prevProcs := runtime.GOMAXPROCS(0)
		if params.ReconThreads > prevProcs {
			runtime.GOMAXPROCS(params.ReconThreads)
		}
		candidates := mycrypto.BloomTreeKernelFrom(exactCands, params.ExactPrefixBits, resultBFs, params.ReconThreads, params.BitsPerLayer, params.InputLen, mycrypto.ReconKernelFused)
		if runtime.GOMAXPROCS(0) != prevProcs {
			runtime.GOMAXPROCS(prevProcs)
		}
		stages.add(fmt.Sprintf("prefix reconstruction (bloom tree, threads=%d)", params.ReconThreads), ts)

		masks := <-masksCh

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

		ts = time.Now()
		myLastLayerShare := mycrypto.LastLayer8(candidates, masks, params.ThreadsPerParty, finalSuffixBits, params.InputLen)
		stages.add("membership vector", ts)

		lastBStart := n
		numBeaversLast := len(candidates) * (1 << finalSuffixBits)
		lastBEnd := lastBStart + numBeaversLast
		if lastBEnd > len(myA) {
			log.Fatalf("insufficient preprocessing: reserved=%d required=%d candidates=%d", len(myA), lastBEnd, len(candidates))
		}
		fmt.Printf("BEAVERS reserved=%d consumed=%d headroom=%d candidates=%d\n", len(myA), lastBEnd, len(myA)-lastBEnd, len(candidates))

		lastEpsilonShare := subShare(params, myLastLayerShare, myA[lastBStart:lastBEnd])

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

		myLastProductShare := lastEpsilon
		mycrypto.BeaverRandomize8(field, myLastProductShare, myB[lastBStart:lastBEnd], myC[lastBStart:lastBEnd], lastEpsilon, params.ThreadsPerParty)

		tp = time.Now()
		lastResult := recvAndMergeFields(params, conns, myLastProductShare)
		phases.add("workers->P0 final-product-shares", tp)

		ts = time.Now()
		output := mycrypto.DecodeOutput(candidates, lastResult, finalSuffixBits, params.InputLen)
		stages.add("output decode", ts)

		elapsed := time.Since(start)
		sent := bytesSent.Load() - sentAtStart
		recv := bytesRecv.Load() - recvAtStart
		phases.print()
		stages.printAs("stage", "local stages total")
		fmt.Printf("elapsed: %d ms\n", elapsed.Milliseconds())
		fmt.Printf("P0 sent: %.2f MiB\n", float64(sent)/(1<<20))
		fmt.Printf("total communication: %.2f MiB\n", float64(sent+recv)/(1<<20))
		fmt.Printf("MEMORY p0_peak_rss_mib=%d p0_rss_at_online_start_mib=%d\n", peakRSSMiB(), rssAtStart)

		// Everything below is outside the online timer.
		reportUnion(allInputs, candidates, output)
	} else {
		conns := connectToServer(partyNum, params)
		planned, plannedReal := recvPreprocessingPlan(conns)
		if planned != nb {
			log.Fatalf("preprocessing plan mismatch: local=%d party0=%d", nb, planned)
		}
		if plannedReal != realPrep {
			log.Fatalf("preprocessing mode mismatch: local real=%v party0 real=%v", realPrep, plannedReal)
		}
		if !realPrep {
			fmt.Printf("FAKE_PREPROCESSING security=BENCHMARK_ONLY party=%d reserved=%d virtual_zero_shares=true\n", partyNum, planned)
		}

		myInputs := recvInputs(conns, params.WorkerInputs, (params.InputLen+7)/8)
		sendAck(conns)
		fmt.Printf("Party %d received %d inputs\n", partyNum, params.WorkerInputs)

		// eps = x - a over a[0:n] with real shares, eps = x - 0 otherwise.
		var epsilonShare []byte
		if realPrep {
			epsilonShare = prefixEpsilonShare(params, myInputs, myA[:n], myA[:n])
		} else {
			epsilonShare = prefixEpsilonShare(params, myInputs, nil, make([]byte, n))
		}
		sendField(conns, epsilonShare)

		// The opened epsilon is received into the buffer just sent, and the
		// product share epsilon*b + c is computed in place over it.
		epsilon := recvFieldInto(conns, epsilonShare)
		myProductShare := epsilon
		if realPrep {
			mycrypto.BeaverRandomize8(field, myProductShare, myB[:n], myC[:n], epsilon, params.ThreadsPerParty)
		} else {
			mycrypto.BeaverRandomizeVirtualZero8(field, myProductShare, params.ThreadsPerParty)
		}
		sendField(conns, myProductShare)

		masks := mycrypto.SuffixMasks(myInputs, finalSuffixBits, params.InputLen)

		candidates := recvCandidates(conns, (params.InputLen+7)/8)
		myLastLayerShare := mycrypto.LastLayer8(candidates, masks, params.ThreadsPerParty, finalSuffixBits, params.InputLen)

		// The final layer consumes the triples right after the prefix layers,
		// exactly as party 0 does.
		lastBStart := n
		lastBEnd := lastBStart + len(myLastLayerShare)
		if realPrep && lastBEnd > len(myA) {
			log.Fatalf("insufficient preprocessing: reserved=%d required=%d candidates=%d", len(myA), lastBEnd, len(candidates))
		}

		lastEpsilonShare := myLastLayerShare // x - 0 for virtual-zero shares
		if realPrep {
			lastEpsilonShare = subShare(params, myLastLayerShare, myA[lastBStart:lastBEnd])
		}
		sendField(conns, lastEpsilonShare)

		lastEpsilon := recvFieldInto(conns, lastEpsilonShare)
		myLastProductShare := lastEpsilon
		if realPrep {
			mycrypto.BeaverRandomize8(field, myLastProductShare, myB[lastBStart:lastBEnd], myC[lastBStart:lastBEnd], lastEpsilon, params.ThreadsPerParty)
		} else {
			mycrypto.BeaverRandomizeVirtualZero8(field, myLastProductShare, params.ThreadsPerParty)
		}
		sendField(conns, myLastProductShare)
	}
}

// digest is a short SHA-256 over the items in order.
func digest(items [][]byte) string {
	h := sha256.New()
	for _, it := range items {
		h.Write(it)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// peakRSSMiB is this process's peak resident set size so far.
func peakRSSMiB() int64 {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return -1
	}
	return ru.Maxrss / 1024 // Linux reports KiB
}

// reportUnion checks the output against the known union (outside the timer)
// and prints the VERIFY and PASS/FAIL lines.
func reportUnion(allInputs [][][]byte, candidates, output [][]byte) {
	expectedUnion := make(map[string]bool)
	for _, partyInputs := range allInputs {
		for _, elem := range partyInputs {
			expectedUnion[string(elem)] = true
		}
	}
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
	fmt.Printf("VERIFY candidates=%d candidates_sha256=%s output=%d output_sha256=%s\n",
		len(candidates), digest(candidates), len(output), digest(output))
	if pass {
		fmt.Printf("PASS: union has %d elements\n", len(output))
	} else {
		fmt.Printf("FAIL: expected %d elements, got %d\n", len(expectedUnion), len(output))
	}
}
