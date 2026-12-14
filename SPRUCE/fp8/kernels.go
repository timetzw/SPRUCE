package fp8

import (
	"encoding/binary"
	"math/bits"
)

// Vector kernels. All vectors hold canonical elements (< p), except the
// argument of AddValid/Valid, which may hold any byte. Unless noted, dst may
// alias any input. Each kernel runs on the calling goroutine; callers split
// work into ranges (use a range start that is a multiple of 64 when a kernel
// also touches a []uint64 bitset).

var le = binary.LittleEndian

// Add sets dst[i] = a[i] + b[i].
func (f *Field) Add(dst, a, b []byte) {
	n := len(dst)
	a, b = a[:n], b[:n]
	i := 0
	if f.Mode == SWAR {
		p, ge := f.p64, f.ge8
		if f.lane16 {
			ge = f.ge16
			for ; i+8 <= n; i += 8 {
				le.PutUint64(dst[i:], add16(le.Uint64(a[i:]), le.Uint64(b[i:]), ge, p))
			}
		} else {
			for ; i+8 <= n; i += 8 {
				le.PutUint64(dst[i:], add8(le.Uint64(a[i:]), le.Uint64(b[i:]), ge, p))
			}
		}
	}
	p := f.P
	for ; i < n; i++ {
		s := uint32(a[i]) + uint32(b[i]) - p
		dst[i] = uint8(s + p&-(s>>31))
	}
}

// Sub sets dst[i] = a[i] - b[i].
func (f *Field) Sub(dst, a, b []byte) {
	n := len(dst)
	a, b = a[:n], b[:n]
	i := 0
	if f.Mode == SWAR {
		p := f.p64
		if f.lane16 {
			pH, ge := f.p16, f.ge16
			for ; i+8 <= n; i += 8 {
				le.PutUint64(dst[i:], sub16(le.Uint64(a[i:]), le.Uint64(b[i:]), pH, ge, p))
			}
		} else {
			pB, ge := f.p8, f.ge8
			for ; i+8 <= n; i += 8 {
				le.PutUint64(dst[i:], sub8(le.Uint64(a[i:]), le.Uint64(b[i:]), pB, ge, p))
			}
		}
	}
	p := f.P
	for ; i < n; i++ {
		d := uint32(a[i]) - uint32(b[i])
		dst[i] = uint8(d + p&-(d>>31))
	}
}

// AddInto sets dst[i] += src[i].
func (f *Field) AddInto(dst, src []byte) { f.Add(dst, dst, src) }

// SubFromBits sets dst[i] = x[i] - a[i], where x[i] is bit i%64 of
// words[i/64] (a 0/1 indicator, LSB first), without materializing x.
// a == nil means a is all zero (dst = x). dst may alias a.
func (f *Field) SubFromBits(dst []byte, words []uint64, a []byte) {
	n := len(dst)
	if a != nil {
		a = a[:n]
	}
	i := 0
	if f.Mode == SWAR {
		p := f.p64
		switch {
		case a == nil:
			for ; i+8 <= n; i += 8 {
				le.PutUint64(dst[i:], spread[uint8(words[i>>6]>>(i&63))])
			}
		case f.lane16:
			pH, ge := f.p16, f.ge16
			for ; i+8 <= n; i += 8 {
				x := spread[uint8(words[i>>6]>>(i&63))]
				le.PutUint64(dst[i:], sub16(x, le.Uint64(a[i:]), pH, ge, p))
			}
		default:
			pB, ge := f.p8, f.ge8
			for ; i+8 <= n; i += 8 {
				x := spread[uint8(words[i>>6]>>(i&63))]
				le.PutUint64(dst[i:], sub8(x, le.Uint64(a[i:]), pB, ge, p))
			}
		}
	}
	p := f.P
	for ; i < n; i++ {
		x := uint32(words[i>>6]>>(i&63)) & 1
		if a == nil {
			dst[i] = uint8(x)
			continue
		}
		d := x - uint32(a[i])
		dst[i] = uint8(d + p&-(d>>31))
	}
}

// Valid reports whether every byte of src is < p.
func (f *Field) Valid(src []byte) bool {
	i, n := 0, len(src)
	if f.Mode == SWAR {
		off := f.bad8
		var bad uint64
		if f.lane16 {
			for ; i+8 <= n; i += 8 {
				bad |= invalidHigh(le.Uint64(src[i:]), off)
			}
		} else {
			for ; i+8 <= n; i += 8 {
				bad |= invalidLow(le.Uint64(src[i:]), off)
			}
		}
		if bad != 0 {
			return false
		}
	}
	p := uint8(f.P)
	ok := true
	for ; i < n; i++ {
		ok = ok && src[i] < p
	}
	return ok
}

