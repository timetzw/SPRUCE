package main

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"sync"

	"psu/modp"
	"psu/mycrypto"

	bloom "github.com/bits-and-blooms/bloom/v3"
)

// genInputs generates inputs_per_party random inputs for each party, each
// input_len/8 bytes long. The first overlap entries of party p are copied from
// party p-1. To increase overlap, set overlap to a fraction of InputsPerParty
// (e.g. params.InputsPerParty/5 for 20%).
func genInputs(params Params) [][][]byte {
	bytesEach := (params.InputLen + 7) / 8
	paddingBits := bytesEach*8 - params.InputLen
	overlap := 0

	inputs := make([][][]byte, params.Parties)
	for p := range inputs {
		inputs[p] = make([][]byte, params.InputsPerParty)
		for i := range inputs[p] {
			inputs[p][i] = make([]byte, bytesEach)
		}
	}

	for i := range inputs[0] {
		if _, err := rand.Read(inputs[0][i]); err != nil {
			log.Fatalf("could not generate random input: %v", err)
		}
		if paddingBits != 0 {
			inputs[0][i][bytesEach-1] &= byte(0xff << paddingBits)
		}
	}

	for p := 1; p < params.Parties; p++ {
		for i := 0; i < overlap; i++ {
			copy(inputs[p][i], inputs[p-1][i])
		}
		for i := overlap; i < params.InputsPerParty; i++ {
			if _, err := rand.Read(inputs[p][i]); err != nil {
				log.Fatalf("could not generate random input: %v", err)
			}
			if paddingBits != 0 {
				inputs[p][i][bytesEach-1] &= byte(0xff << paddingBits)
			}
		}
	}

	return inputs
}

// sendInputs flattens inputs into a byte slice, splits it across
// ThreadsPerParty connections, and sends each chunk in parallel.
func sendInputs(conns []net.Conn, inputs [][]byte) {
	if len(inputs) == 0 {
		return
	}
	bytesEach := len(inputs[0])
	flat := make([]byte, len(inputs)*bytesEach)
	for i, input := range inputs {
		copy(flat[i*bytesEach:], input)
	}

	n := len(flat)
	t := len(conns)
	baseChunk := n / t
	extra := n % t

	blocker := make(chan error, t)
	start := 0
	for i, conn := range conns {
		size := baseChunk
		if i < extra {
			size++
		}
		end := start + size
		go func(conn net.Conn, chunk []byte) {
			if err := binary.Write(conn, binary.BigEndian, uint32(len(chunk))); err != nil {
				blocker <- err
				return
			}
			_, err := conn.Write(chunk)
			blocker <- err
		}(conn, flat[start:end])
		start = end
	}
	for range t {
		if err := <-blocker; err != nil {
			log.Fatalf("error sending inputs: %v", err)
		}
	}
}

// recvInputs receives flat byte chunks in parallel across ThreadsPerParty
// connections, reassembles them, and returns the inputs as individual slices.
func recvInputs(conns []net.Conn, count, bytesEach int) [][]byte {
	t := len(conns)
	chunks := make([][]byte, t)
	blocker := make(chan int, t)

	for i, conn := range conns {
		go func(idx int, conn net.Conn) {
			var n uint32
			if err := binary.Read(conn, binary.BigEndian, &n); err != nil {
				log.Fatalf("error receiving input length on connection %d: %v", idx, err)
			}
			data := make([]byte, n)
			if _, err := io.ReadFull(conn, data); err != nil {
				log.Fatalf("error receiving inputs on connection %d: %v", idx, err)
			}
			chunks[idx] = data
			blocker <- idx
		}(i, conn)
	}
	for range t {
		<-blocker
	}

	total := 0
	for _, chunk := range chunks {
		total += len(chunk)
	}
	flat := make([]byte, 0, total)
	for _, chunk := range chunks {
		flat = append(flat, chunk...)
	}

	inputs := make([][]byte, count)
	for i := range inputs {
		inputs[i] = flat[i*bytesEach : (i+1)*bytesEach]
	}
	return inputs
}

// sendAck writes a single acknowledgement byte on the first connection.
// Used by receivers to signal that a prior recv has fully completed.
func sendAck(conns []net.Conn) {
	if _, err := conns[0].Write([]byte{1}); err != nil {
		log.Fatalf("error sending ack: %v", err)
	}
}

// recvAck blocks until it reads a single acknowledgement byte on the
// first connection.
func recvAck(conns []net.Conn) {
	buf := make([]byte, 1)
	if _, err := io.ReadFull(conns[0], buf); err != nil {
		log.Fatalf("error receiving ack: %v", err)
	}
}

func sendPreprocessingPlan(conns []net.Conn, count int) {
	header := make([]byte, 8)
	binary.BigEndian.PutUint64(header, uint64(count))
	if _, err := conns[0].Write(header); err != nil {
		log.Fatalf("error sending preprocessing plan: %v", err)
	}
}

