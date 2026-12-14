package mycrypto

// Online-phase helpers on 1-byte canonical field vectors (psu/fp8).
//
// Byte i of an fp8 vector equals the canonical value of modp element i; the
// modp.Element versions are in crypto.go.

import (
	"math/bits"
	"sync"

	"psu/fp8"

	bloom "github.com/bits-and-blooms/bloom/v3"
)

// ParallelRanges8 splits [0, n) into at most threads ranges whose starts are
// multiples of 64, so a kernel that also writes a []uint64 bitset never
// shares a word between goroutines.
func ParallelRanges8(n, threads int, fn func(lo, hi int)) {
	if threads < 1 {
		threads = 1
	}
	words := (n + 63) / 64
	if threads > words {
		threads = words
	}
	if threads <= 1 {
		if n > 0 {
			fn(0, n)
		}
		return
	}
	var wg sync.WaitGroup
	for t := 0; t < threads; t++ {
		lo, hi := words*t/threads*64, words*(t+1)/threads*64
		if hi > n {
			hi = n
		}
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func() { defer wg.Done(); fn(lo, hi) }()
	}
	wg.Wait()
}

// BeaverRandomize8 sets dst = epsilon*b + c (BeaverRandomizeInto on bytes).
// dst may alias epsilon.
func BeaverRandomize8(f *fp8.Field, dst, b, c, epsilon []byte, numThreads int) {
	ParallelRanges8(len(dst), numThreads, func(lo, hi int) {
		f.MulAdd(dst[lo:hi], epsilon[lo:hi], b[lo:hi], c[lo:hi])
	})
}

// BeaverRandomizeVirtualZero8 is BeaverRandomizeVirtualZero in place: the
// same multiply-and-add with the benchmark's zero worker shares (b = c = 0),
// without materializing them.
func BeaverRandomizeVirtualZero8(f *fp8.Field, epsilon []byte, numThreads int) {
	ParallelRanges8(len(epsilon), numThreads, func(lo, hi int) {
		f.MulAddConst(epsilon[lo:hi], epsilon[lo:hi], 0, 0)
	})
}

// BloomFromBytes is BloomFromField on bytes: bit i is set iff v[i] != 0.
func BloomFromBytes(f *fp8.Field, k, numThreads int, v []byte) *bloom.BloomFilter {
	bf := bloom.New(uint(len(v)), uint(k))
	words := bf.BitSet().Words()
	ParallelRanges8(len(v), numThreads, func(lo, hi int) {
		f.NonzeroBits(words[lo>>6:], v[lo:hi])
	})
	return bf
}

// BloomAddPrefixes inserts the prefixBits-bit prefix of every input into bf,
// keyed by (prefixBits+7)/8 bytes with the unused low bits cleared,
// setting the same bits as bf.Add but without a hardware division per probe.
func BloomAddPrefixes(bf *bloom.BloomFilter, inputs [][]byte, prefixBits int) {
	p := newMurmurProber(bf)
	prefixBytes := (prefixBits + 7) / 8
	mask := byte(0xFF)
	if prefixBits%8 != 0 {
		mask = byte(0xFF << (8 - uint(prefixBits%8)))
	}
	trunc := make([]byte, prefixBytes)
	for _, input := range inputs {
		copy(trunc, input[:prefixBytes])
		trunc[prefixBytes-1] &= mask
		p.add(trunc)
	}
}

// SuffixMasks indexes inputs by prefix: the key is the input with its last
// suffixBits bits (of bitLength) cleared, the value a bitmask of the suffixes
// (MSB-first value) present under that prefix.
func SuffixMasks(inputs [][]byte, suffixBits, bitLength int) map[string]uint64 {
	prefixBits := bitLength - suffixBits
	width := (bitLength + 7) / 8
	masks := make(map[string]uint64, len(inputs))
	key := make([]byte, width)
	for _, input := range inputs {
		if len(input) != width {
			continue
		}
		copy(key, input)
		suffix := 0
		for b := prefixBits; b < bitLength; b++ {
			bit := (key[b/8] >> (7 - uint(b%8))) & 1
			suffix = suffix<<1 | int(bit)
			key[b/8] &^= 1 << (7 - uint(b%8))
		}
		masks[string(key)] |= 1 << uint(suffix)
	}
	return masks
}