// AddValid sets dst[i] += src[i] for received wire bytes src and reports
// whether every src byte was canonical (< p). On false, dst is unspecified.
// Validation is fused into the add so the received block is read once.
func (f *Field) AddValid(dst, src []byte) bool {
	n := len(dst)
	src = src[:n]
	i := 0
	var bad uint64
	if f.Mode == SWAR {
		p, off := f.p64, f.bad8
		if f.lane16 {
			ge := f.ge16
			for ; i+8 <= n; i += 8 {
				s := le.Uint64(src[i:])
				bad |= invalidHigh(s, off)
				le.PutUint64(dst[i:], add16(le.Uint64(dst[i:]), s, ge, p))
			}
		} else {
			ge := f.ge8
			for ; i+8 <= n; i += 8 {
				s := le.Uint64(src[i:])
				bad |= invalidLow(s, off)
				le.PutUint64(dst[i:], add8(le.Uint64(dst[i:]), s, ge, p))
			}
		}
	}
	p := f.P
	var badS uint32
	for ; i < n; i++ {
		c := uint32(src[i])
		badS |= (p - 1 - c) >> 31 // c >= p
		s := uint32(dst[i]) + c - p
		dst[i] = uint8(s + p&-(s>>31))
	}
	// A noncanonical byte c < 256 gives a wrong but in-range sum here; the
	// caller rejects the whole message, so that is harmless.
	return bad == 0 && badS == 0
}

// MulAdd sets dst[i] = e[i]*b[i] + c[i]. Scalar in both modes (see package
// comment); the reduction is Barrett, exact for e*b+c <= 254*254+254 < 2^16.
func (f *Field) MulAdd(dst, e, b, c []byte) {
	n := len(dst)
	e, b, c = e[:n], b[:n], c[:n]
	m, p := f.barrett, f.P
	for i := 0; i < n; i++ {
		x := uint32(e[i])*uint32(b[i]) + uint32(c[i])
		q := uint32((uint64(x) * m) >> 32)
		dst[i] = uint8(x - q*p)
	}
}

// MulAddConst sets dst[i] = e[i]*b + c for constants b and c. It is the
// benchmark's virtual-zero worker share (b = c = 0): the same per-element
// work as MulAdd without materializing all-zero b and c vectors.
//
//go:noinline
func (f *Field) MulAddConst(dst, e []byte, b, c uint8) {
	n := len(dst)
	e = e[:n]
	m, p := f.barrett, f.P
	bb, cc := uint32(b), uint32(c)
	for i := 0; i < n; i++ {
		x := uint32(e[i])*bb + cc
		q := uint32((uint64(x) * m) >> 32)
		dst[i] = uint8(x - q*p)
	}
}

// NonzeroBits ORs (src[i] != 0) into bit i%64 of words[i/64], LSB first. The
// caller passes words zeroed (or already holding bits to keep).
func (f *Field) NonzeroBits(words []uint64, src []byte) {
	n := len(src)
	i := 0
	if f.Mode == SWAR {
		for ; i+64 <= n; i += 64 {
			var w uint64
			for k := 0; k < 8; k++ {
				w |= nonzeroMask(le.Uint64(src[i+8*k:])) << (8 * k)
			}
			words[i>>6] |= w
		}
		for ; i+8 <= n; i += 8 {
			words[i>>6] |= nonzeroMask(le.Uint64(src[i:])) << (i & 63)
		}
	}
	for ; i < n; i++ {
		if src[i] != 0 {
			words[i>>6] |= 1 << (i & 63)
		}
	}
}

// NonzeroBitmapMSB sets bit i of bitmap, MSB first within each byte (bit i is
// bitmap[i/8] & (0x80 >> (i%8))), for every src[i] != 0. bitmap must be zeroed
// and len(src) a multiple of 8 or the tail is handled per element.
func (f *Field) NonzeroBitmapMSB(bitmap []byte, src []byte) {
	n := len(src)
	i := 0
	if f.Mode == SWAR {
		for ; i+8 <= n; i += 8 {
			bitmap[i>>3] = bits.Reverse8(uint8(nonzeroMask(le.Uint64(src[i:]))))
		}
	}
	for ; i < n; i++ {
		if src[i] != 0 {
			bitmap[i>>3] |= 0x80 >> (i & 7)
		}
	}
}

// CountNonzero returns the number of nonzero elements.
func (f *Field) CountNonzero(src []byte) int {
	n, i, c := len(src), 0, 0
	if f.Mode == SWAR {
		for ; i+8 <= n; i += 8 {
			c += bits.OnesCount64(nonzeroMask(le.Uint64(src[i:])))
		}
	}
	for ; i < n; i++ {
		if src[i] != 0 {
			c++
		}
	}
	return c
}