func recvPreprocessingPlan(conns []net.Conn) int {
	header := make([]byte, 8)
	if _, err := io.ReadFull(conns[0], header); err != nil {
		log.Fatalf("error receiving preprocessing plan: %v", err)
	}
	count := binary.BigEndian.Uint64(header)
	if count > uint64(^uint(0)>>1) {
		log.Fatalf("preprocessing count %d exceeds int", count)
	}
	return int(count)
}

// buildFieldBFs builds a bloom filter for each prefix length of the party's
// inputs and encodes them as a flat vector of field elements. Layer i occupies
// positions [i*BloomM, (i+1)*BloomM). Layers are built in parallel across
// ThreadsPerParty workers; BloomToField runs single-threaded per layer since
// parallelism is already provided at the layer level.
func buildFieldBFs(params Params, inputs [][]byte) []modp.Element {
	numLayers := mycrypto.TreeDepth(params.InputLen, params.BitsPerLayer)
	m := int(params.BloomM)
	flat := make([]modp.Element, (numLayers-1)*m)
	if numLayers <= 1 {
		return flat
	}
	maxPrefixBytes := (params.BitsPerLayer*(numLayers-1) + 7) / 8

	layerCh := make(chan int, numLayers-1)
	for i := 0; i < numLayers-1; i++ {
		layerCh <- i
	}
	close(layerCh)

	blocker := make(chan int, params.ThreadsPerParty)
	for t := 0; t < params.ThreadsPerParty; t++ {
		go func() {
			trunc := make([]byte, maxPrefixBytes)
			for i := range layerCh {
				bf := bloom.New(params.BloomM, params.BloomK)
				prefixBits := params.BitsPerLayer * (i + 1)
				prefixBytes := (prefixBits + 7) / 8
				mask := byte(0xFF)
				if prefixBits%8 != 0 {
					mask = byte(0xFF << (8 - uint(prefixBits%8)))
				}
				for _, input := range inputs {
					copy(trunc[:prefixBytes], input[:prefixBytes])
					trunc[prefixBytes-1] &= mask
					bf.Add(trunc[:prefixBytes])
				}
				copy(flat[i*m:(i+1)*m], mycrypto.BloomToField(bf, 1))
			}
			blocker <- 1
		}()
	}
	for t := 0; t < params.ThreadsPerParty; t++ {
		<-blocker
	}
	return flat
}

func numBeavers(params Params) int {
	numLayers := mycrypto.TreeDepth(params.InputLen, params.BitsPerLayer)
	// BloomTree can return more candidates than the union size because false
	// positives accumulate across layers. Twice the total input count is a
	// probabilistic capacity estimate, checked before the final MPC.
	lastLayerBeavers := 2 * params.InputsPerParty * params.Parties * (1 << mycrypto.FinalSuffixBits(params.InputLen, params.BitsPerLayer))
	return int(params.BloomM)*(numLayers-1) + lastLayerBeavers
}

// elemBytes is the compact wire size for a field element. The field is 6-bit
// (q = 61), so a single byte holds any element exactly; modp.Bytes is 4 (one
// uint32 limb) and would waste 3 leading zero bytes per element on the wire.
const elemBytes = (modp.Bits + 7) / 8

func sendElements(conn net.Conn, elems []modp.Element) error {
	buf := make([]byte, 4+len(elems)*elemBytes)
	binary.BigEndian.PutUint32(buf[:4], uint32(len(elems)))
	for i, e := range elems {
		b := e.Bytes()
		// b is a 4-byte big-endian canonical form; skip the 3 leading zero bytes.
		copy(buf[4+i*elemBytes:], b[modp.Bytes-elemBytes:])
	}
	_, err := conn.Write(buf)
	return err
}

func recvElements(conn net.Conn) ([]modp.Element, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	elems := make([]modp.Element, n)
	if n == 0 {
		return elems, nil
	}
	buf := make([]byte, int(n)*elemBytes)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return nil, err
	}
	for i := range elems {
		// SetUint64, not SetBytes: SetBytes only takes its fast path when given
		// exactly modp.Bytes bytes, so a 1-byte slice would fall through to the
		// big.Int pool on every single element. Decoding the big-endian wire
		// form by hand keeps this allocation-free for any elemBytes <= 8.
		var v uint64
		for _, c := range buf[i*elemBytes : (i+1)*elemBytes] {
			v = v<<8 | uint64(c)
		}
		elems[i].SetUint64(v)
	}
	return elems, nil
}

