package mycrypto

import (
	"math/bits"

	"psu/fp8"
)

// Exact first-layer bitmap.
//
// The first E prefix bits (E a multiple of bits_per_layer, at most
// MaxExactPrefixBits) are represented by one exact 2^E-position indicator
// vector instead of E/bits_per_layer Bloom layers: position j is 1 iff some
// input's top E bits equal j. It goes through the same Beaver multiplication
// as the Bloom layers, and the merged product is nonzero exactly at the
// union's E-bit prefixes (no false positives at this level). Reconstruction
// then continues from those prefixes with the remaining Bloom layers.
//
// E is a function of public parameters only (N, n, input_len, fp rate).

// MaxExactPrefixBits caps the bitmap at 2^20 positions (1 MiB of field
// elements on the wire per party per vector).
const MaxExactPrefixBits = 20

// ChooseExactPrefixBits returns the E in {0, f, 2f, ...}, E <= maxBits and
// E <= prefixLayers*f, minimizing the prefix vector length
// 2^E + (prefixLayers - E/f)*bloomM (E = 0 means no bitmap). Ties keep the
// smaller E.
func ChooseExactPrefixBits(prefixLayers, bitsPerLayer, bloomM, maxBits int) int {
	best, bestLen := 0, prefixLayers*bloomM
	for e := bitsPerLayer; e <= maxBits && e/bitsPerLayer <= prefixLayers; e += bitsPerLayer {
		if l := 1<<e + (prefixLayers-e/bitsPerLayer)*bloomM; l < bestLen {
			best, bestLen = e, l
		}
	}
	return best
}

// topBits returns the first e bits (MSB first) of input as an integer.
func topBits(input []byte, e int) uint64 {
	var v uint64
	nb := (e + 7) / 8
	for i := 0; i < nb; i++ {
		v = v<<8 | uint64(input[i])
	}
	return v >> uint(nb*8-e)
}

// ExactPrefixWords is the 2^e-bit indicator of the inputs' e-bit prefixes as
// LSB-first words (bit j is bit j%64 of word j/64), the layout
// fp8.Field.SubFromBits reads.
func ExactPrefixWords(inputs [][]byte, e int) []uint64 {
	words := make([]uint64, (1<<e+63)/64)
	for _, in := range inputs {
		j := topBits(in, e)
		words[j>>6] |= 1 << (j & 63)
	}
	return words
}

// ExactPrefixCandidates returns, in ascending order, the e-bit prefixes whose
// merged value in v (length 2^e) is nonzero, packed MSB first in (e+7)/8 bytes
// with the unused low bits clear: the key format BloomTree uses for e-bit
// prefixes.
func ExactPrefixCandidates(f *fp8.Field, v []byte, e int) [][]byte {
	words := make([]uint64, (len(v)+63)/64)
	f.NonzeroBits(words, v)
	count := 0
	for _, w := range words {
		count += bits.OnesCount64(w)
	}
	width := (e + 7) / 8
	shift := uint(width*8 - e)
	arena := make([]byte, count*width)
	out := make([][]byte, count)
	k := 0
	for wi, w := range words {
		for w != 0 {
			b := bits.TrailingZeros64(w)
			w &= w - 1
			val := uint64(wi*64+b) << shift
			key := arena[k*width : (k+1)*width]
			for i := width - 1; i >= 0; i-- {
				key[i] = byte(val)
				val >>= 8
			}
			out[k] = key
			k++
		}
	}
	return out
}
