package mycrypto

import (
	"encoding/binary"
	"testing"

	bloom "github.com/bits-and-blooms/bloom/v3"
)

func testReconstructionInputs(count, bitLength int) [][]byte {
	inputs := make([][]byte, count)
	for i := range inputs {
		value := make([]byte, (bitLength+7)/8)
		x := uint64(i + 1)
		for offset := 0; offset < len(value); offset += 8 {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			var word [8]byte
			binary.BigEndian.PutUint64(word[:], x)
			copy(value[offset:], word[:])
		}
		if padding := len(value)*8 - bitLength; padding != 0 {
			value[len(value)-1] &= byte(0xff << padding)
		}
		inputs[i] = value
	}
	return inputs
}

func testReconstructionFilters(inputs [][]byte, bitLength, bitsPerLayer int) []*bloom.BloomFilter {
	m, k := bloom.EstimateParameters(uint(len(inputs)), 0.01)
	filters := make([]*bloom.BloomFilter, TreeDepth(bitLength, bitsPerLayer)-1)
	for layer := range filters {
		filters[layer] = bloom.New(m, k)
		prefixBits := (layer + 1) * bitsPerLayer
		prefixBytes := (prefixBits + 7) / 8
		for _, input := range inputs {
			prefix := append([]byte(nil), input[:prefixBytes]...)
			if remainder := prefixBits % 8; remainder != 0 {
				prefix[len(prefix)-1] &= byte(0xff << (8 - remainder))
			}
			filters[layer].Add(prefix)
		}
	}
	return filters
}

// bloomTreeReference is the previous allocation-heavy reconstruction. It is
// retained only as a correctness oracle for the packed streaming path.
func bloomTreeReference(bfs []*bloom.BloomFilter, bitsPerLayer, bitLength int) [][]byte {
	numSuffixes := 1 << bitsPerLayer
	allSuffixes := make([][]byte, numSuffixes)
	for i := range allSuffixes {
		allSuffixes[i] = make([]byte, bitsPerLayer)
		for bit := range allSuffixes[i] {
			allSuffixes[i][bit] = byte((i >> (bitsPerLayer - 1 - bit)) & 1)
		}
	}
	active := append([][]byte(nil), allSuffixes...)
	for layer, filter := range bfs {
		packed := make([]byte, ((layer+1)*bitsPerLayer+7)/8)
		surviving := make([][]byte, 0, len(active))
		for _, prefix := range active {
			packBitsInto(prefix, packed)
			if filter.Test(packed) {
				surviving = append(surviving, prefix)
			}
		}
		active = surviving
		if layer != len(bfs)-1 {
			expanded := make([][]byte, 0, len(active)*numSuffixes)
			for _, prefix := range active {
				for _, suffix := range allSuffixes {
					candidate := append([]byte(nil), prefix...)
					candidate = append(candidate, suffix...)
					expanded = append(expanded, candidate)
				}
			}
			active = expanded
		}
	}
	candidates := make([][]byte, len(active))
	for i, prefix := range active {
		candidates[i] = make([]byte, (bitLength+7)/8)
		packBitsInto(prefix, candidates[i])
	}
	return candidates
}

func TestBloomTreeStreamingMatchesReference(t *testing.T) {
	for _, bitLength := range []int{128, 126} {
		inputs := testReconstructionInputs(256, bitLength)
		filters := testReconstructionFilters(inputs, bitLength, 4)
		want := bloomTreeReference(filters, 4, bitLength)
		for _, workers := range []int{1, 8} {
			got := BloomTree(filters, workers, 4, bitLength)
			if len(got) != len(want) {
				t.Fatalf("bits=%d workers=%d: got %d candidates, want %d", bitLength, workers, len(got), len(want))
			}
			for i := range want {
				if string(got[i]) != string(want[i]) {
					t.Fatalf("bits=%d workers=%d: candidate %d differs", bitLength, workers, i)
				}
			}
		}
	}
}