// recvAndMergeFields drains every peer connection concurrently and adds each
// compact wire block directly into initial. A lock per connection range keeps
// additions race-free while allowing every TCP receive window to advance.
// This avoids materializing one complete field vector per remote party.
func recvAndMergeFields(params Params, conns [][]net.Conn, initial []modp.Element) []modp.Element {
	t := params.ConnectionsPerParty
	baseChunk := len(initial) / t
	extra := len(initial) % t
	starts := make([]int, t)
	sizes := make([]int, t)
	start := 0
	for i := 0; i < t; i++ {
		sizes[i] = baseChunk
		if i < extra {
			sizes[i]++
		}
		starts[i] = start
		start += sizes[i]
	}

	locks := make([]sync.Mutex, t)
	done := make(chan error, (params.Parties-1)*t)
	for party := 1; party < params.Parties; party++ {
		for i, conn := range conns[party] {
			go func(i int, conn net.Conn) {
				dst := initial[starts[i] : starts[i]+sizes[i]]
				done <- recvAndAddElements(conn, dst, &locks[i])
			}(i, conn)
		}
	}
	for range (params.Parties - 1) * t {
		if err := <-done; err != nil {
			log.Fatalf("error receiving and merging field elements: %v", err)
		}
	}
	return initial
}

func recvAndAddElements(conn net.Conn, dst []modp.Element, lock *sync.Mutex) error {
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	n := int(binary.BigEndian.Uint32(hdr[:]))
	if n != len(dst) {
		return fmt.Errorf("field chunk has %d elements, expected %d", n, len(dst))
	}

	const blockElements = 1 << 20
	buf := make([]byte, blockElements*elemBytes)
	modulus := modp.Modulus().Uint64()
	for offset := 0; offset < n; {
		count := n - offset
		if count > blockElements {
			count = blockElements
		}
		block := buf[:count*elemBytes]
		if _, err := io.ReadFull(conn, block); err != nil {
			return err
		}

		lock.Lock()
		for i := 0; i < count; i++ {
			var value uint64
			for _, c := range block[i*elemBytes : (i+1)*elemBytes] {
				value = value<<8 | uint64(c)
			}
			if value >= modulus {
				lock.Unlock()
				return fmt.Errorf("noncanonical field encoding %d for modulus %s", value, modp.Modulus().String())
			}
			var elem modp.Element
			elem.SetUint64(value)
			dst[offset+i].Add(&dst[offset+i], &elem)
		}
		lock.Unlock()
		offset += count
	}
	return nil
}

// sendCandidates splits candidates across ThreadsPerParty connections,
// serializes each chunk into one buffer, and sends the chunks in parallel.
// Each chunk is prefixed with its count.
func sendCandidates(conns []net.Conn, candidates [][]byte) {
	n := len(candidates)
	t := len(conns)
	baseChunk := n / t
	extra := n % t

	blocker := make(chan error, t)
	start := 0
	for i, conn := range conns {
		size := baseChunk
		if i < extra {
			size++
		}
		end := start + size
		go func(conn net.Conn, chunk [][]byte) {
			totalBytes := 4
			for _, candidate := range chunk {
				totalBytes += len(candidate)
			}

			buf := make([]byte, totalBytes)
			binary.BigEndian.PutUint32(buf[:4], uint32(len(chunk)))
			offset := 4
			for _, candidate := range chunk {
				copy(buf[offset:], candidate)
				offset += len(candidate)
			}

			n, err := conn.Write(buf)
			if err == nil && n != len(buf) {
				err = io.ErrShortWrite
			}
			blocker <- err
		}(conn, candidates[start:end])
		start = end
	}
	for range t {
		if err := <-blocker; err != nil {
			log.Fatalf("error sending candidates: %v", err)
		}
	}
}

// recvCandidates receives candidate chunks from ThreadsPerParty connections
// and reassembles them in order.
func recvCandidates(conns []net.Conn, bytesEach int) [][]byte {
	t := len(conns)
	chunks := make([][][]byte, t)
	blocker := make(chan int, t)

	for i, conn := range conns {
		go func(idx int, conn net.Conn) {
			var n uint32
			if err := binary.Read(conn, binary.BigEndian, &n); err != nil {
				log.Fatalf("error receiving candidate count on connection %d: %v", idx, err)
			}
			buf := make([]byte, int(n)*bytesEach)
			if _, err := io.ReadFull(conn, buf); err != nil {
				log.Fatalf("error receiving candidates on connection %d: %v", idx, err)
			}
			chunk := make([][]byte, n)
			for j := range chunk {
				chunk[j] = buf[j*bytesEach : (j+1)*bytesEach]
			}
			chunks[idx] = chunk
			blocker <- idx
		}(i, conn)
	}
	for range t {
		<-blocker
	}

	total := 0
	for _, chunk := range chunks {
		total += len(chunk)
	}
	candidates := make([][]byte, 0, total)
	for i := range t {
		candidates = append(candidates, chunks[i]...)
	}
	return candidates
}

