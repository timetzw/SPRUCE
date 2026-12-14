package main

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"log"
	mrand "math/rand/v2"
	"net"
	"os"
	"strconv"

	"psu/mycrypto"
)

// inputReader is the source of the random test inputs: crypto/rand, or a
// seeded ChaCha8 stream when SPRUCE_INPUT_SEED is set (reproducible inputs).
func inputReader() func([]byte) (int, error) {
	v := os.Getenv("SPRUCE_INPUT_SEED")
	if v == "" {
		return rand.Read
	}
	seed, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		log.Fatalf("invalid SPRUCE_INPUT_SEED %q: %v", v, err)
	}
	var key [32]byte
	binary.LittleEndian.PutUint64(key[:], seed)
	return mrand.NewChaCha8(key).Read
}

// genInputs generates inputs_per_party independent random inputs of input_len
// bits (padded to whole bytes) for each party.
func genInputs(params Params) [][][]byte {
	bytesEach := (params.InputLen + 7) / 8
	paddingBits := bytesEach*8 - params.InputLen
	read := inputReader()
	inputs := make([][][]byte, params.Parties)
	for p := range inputs {
		inputs[p] = make([][]byte, params.InputsPerParty)
		for i := range inputs[p] {
			inputs[p][i] = make([]byte, bytesEach)
			if _, err := read(inputs[p][i]); err != nil {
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

// The plan carries the reserved triple count and whether party 0 uses real
// (file-loaded) preprocessing, so every party runs the same mode.
func sendPreprocessingPlan(conns []net.Conn, count int, real bool) {
	header := make([]byte, 9)
	binary.BigEndian.PutUint64(header, uint64(count))
	if real {
		header[8] = 1
	}
	if _, err := conns[0].Write(header); err != nil {
		log.Fatalf("error sending preprocessing plan: %v", err)
	}
}

func recvPreprocessingPlan(conns []net.Conn) (int, bool) {
	header := make([]byte, 9)
	if _, err := io.ReadFull(conns[0], header); err != nil {
		log.Fatalf("error receiving preprocessing plan: %v", err)
	}
	count := binary.BigEndian.Uint64(header)
	if count > uint64(^uint(0)>>1) {
		log.Fatalf("preprocessing count %d exceeds int", count)
	}
	return int(count), header[8] == 1
}

func numBeavers(params Params) int {
	// BloomTree can return more candidates than the union size because false
	// positives accumulate across layers. Twice the total input count is a
	// probabilistic capacity estimate, checked before the final MPC.
	lastLayerBeavers := 2 * params.InputsPerParty * params.Parties * (1 << mycrypto.FinalSuffixBits(params.InputLen, params.BitsPerLayer))
	return prefixVectorLength(params) + lastLayerBeavers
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
