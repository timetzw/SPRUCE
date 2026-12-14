package mycrypto

import (
	"encoding/binary"
	"math/bits"

	bloom "github.com/bits-and-blooms/bloom/v3"
)

// murmurProber answers BloomFilter.Test exactly as bits-and-blooms/bloom v3
// does (same murmur3 sum256 base hashes, same k locations, same early exit),
// but without the per-probe 64-bit hardware division: location % m uses a
// precomputed Barrett constant. The result is bit-identical to f.Test(data).
type murmurProber struct {
	words []uint64
	m     uint64
	r     uint64 // floor((2^64-1)/m)
	k     uint64
}

func newMurmurProber(f *bloom.BloomFilter) murmurProber {
	m := uint64(f.Cap())
	return murmurProber{words: f.BitSet().Words(), m: m, r: ^uint64(0) / m, k: uint64(f.K())}
}

// mod returns x % p.m. With r = floor((2^64-1)/m) the quotient estimate
// hi(x*r) is at most one below floor(x/m), so one correction suffices.
func (p *murmurProber) mod(x uint64) uint64 {
	q, _ := bits.Mul64(x, p.r)
	res := x - q*p.m
	if res >= p.m {
		res -= p.m
	}
	return res
}

func (p *murmurProber) test(data []byte) bool {
	h0, h1, h2, h3 := murmurSum256(data)
	for i := uint64(0); i < p.k; i++ {
		var a, b uint64
		if i%2 == 0 {
			a = h0
		} else {
			a = h1
		}
		if ((i+i%2)%4)/2 == 0 {
			b = h2
		} else {
			b = h3
		}
		loc := p.mod(a + i*b)
		if p.words[loc>>6]&(1<<(loc&63)) == 0 {
			return false
		}
	}
	return true
}

// add sets the same k bits as f.Add(data). Like Add it is not safe to call
// concurrently on one filter.
func (p *murmurProber) add(data []byte) {
	h0, h1, h2, h3 := murmurSum256(data)
	for i := uint64(0); i < p.k; i++ {
		var a, b uint64
		if i%2 == 0 {
			a = h0
		} else {
			a = h1
		}
		if ((i+i%2)%4)/2 == 0 {
			b = h2
		} else {
			b = h3
		}
		loc := p.mod(a + i*b)
		p.words[loc>>6] |= 1 << (loc & 63)
	}
}

const (
	mc1 = 0x87c37b91114253d5
	mc2 = 0x4cf5ad432745937f
)

func mfmix64(k uint64) uint64 {
	k ^= k >> 33
	k *= 0xff51afd7ed558ccd
	k ^= k >> 33
	k *= 0xc4ceb9fe1a85ec53
	k ^= k >> 33
	return k
}

func mbmix(h1, h2, k1, k2 uint64) (uint64, uint64) {
	k1 *= mc1
	k1 = bits.RotateLeft64(k1, 31)
	k1 *= mc2
	h1 ^= k1
	h1 = bits.RotateLeft64(h1, 27)
	h1 += h2
	h1 = h1*5 + 0x52dce729
	k2 *= mc2
	k2 = bits.RotateLeft64(k2, 33)
	k2 *= mc1
	h2 ^= k2
	h2 = bits.RotateLeft64(h2, 31)
	h2 += h1
	h2 = h2*5 + 0x38495ab5
	return h1, h2
}

// tailWords loads the <16-byte tail little-endian into two words, optionally
// with one extra 0x01 byte appended (the virtual "append 1" of sum256).
func tailWords(tail []byte, appendOne bool) (k1, k2 uint64) {
	var buf [16]byte
	n := copy(buf[:], tail)
	if appendOne {
		buf[n] = 1
	}
	return binary.LittleEndian.Uint64(buf[:8]), binary.LittleEndian.Uint64(buf[8:])
}

func mfinal(h1, h2, k1, k2 uint64, tailLen int, length uint64) (uint64, uint64) {
	if tailLen > 8 {
		k2 *= mc2
		k2 = bits.RotateLeft64(k2, 33)
		k2 *= mc1
		h2 ^= k2
	}
	if tailLen > 0 {
		k1 *= mc1
		k1 = bits.RotateLeft64(k1, 31)
		k1 *= mc2
		h1 ^= k1
	}
	h1 ^= length
	h2 ^= length
	h1 += h2
	h2 += h1
	h1 = mfmix64(h1)
	h2 = mfmix64(h2)
	h1 += h2
	h2 += h1
	return h1, h2
}

// murmurSum256 equals bloom's digest128.sum256: murmur3-128(data) followed
// by murmur3-128(data || 0x01), sharing the full-block state.
func murmurSum256(data []byte) (uint64, uint64, uint64, uint64) {
	var h1, h2 uint64
	nblocks := len(data) / 16
	for i := 0; i < nblocks; i++ {
		h1, h2 = mbmix(h1, h2, binary.LittleEndian.Uint64(data[i*16:]), binary.LittleEndian.Uint64(data[i*16+8:]))
	}
	tail := data[nblocks*16:]
	length := uint64(len(data))
	k1, k2 := tailWords(tail, false)
	a, b := mfinal(h1, h2, k1, k2, len(tail), length)
	var c, d uint64
	if len(tail) == 15 {
		// data||1 fills a whole block and leaves an empty tail
		k1, k2 = tailWords(tail, true)
		h1, h2 = mbmix(h1, h2, k1, k2)
		c, d = mfinal(h1, h2, 0, 0, 0, length+1)
	} else {
		k1, k2 = tailWords(tail, true)
		c, d = mfinal(h1, h2, k1, k2, len(tail)+1, length+1)
	}
	return a, b, c, d
}
