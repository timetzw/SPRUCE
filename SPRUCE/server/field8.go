package main

// Online-phase field vectors as 1-byte canonical elements (psu/fp8).
//
// An element is its canonical value 0..q-1 in one byte, in memory and on the
// wire. The wire format is a 4-byte big-endian count, then one
// byte per element. Sending is therefore zero-copy, and receiving needs only a
// range check (every byte < q), which is fused into the merge.

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"sync"

	"psu/fp8"
	"psu/modp"
	"psu/mycrypto"

	bloom "github.com/bits-and-blooms/bloom/v3"
)

// field is the online-phase arithmetic over modp's prime with SWAR kernels.
var field = fp8.MustNew(uint32(modp.Modulus().Uint64()), fp8.SWAR)

// mergeBlock is the receive block size and the lock stripe of a merge.
const mergeBlock = 1 << 16

func errNoncanonical() error {
	return fmt.Errorf("noncanonical field encoding (byte >= %d)", field.P)
}

// chunkBounds splits n elements into t contiguous chunks (the first n%t get
// one extra element), the split both sides of a field transfer agree on.
func chunkBounds(n, t int) (starts, sizes []int) {
	starts, sizes = make([]int, t), make([]int, t)
	start := 0
	for i := 0; i < t; i++ {
		sizes[i] = n / t
		if i < n%t {
			sizes[i]++
		}
		starts[i] = start
		start += sizes[i]
	}
	return
}

// recvAndMergeFields drains every peer connection concurrently and adds each
// received block into initial (party 0's own share), which it returns. One
// lock per mergeBlock-element block of each chunk keeps the additions
// race-free without serializing peers that merge different blocks.
func recvAndMergeFields(params Params, conns [][]net.Conn, initial []byte) []byte {
	t := params.ConnectionsPerParty
	starts, sizes := chunkBounds(len(initial), t)
	locks := make([][]sync.Mutex, t)
	for i := range locks {
		locks[i] = make([]sync.Mutex, (sizes[i]+mergeBlock-1)/mergeBlock)
	}
	// conns[p] is nil for this party itself (and, in the star, for every
	// party other than 0 on a worker).
	done := make(chan error, (params.Parties-1)*t)
	streams := 0
	for party := range conns {
		for i, conn := range conns[party] {
			streams++
			go func(i int, conn net.Conn) {
				done <- recvAndAddElements(conn, initial[starts[i]:starts[i]+sizes[i]], locks[i])
			}(i, conn)
		}
	}
	for range streams {
		if err := <-done; err != nil {
			log.Fatalf("error receiving and merging field elements: %v", err)
		}
	}
	return initial
}

func recvAndAddElements(conn net.Conn, dst []byte, locks []sync.Mutex) error {
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	n := int(binary.BigEndian.Uint32(hdr[:]))
	if n != len(dst) {
		return fmt.Errorf("field chunk has %d elements, expected %d", n, len(dst))
	}
	buf := make([]byte, mergeBlock)
	for offset := 0; offset < n; offset += mergeBlock {
		block := buf[:min(mergeBlock, n-offset)]
		if _, err := io.ReadFull(conn, block); err != nil {
			return err
		}
		lock := &locks[offset/mergeBlock]
		lock.Lock()
		ok := field.AddValid(dst[offset:offset+len(block)], block)
		lock.Unlock()
		if !ok {
			return errNoncanonical()
		}
	}
	return nil
}

// sendField splits elems across the connections and sends the chunks in
// parallel, straight from elems (memory form = wire form). A broadcast calls
// it once per peer on the same vector; nothing is encoded or copied.
func sendField(conns []net.Conn, elems []byte) {
	starts, sizes := chunkBounds(len(elems), len(conns))
	blocker := make(chan error, len(conns))
	for i, conn := range conns {
		go func(conn net.Conn, chunk []byte) {
			var hdr [4]byte
			binary.BigEndian.PutUint32(hdr[:], uint32(len(chunk)))
			if _, err := conn.Write(hdr[:]); err != nil {
				blocker <- err
				return
			}
			_, err := conn.Write(chunk)
			blocker <- err
		}(conn, elems[starts[i]:starts[i]+sizes[i]])
	}
	for range conns {
		if err := <-blocker; err != nil {
			log.Fatalf("error sending field elements: %v", err)
		}
	}
}

// recvFieldInto receives one framed chunk per connection directly into dst,
// whose length the sender's split must match, validating each block.
func recvFieldInto(conns []net.Conn, dst []byte) []byte {
	starts, sizes := chunkBounds(len(dst), len(conns))
	var wg sync.WaitGroup
	for i, conn := range conns {
		wg.Add(1)
		go func(i int, conn net.Conn) {
			defer wg.Done()
			if err := recvElementsInto(conn, dst[starts[i]:starts[i]+sizes[i]]); err != nil {
				log.Fatalf("error receiving field elements on connection %d: %v", i, err)
			}
		}(i, conn)
	}
	wg.Wait()
	return dst
}

