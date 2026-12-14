// Package fp8 is arithmetic on prime fields with p < 256, with every element
// stored as its canonical value in one byte.
//
// The protocol's modp package (gnark-crypto) stores an element as a 32-bit
// Montgomery limb. fp8 stores the canonical value 0..p-1 instead, so a vector
// of n elements is n bytes in memory, which is also exactly the 1-byte wire
// encoding: sending and receiving need no conversion.
//
// Every kernel exists twice:
//
//   - Scalar: one element at a time on uint32 temporaries.
//   - SWAR: eight elements per uint64 ("SIMD within a register"). Two lane
//     layouts are used, chosen per prime, because a sum of two elements does
//     not fit in a byte once p > 128:
//     lane8  (p < 128):  a+b <= 2p-2 <= 252 fits in a byte, so all eight bytes
//     are added in one 64-bit add with no carry between bytes.
//     lane16 (p >= 128): a+b can reach 2p-2 = 500 (p = 251), so the even and
//     odd bytes are split into two words of four 16-bit lanes each.
//     The bound for each intermediate is written next to it in swar.go and
//     checked exhaustively in the tests.
//
// Multiplication has no SWAR form (eight independent byte products cannot be
// formed with one 64-bit multiply), so MulAdd is scalar in both modes and uses
// an exact Barrett reduction instead of a DIV.
package fp8

import "fmt"

// Mode selects the kernel implementation.
type Mode uint8

const (
	Scalar Mode = iota
	SWAR
)

func (m Mode) String() string {
	switch m {
	case Scalar:
		return "scalar"
	case SWAR:
		return "swar"
	}
	return fmt.Sprintf("Mode(%d)", m)
}

// ParseMode parses "scalar" or "swar".
func ParseMode(s string) (Mode, error) {
	switch s {
	case "scalar":
		return Scalar, nil
	case "swar":
		return SWAR, nil
	}
	return 0, fmt.Errorf("unknown fp8 kernel mode %q (want scalar or swar)", s)
}

const (
	ones8  = 0x0101010101010101 // 1 in every byte
	hi8    = 0x8080808080808080 // top bit of every byte
	lo7    = 0x7f7f7f7f7f7f7f7f // low 7 bits of every byte
	ones16 = 0x0001000100010001 // 1 in every 16-bit lane
	hi16   = 0x8000800080008000 // top bit of every 16-bit lane
	even8  = 0x00ff00ff00ff00ff // the even bytes, as the low half of each 16-bit lane
)

// Field holds the constants for one prime and one kernel mode. It is
// read-only after New, so one value can be shared by every goroutine.
type Field struct {
	P    uint32
	Mode Mode

	lane16 bool   // p >= 128: SWAR uses 16-bit lanes
	p64    uint64 // P, widened

	// Barrett reduction for x < 2^16: floor(x/p) = (x*barrett) >> 32 exactly,
	// because barrett*p - 2^32 < p < 2^16 (Granlund-Montgomery, N = 16).
	barrett uint64

	// lane8 constants (p < 128)
	p8   uint64 // p in every byte
	ge8  uint64 // 0x80-p in every byte: s+ge8 has its top bit set iff s >= p
	bad8 uint64 // validation offset, see invalidLow/invalidHigh

	// lane16 constants (p >= 128)
	p16  uint64 // p in every 16-bit lane
	ge16 uint64 // 0x8000-p in every 16-bit lane
}

// New returns the field for p with the given kernel mode. p must be prime
// (fp8 does not check primality; the protocol needs a field), 2 < p < 256.
func New(p uint32, mode Mode) (*Field, error) {
	if p <= 2 || p >= 256 {
		return nil, fmt.Errorf("fp8: modulus %d outside 3..255", p)
	}
	if mode != Scalar && mode != SWAR {
		return nil, fmt.Errorf("fp8: unknown mode %d", mode)
	}
	f := &Field{P: p, Mode: mode, lane16: p >= 128, p64: uint64(p)}
	f.barrett = (uint64(1)<<32)/uint64(p) + 1
	f.p8 = uint64(p&0xff) * ones8
	f.p16 = uint64(p) * ones16
	f.ge16 = uint64(0x8000-p) * ones16
	if p < 128 {
		f.ge8 = uint64(0x80-p) * ones8
		f.bad8 = uint64(0x80-p) * ones8
	} else {
		f.bad8 = uint64(0x100-p) * ones8
	}
	return f, nil
}

// MustNew is New that panics on error.
func MustNew(p uint32, mode Mode) *Field {
	f, err := New(p, mode)
	if err != nil {
		panic(err)
	}
	return f
}

// LaneLayout reports which SWAR layout this prime uses ("lane8" or "lane16").
func (f *Field) LaneLayout() string {
	if f.lane16 {
		return "lane16"
	}
	return "lane8"
}

// reduce returns x mod p for x < 2^16.
func (f *Field) reduce(x uint32) uint32 {
	q := uint32((uint64(x) * f.barrett) >> 32)
	return x - q*f.P
}

// Elem helpers (scalar, for non-hot paths and tests).

func (f *Field) AddElem(a, b uint8) uint8 {
	s := uint32(a) + uint32(b) - f.P
	return uint8(s + f.P&-(s>>31))
}

func (f *Field) SubElem(a, b uint8) uint8 {
	d := uint32(a) - uint32(b)
	return uint8(d + f.P&-(d>>31))
}

func (f *Field) MulElem(a, b uint8) uint8 {
	return uint8(f.reduce(uint32(a) * uint32(b)))
}

// FromUint64 returns v mod p.
func (f *Field) FromUint64(v uint64) uint8 { return uint8(v % uint64(f.P)) }