// LastLayer8 is LastLayer on bytes: position i*2^s+j is 1 iff candidate i
// extended by the s-bit suffix j (MSB first) is one of this party's inputs.
// Instead of packing and looking up all 2^s extensions of every candidate, the
// inputs are indexed once by prefix, so each candidate costs one lookup.
// masks comes from SuffixMasks(inputs, suffixBits, bitLength).
func LastLayer8(candidates [][]byte, masks map[string]uint64, numThreads, suffixBits, bitLength int) []byte {
	numSuffixes := 1 << suffixBits
	out := make([]byte, len(candidates)*numSuffixes)
	if len(candidates) == 0 {
		return out
	}
	prefixBits := bitLength - suffixBits
	width := (bitLength + 7) / 8
	parallelRanges(len(candidates), numThreads, func(_ int, s, e int) {
		k := make([]byte, width)
		for i := s; i < e; i++ {
			clear(k)
			copy(k, candidates[i])
			for b := prefixBits; b < bitLength; b++ {
				k[b/8] &^= 1 << (7 - uint(b%8))
			}
			mask, ok := masks[string(k)]
			if !ok {
				continue
			}
			base := i * numSuffixes
			for mask != 0 {
				out[base+bits.TrailingZeros64(mask)] = 1
				mask &= mask - 1
			}
		}
	})
	return out
}

// DecodeOutput turns the opened final-layer vector into the union: every
// candidate i extended by suffix j with lastResult[i*2^s+j] != 0. The items
// share one arena.
func DecodeOutput(candidates [][]byte, lastResult []byte, suffixBits, bitLength int) [][]byte {
	numSuffixes := 1 << suffixBits
	prefixBits := bitLength - suffixBits
	width := (bitLength + 7) / 8
	count := 0
	for _, v := range lastResult {
		if v != 0 {
			count++
		}
	}
	arena := make([]byte, count*width)
	out := make([][]byte, 0, count)
	for i, candidate := range candidates {
		row := lastResult[i*numSuffixes : (i+1)*numSuffixes]
		for j, v := range row {
			if v == 0 {
				continue
			}
			item := arena[len(out)*width : (len(out)+1)*width : (len(out)+1)*width]
			// the candidate's prefix bits, then suffix j, then zero padding
			copy(item, candidate)
			for b := prefixBits; b < width*8; b++ {
				item[b/8] &^= 1 << (7 - uint(b%8))
			}
			for b := 0; b < suffixBits; b++ {
				if (j>>(suffixBits-1-b))&1 != 0 {
					pos := prefixBits + b
					item[pos/8] |= 1 << (7 - uint(pos%8))
				}
			}
			out = append(out, item)
		}
	}
	return out
}

// GenFakeBeaversSeeded8 is GenFakeBeaversSeeded producing byte vectors with
// the same values: a = splitMix % p, b = 1 + splitMix % (p-1), c = a*b.
func GenFakeBeaversSeeded8(f *fp8.Field, numBeavers, numThreads int, seeds FakeTripleSeeds) ([]byte, []byte, []byte) {
	a := make([]byte, numBeavers)
	b := make([]byte, numBeavers)
	c := make([]byte, numBeavers)
	if numThreads < 1 {
		numThreads = 1
	}
	p := uint64(f.P)
	parallelRanges(numBeavers, numThreads, func(_ int, start, end int) {
		for i := start; i < end; i++ {
			a[i] = uint8(fakeValue(seeds.MasterA, i) % p)
			b[i] = uint8(1 + fakeValue(seeds.MasterB, i)%(p-1))
			c[i] = f.MulElem(a[i], b[i])
		}
	})
	return a, b, c
}
