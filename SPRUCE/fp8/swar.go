package fp8

// Word-level SWAR primitives. Each takes eight canonical elements packed
// little-endian into a uint64 (element k in byte k) and returns eight
// canonical results. The comment on each line gives the largest value any lane
// can hold there; none may reach the lane width, or a carry would leak into
// the next element. TestSWARWordsExhaustive checks every pair of lane values
// for every odd modulus 3..255.
//
// The constants are passed as arguments, not read through *Field, so that the
// kernel loops keep them in registers (the compiler cannot prove a store into
// dst does not alias the Field).

// add8 is lane8 addition (p < 128). ge = (0x80-p) in every byte.
func add8(a, b, ge, p uint64) uint64 {
	s := a + b          // lane <= 2p-2 <= 252 < 256
	t := (s + ge) & hi8 // lane <= 2p-2 + 128-p = p+126 <= 253; top bit iff s >= p
	return s - (t>>7)*p // (t>>7) is 0/1 per lane, times p <= 127 stays in the lane; s >= p there, so no borrow
}

// sub8 is lane8 subtraction (p < 128): a - b = a + (p-b), minus p if that is >= p.
// pB = p in every byte.
func sub8(a, b, pB, ge, p uint64) uint64 {
	s := a + (pB - b)   // p-b in [1, p] (b < p, so no borrow); lane <= 2p-1 <= 253
	t := (s + ge) & hi8 // lane <= 2p-1 + 128-p = p+127 <= 254
	return s - (t>>7)*p
}

// add16 is lane16 addition (p >= 128): even and odd bytes become two words of
// four 16-bit lanes. ge = (0x8000-p) in every 16-bit lane.
func add16(a, b, ge, p uint64) uint64 {
	se := a&even8 + b&even8           // lane <= 2p-2 <= 508
	so := (a>>8)&even8 + (b>>8)&even8 //
	te := (se + ge) & hi16            // lane <= 508 + 0x8000-128 < 2^16; top bit iff s >= p
	to := (so + ge) & hi16
	re := se - (te>>15)*p // lane < p <= 255
	ro := so - (to>>15)*p
	return re | ro<<8
}

// sub16 is lane16 subtraction (p >= 128). pH = p in every 16-bit lane.
func sub16(a, b, pH, ge, p uint64) uint64 {
	se := a&even8 + (pH - b&even8)           // p-b in [1, p]; lane <= 2p-1 <= 509
	so := (a>>8)&even8 + (pH - (b>>8)&even8) //
	te := (se + ge) & hi16
	to := (so + ge) & hi16
	re := se - (te>>15)*p
	ro := so - (to>>15)*p
	return re | ro<<8
}

// invalid8 returns a word whose byte k has its top bit set iff byte k of w is
// >= p. Any byte value 0..255 is accepted. off = bad8 from New.
//
//	p < 128:  w >= p  iff  w >= 128  or  (w&0x7f) >= p
//	          (w&0x7f) + (128-p) <= 127+125 = 252: top bit iff (w&0x7f) >= p
//	p >= 128: w >= p  iff  w >= 128  and (w&0x7f) >= p-128
//	          (w&0x7f) + (256-p) <= 127+128 = 255: top bit iff (w&0x7f) >= p-128
func invalidLow(w, off uint64) uint64  { return (w | ((w & lo7) + off)) & hi8 }
func invalidHigh(w, off uint64) uint64 { return w & ((w & lo7) + off) & hi8 }

// nonzeroMask returns an 8-bit mask whose bit k is set iff byte k of w != 0.
//
// (w&0x7f) + 0x7f <= 254 sets the top bit iff the low 7 bits are nonzero; OR
// with w adds the case where only the top bit is set. The multiply gathers the
// eight top bits into the top byte: lane k's bit (at 8k after >>7) times
// 2^(56-7k) lands at 56+k. Any other product of a lane bit 8i and a term
// 2^(56-7j), i != j, lands at 56+8i-7j, which is outside 56..63, and all
// product positions are distinct, so no carries are generated.
func nonzeroMask(w uint64) uint64 {
	t := (((w & lo7) + lo7) | w) & hi8
	return ((t >> 7) * 0x0102040810204080) >> 56
}

// spread[b] has byte k = bit k of b: eight bits of a 0/1 indicator expanded
// to eight canonical elements.
var spread = func() (t [256]uint64) {
	for b := range t {
		for k := 0; k < 8; k++ {
			if b>>k&1 != 0 {
				t[b] |= 1 << (8 * k)
			}
		}
	}
	return
}()