func recvElementsInto(conn net.Conn, dst []byte) error {
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	if n := int(binary.BigEndian.Uint32(hdr[:])); n != len(dst) {
		return fmt.Errorf("field chunk has %d elements, expected %d", n, len(dst))
	}
	for off := 0; off < len(dst); off += mergeBlock {
		d := dst[off:min(off+mergeBlock, len(dst))]
		if _, err := io.ReadFull(conn, d); err != nil {
			return err
		}
		if !field.Valid(d) {
			return errNoncanonical()
		}
	}
	return nil
}

// Prefix vector layout: with E = ExactPrefixBits > 0
// the vector starts with the exact 2^E-position bitmap of the inputs' E-bit
// prefixes, followed by one BloomM-bit filter per remaining prefix layer
// (prefix lengths E+f, E+2f, ..., input_len - final suffix). With E = 0 there
// is one filter per prefix layer.

// bloomLayers is the number of Bloom prefix layers after the bitmap.
func bloomLayers(params Params) int {
	return mycrypto.TreeDepth(params.InputLen, params.BitsPerLayer) - 1 - params.ExactPrefixBits/params.BitsPerLayer
}

// exactLen is the bitmap length (0 without a bitmap).
func exactLen(params Params) int {
	if params.ExactPrefixBits == 0 {
		return 0
	}
	return 1 << params.ExactPrefixBits
}

// prefixVectorLength is the length of the flat prefix vector.
func prefixVectorLength(params Params) int {
	return exactLen(params) + int(params.BloomM)*bloomLayers(params)
}

// prefixEpsilonShare builds this party's bitmap and Bloom filters and writes
// its epsilon share x - a into eps, where x is the 0/1 indicator vector
// (bitmap at [0, X), Bloom layer i at [X+i*BloomM, X+(i+1)*BloomM)). x is never
// materialized as a field vector: epsilon is computed straight from each
// bitset. a == nil means the benchmark's virtual-zero worker share (eps = x).
// eps may alias a. The bitmap and the layers run in parallel.
func prefixEpsilonShare(params Params, inputs [][]byte, a, eps []byte) []byte {
	numLayers := bloomLayers(params)
	m := int(params.BloomM)
	x := exactLen(params)
	eps = eps[:x+numLayers*m]
	tasks := numLayers
	if x > 0 {
		tasks++
	}
	if tasks == 0 {
		return eps
	}
	// task -1 is the bitmap, task i >= 0 the Bloom layer i.
	next := make(chan int, tasks)
	if x > 0 {
		next <- -1
	}
	for i := 0; i < numLayers; i++ {
		next <- i
	}
	close(next)
	var wg sync.WaitGroup
	for t := 0; t < min(params.ThreadsPerParty, tasks); t++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				if i < 0 {
					words := mycrypto.ExactPrefixWords(inputs, params.ExactPrefixBits)
					var ax []byte
					if a != nil {
						ax = a[:x]
					}
					field.SubFromBits(eps[:x], words, ax)
					continue
				}
				bf := bloom.New(params.BloomM, params.BloomK)
				mycrypto.BloomAddPrefixes(bf, inputs, params.ExactPrefixBits+params.BitsPerLayer*(i+1))
				lo := x + i*m
				var ai []byte
				if a != nil {
					ai = a[lo : lo+m]
				}
				field.SubFromBits(eps[lo:lo+m], bf.BitSet().Words(), ai)
			}
		}()
	}
	wg.Wait()
	return eps
}

// subShare returns x - a in place over x.
func subShare(params Params, x, a []byte) []byte {
	mycrypto.ParallelRanges8(len(x), params.ThreadsPerParty, func(lo, hi int) {
		field.Sub(x[lo:hi], x[lo:hi], a[lo:hi])
	})
	return x
}

// buildResultBFs turns the merged product vector into the exact first-layer
// candidates (the E-bit prefixes whose bitmap value is nonzero, nil without a
// bitmap) and one Bloom filter per remaining prefix layer (bit set iff the
// merged value is nonzero), layers in parallel.
func buildResultBFs(params Params, mergedFlat []byte) ([][]byte, []*bloom.BloomFilter) {
	numLayers := bloomLayers(params)
	m := int(params.BloomM)
	x := exactLen(params)
	var exact [][]byte
	exactDone := make(chan struct{})
	go func() {
		if x > 0 {
			exact = mycrypto.ExactPrefixCandidates(field, mergedFlat[:x], params.ExactPrefixBits)
		}
		close(exactDone)
	}()
	resultBFs := make([]*bloom.BloomFilter, numLayers)
	next := make(chan int, numLayers)
	for i := 0; i < numLayers; i++ {
		next <- i
	}
	close(next)
	var wg sync.WaitGroup
	for t := 0; t < params.ThreadsPerParty; t++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				lo := x + i*m
				resultBFs[i] = mycrypto.BloomFromBytes(field, int(params.BloomK), 1, mergedFlat[lo:lo+m])
			}
		}()
	}
	wg.Wait()
	<-exactDone
	return exact, resultBFs
}
