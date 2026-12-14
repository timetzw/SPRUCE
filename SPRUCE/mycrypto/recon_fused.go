package mycrypto

import (
	"encoding/binary"
	"math/bits"

	bloom "github.com/bits-and-blooms/bloom/v3"
)

// ReconKernel selects how one streaming reconstruction level tests the
// children of the surviving parents. Both kernels compute the same murmur3
// sum256 base hashes, the same Kirsch-Mitzenmacher locations and the same
// membership answer as bits-and-blooms/bloom v3 Test, so the candidate set
// and its order are identical; only the instruction sequence differs.
type ReconKernel string

const (
	// ReconKernelReference is the per-child path: build the child
	// key in a byte buffer, hash the slice, probe with early exit.
	ReconKernelReference ReconKernel = "reference"
	// ReconKernelFused hashes each child from two machine words (the parent
	// key with the suffix OR'd in), probes all k locations without branches,
	// and emits survivors from a per-parent bitmask.
	ReconKernelFused ReconKernel = "fused"
)

// fusedLevel is the per-level state of the fused kernel.
type fusedLevel struct {
	words   []uint64
	m, r    uint64 // filter size and Barrett constant floor((2^64-1)/m)
	k       int
	width   int // child key bytes
	pwidth  int // parent key bytes
	fanout  uint64
	inHi    bool   // suffix lies in the high word (bytes 8..15)
	bitPos  uint   // suffix position inside its word
	clrMask uint64 // suffix bits inside its word
}

// newFusedLevel reports whether the fused kernel applies to this level: child keys of at most 16 bytes, at most 64 children per
// parent, and a suffix that does not straddle a byte boundary. Anything else
// runs on the reference kernel.
func newFusedLevel(bf *bloom.BloomFilter, parentBits, bitsPerLayer int) (fusedLevel, bool) {
	prefixBits := parentBits + bitsPerLayer
	width := (prefixBits + 7) / 8
	if bitsPerLayer < 1 || bitsPerLayer > 6 || width > 16 || parentBits%8+bitsPerLayer > 8 {
		return fusedLevel{}, false
	}
	k := int(bf.K())
	m := uint64(bf.Cap())
	if k < 1 || m == 0 || m >= 1<<62 {
		return fusedLevel{}, false
	}
	nb := parentBits / 8
	shift := uint(8 - parentBits%8 - bitsPerLayer) // MSB-first packing inside the byte
	bitPos := uint(nb%8)*8 + shift
	return fusedLevel{
		words: bf.BitSet().Words(), m: m, r: ^uint64(0) / m, k: k,
		width: width, pwidth: (parentBits + 7) / 8,
		fanout: 1 << bitsPerLayer, inHi: nb >= 8, bitPos: bitPos,
		clrMask: (uint64(1)<<bitsPerLayer - 1) << bitPos,
	}, true
}

// mod returns x % m without a data-dependent branch. The Barrett quotient is
// floor(x/m) or one less, so res is in [0, 2m); m < 2^62 keeps t's sign valid.
func (f *fusedLevel) mod(x uint64) uint64 {
	q, _ := bits.Mul64(x, f.r)
	t := x - q*f.m - f.m
	return t + (f.m & uint64(int64(t)>>63))
}

// loadKey reads up to 16 key bytes as two little-endian words, zero padded.
func loadKey(key []byte) (lo, hi uint64) {
	var buf [16]byte
	copy(buf[:], key)
	return binary.LittleEndian.Uint64(buf[:8]), binary.LittleEndian.Uint64(buf[8:])
}

// murmurSum256Words equals murmurSum256(key) for a key of n <= 16 bytes whose
// little-endian words are lo, hi (bytes at index >= n must be zero).
func murmurSum256Words(lo, hi uint64, n int) (uint64, uint64, uint64, uint64) {
	length := uint64(n)
	if n == 16 {
		h1, h2 := mbmix(0, 0, lo, hi)
		a, b := mfinal(h1, h2, 0, 0, 0, 16)
		c, d := mfinal(h1, h2, 1, 0, 1, 17)
		return a, b, c, d
	}
	a, b := mfinal(0, 0, lo, hi, n, length)
	if n < 8 {
		lo |= 1 << (8 * uint(n))
	} else {
		hi |= 1 << (8 * uint(n-8))
	}
	if n == 15 {
		// key||0x01 fills one whole block and leaves an empty tail
		h1, h2 := mbmix(0, 0, lo, hi)
		c, d := mfinal(h1, h2, 0, 0, 0, 16)
		return a, b, c, d
	}
	c, d := mfinal(0, 0, lo, hi, n+1, length+1)
	return a, b, c, d
}

// childMask returns bit s set iff child s of the parent (lo, hi) is in the
// filter, for s < fanout.
func (f *fusedLevel) childMask(lo, hi uint64) uint64 {
	if f.inHi {
		hi &^= f.clrMask
	} else {
		lo &^= f.clrMask
	}
	words := f.words
	var mask uint64
	for s := uint64(0); s < f.fanout; s++ {
		l, h := lo, hi
		if f.inHi {
			h |= s << f.bitPos
		} else {
			l |= s << f.bitPos
		}
		h0, h1, h2, h3 := murmurSum256Words(l, h, f.width)
		var all uint64
		if f.k == 6 {
			// bloom v3 location(i) = h[i%2] + i*h[2+(((i+i%2)%4)/2)]
			l0, l1, l2 := f.mod(h0), f.mod(h1+h3), f.mod(h0+2*h3)
			l3, l4, l5 := f.mod(h1+3*h2), f.mod(h0+4*h2), f.mod(h1+5*h3)
			all = words[l0>>6] >> (l0 & 63)
			all &= words[l1>>6] >> (l1 & 63)
			all &= words[l2>>6] >> (l2 & 63)
			all &= words[l3>>6] >> (l3 & 63)
			all &= words[l4>>6] >> (l4 & 63)
			all &= words[l5>>6] >> (l5 & 63)
		} else {
			all = 1
			base := [4]uint64{h0, h1, h2, h3}
			for i := uint64(0); i < uint64(f.k); i++ {
				loc := f.mod(base[i%2] + i*base[2+(((i+i%2)%4)/2)])
				all &= words[loc>>6] >> (loc & 63)
			}
		}
		mask |= (all & 1) << s
	}
	return mask
}

// probeParents appends, in parent order and ascending suffix order, every
// surviving child of parents[start:end] to arena (width bytes each).
func (f *fusedLevel) probeParents(parents [][]byte, start, end int, arena []byte) []byte {
	var buf [16]byte
	for p := start; p < end; p++ {
		lo, hi := loadKey(parents[p])
		mask := f.childMask(lo, hi)
		for mask != 0 {
			s := uint64(bits.TrailingZeros64(mask))
			mask &= mask - 1
			l, h := lo&^f.clrMask, hi
			if f.inHi {
				l, h = lo, hi&^f.clrMask|s<<f.bitPos
			} else {
				l |= s << f.bitPos
			}
			binary.LittleEndian.PutUint64(buf[:8], l)
			binary.LittleEndian.PutUint64(buf[8:], h)
			arena = append(arena, buf[:f.width]...)
		}
	}
	return arena
}