// computeProductShares computes BeaverRandomize for the full flat fieldBFs
// vector in one pass. The layer structure is irrelevant since BeaverRandomizeInto
// operates element-wise.
func computeProductShares(params Params, fieldBFs, b, c, epsilon []modp.Element) []modp.Element {
	flat := make([]modp.Element, len(fieldBFs))
	mycrypto.BeaverRandomizeInto(flat, b, c, epsilon, params.ThreadsPerParty)
	return flat
}

// buildResultBFs reconstructs a bloom filter for each prefix layer from the
// merged flat product-share vector, using a worker pool to run layers in
// parallel. BloomFromField runs single-threaded per layer since parallelism
// is provided at the layer level.
func buildResultBFs(params Params, mergedFlat []modp.Element) []*bloom.BloomFilter {
	numLayers := mycrypto.TreeDepth(params.InputLen, params.BitsPerLayer)
	m := int(params.BloomM)
	resultBFs := make([]*bloom.BloomFilter, numLayers-1)

	layerCh := make(chan int, numLayers-1)
	for i := 0; i < numLayers-1; i++ {
		layerCh <- i
	}
	close(layerCh)

	blocker := make(chan int, params.ThreadsPerParty)
	for t := 0; t < params.ThreadsPerParty; t++ {
		go func() {
			for i := range layerCh {
				bStart := i * m
				resultBFs[i] = mycrypto.BloomFromField(int(params.BloomK), 1, mergedFlat[bStart:bStart+m])
			}
			blocker <- 1
		}()
	}
	for t := 0; t < params.ThreadsPerParty; t++ {
		<-blocker
	}
	return resultBFs
}

// sendField splits elems across ThreadsPerParty connections and sends each
// chunk in parallel.
func sendField(conns []net.Conn, elems []modp.Element) {
	n := len(elems)
	t := len(conns)
	baseChunk := n / t
	extra := n % t

	blocker := make(chan error, t)
	start := 0
	for i, conn := range conns {
		size := baseChunk
		if i < extra {
			size++
		}
		end := start + size
		go func(conn net.Conn, chunk []modp.Element) {
			blocker <- sendElements(conn, chunk)
		}(conn, elems[start:end])
		start = end
	}
	for range t {
		if err := <-blocker; err != nil {
			log.Fatalf("error sending field elements: %v", err)
		}
	}
}

// recvField receives chunks from ThreadsPerParty connections and reassembles
// them in order.
func recvField(conns []net.Conn) []modp.Element {
	t := len(conns)
	chunks := make([][]modp.Element, t)
	blocker := make(chan int, t)

	for i, conn := range conns {
		go func(idx int, conn net.Conn) {
			elems, err := recvElements(conn)
			if err != nil {
				log.Fatalf("error receiving field elements on connection %d: %v", idx, err)
			}
			chunks[idx] = elems
			blocker <- idx
		}(i, conn)
	}
	for range t {
		<-blocker
	}

	total := 0
	for _, chunk := range chunks {
		total += len(chunk)
	}
	elems := make([]modp.Element, 0, total)
	for i := range t {
		elems = append(elems, chunks[i]...)
	}
	return elems
}

// computeEpsilonShare computes eps[k] = x[k] - a[k] in parallel across
// ThreadsPerParty goroutines. Used for both the bloom-filter layers (where x
// is the flat fieldBFs slice) and the last layer.
func computeEpsilonShare(params Params, x, a []modp.Element) []modp.Element {
	n := len(x)
	eps := make([]modp.Element, n)

	t := params.ThreadsPerParty
	baseChunk := n / t
	extra := n % t

	blocker := make(chan int, t)
	start := 0
	for th := 0; th < t; th++ {
		size := baseChunk
		if th < extra {
			size++
		}
		end := start + size
		go func(s, e int) {
			for k := s; k < e; k++ {
				eps[k].Sub(&x[k], &a[k])
			}
			blocker <- 1
		}(start, end)
		start = end
	}
	for range t {
		<-blocker
	}
	return eps
}

// computeEpsilonShareVirtualZero executes x-0 for benchmark workers without
// allocating an all-zero preprocessing share.
func computeEpsilonShareVirtualZero(params Params, x []modp.Element) []modp.Element {
	n := len(x)
	eps := make([]modp.Element, n)
	t := params.ThreadsPerParty
	done := make(chan struct{}, t)
	for worker := 0; worker < t; worker++ {
		start := n * worker / t
		end := n * (worker + 1) / t
		go func() {
			var zero modp.Element
			for i := start; i < end; i++ {
				eps[i].Sub(&x[i], &zero)
			}
			done <- struct{}{}
		}()
	}
	for worker := 0; worker < t; worker++ {
		<-done
	}
	return eps
}
