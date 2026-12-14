package fp8

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"psu/modp"
)

// ref is the existing gnark-crypto Montgomery implementation for one prime,
// seen through canonical byte values.
type ref struct {
	p             uint32
	add, sub, mul func(a, b uint8) uint8
}

func mkRef[E any, P interface {
	*E
	SetUint64(uint64) *E
	Add(*E, *E) *E
	Sub(*E, *E) *E
	Mul(*E, *E) *E
	Uint64() uint64
}](p uint32) ref {
	op := func(f func(z, x, y P) P) func(a, b uint8) uint8 {
		return func(a, b uint8) uint8 {
			var x, y, z E
			P(&x).SetUint64(uint64(a))
			P(&y).SetUint64(uint64(b))
			f(P(&z), P(&x), P(&y))
			return uint8(P(&z).Uint64())
		}
	}
	return ref{
		p:   p,
		add: op(func(z, x, y P) P { return z.Add((*E)(x), (*E)(y)) }),
		sub: op(func(z, x, y P) P { return z.Sub((*E)(x), (*E)(y)) }),
		mul: op(func(z, x, y P) P { return z.Mul((*E)(x), (*E)(y)) }),
	}
}

// intRef is plain integer arithmetic mod p, the reference for primes that
// SPRUCE has no Montgomery implementation for.
func intRef(p uint32) ref {
	return ref{
		p:   p,
		add: func(a, b uint8) uint8 { return uint8((uint32(a) + uint32(b)) % p) },
		sub: func(a, b uint8) uint8 { return uint8((uint32(a) + p - uint32(b)) % p) },
		mul: func(a, b uint8) uint8 { return uint8((uint32(a) * uint32(b)) % p) },
	}
}

// refs: SPRUCE's own gnark-crypto Montgomery field (psu/modp, p = 31) is the
// reference for the protocol's prime; the other primes use integer arithmetic.
var refs = []ref{
	mkRef[modp.Element](uint32(modp.Modulus().Uint64())),
	intRef(61),
	intRef(127),
	intRef(251),
}

var modes = []Mode{Scalar, SWAR}

func oddModuli() []uint32 {
	var ps []uint32
	for p := uint32(3); p < 256; p += 2 {
		ps = append(ps, p)
	}
	return ps
}

func bcast(v uint8) uint64 { return uint64(v) * ones8 }

// TestSWARWordsExhaustive checks the word primitives on every pair of
// canonical values for every odd modulus 3..255 (so every prime < 256),
// with the pair in all eight lanes at once (any carry or borrow leaking
// between lanes changes a neighbour) and next to extreme neighbours.
func TestSWARWordsExhaustive(t *testing.T) {
	for _, p := range oddModuli() {
		for _, mode := range modes[1:] {
			f := MustNew(p, mode)
			p64 := uint64(p)
			for x := uint32(0); x < p; x++ {
				for y := uint32(0); y < p; y++ {
					wantAdd, wantSub := uint8((x+y)%p), uint8((x+p-y)%p)
					a, b := bcast(uint8(x)), bcast(uint8(y))
					var gotAdd, gotSub uint64
					if f.lane16 {
						gotAdd, gotSub = add16(a, b, f.ge16, p64), sub16(a, b, f.p16, f.ge16, p64)
					} else {
						gotAdd, gotSub = add8(a, b, f.ge8, p64), sub8(a, b, f.p8, f.ge8, p64)
					}
					if gotAdd != bcast(wantAdd) || gotSub != bcast(wantSub) {
						t.Fatalf("p=%d x=%d y=%d: add %#x want %#x, sub %#x want %#x", p, x, y, gotAdd, bcast(wantAdd), gotSub, bcast(wantSub))
					}
					// Pair in lane k only; every other lane holds (p-1, p-1) for
					// add (largest sum) and (0, p-1) for sub (largest p-b).
					k := uint((x + y) % 8)
					ma := (bcast(uint8(p-1)) &^ (0xff << (8 * k))) | uint64(x)<<(8*k)
					mb := (bcast(uint8(p-1)) &^ (0xff << (8 * k))) | uint64(y)<<(8*k)
					sa := uint64(x) << (8 * k)
					wa := (bcast(uint8((2*p-2)%p)) &^ (0xff << (8 * k))) | uint64(wantAdd)<<(8*k)
					ws := (bcast(uint8(1)) &^ (0xff << (8 * k))) | uint64(wantSub)<<(8*k)
					if f.lane16 {
						gotAdd, gotSub = add16(ma, mb, f.ge16, p64), sub16(sa, mb, f.p16, f.ge16, p64)
					} else {
						gotAdd, gotSub = add8(ma, mb, f.ge8, p64), sub8(sa, mb, f.p8, f.ge8, p64)
					}
					if gotAdd != wa || gotSub != ws {
						t.Fatalf("p=%d x=%d y=%d lane %d: add %#x want %#x, sub %#x want %#x", p, x, y, k, gotAdd, wa, gotSub, ws)
					}
				}
			}
			// every byte value, for validation
			for v := 0; v < 256; v++ {
				w := bcast(uint8(v))
				var inv uint64
				if f.lane16 {
					inv = invalidHigh(w, f.bad8)
				} else {
					inv = invalidLow(w, f.bad8)
				}
				want := uint64(0)
				if uint32(v) >= p {
					want = hi8
				}
				if inv != want {
					t.Fatalf("p=%d byte %d: invalid mask %#x want %#x", p, v, inv, want)
				}
			}
		}
	}
}

func TestNonzeroMaskAndSpread(t *testing.T) {
	for v := 0; v < 256; v++ {
		for k := uint(0); k < 8; k++ {
			w := uint64(v) << (8 * k)
			want := uint64(0)
			if v != 0 {
				want = 1 << k
			}
			if got := nonzeroMask(w); got != want {
				t.Fatalf("byte %d in lane %d: mask %#x want %#x", v, k, got, want)
			}
			// with every other lane 0xff and 0x80
			for _, fill := range []uint8{0xff, 0x80, 0x01} {
				w2 := (bcast(fill) &^ (0xff << (8 * k))) | w
				want2 := uint64(0xff) &^ (1 << k)
				if v != 0 {
					want2 |= 1 << k
				}
				if got := nonzeroMask(w2); got != want2 {
					t.Fatalf("byte %d lane %d fill %#x: mask %#x want %#x", v, k, fill, got, want2)
				}
			}
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 1 << 20 {
		w := r.Uint64()
		if r.IntN(2) == 0 {
			w &= r.Uint64() & r.Uint64() // more zero bytes
		}
		var want uint64
		for k := 0; k < 8; k++ {
			if (w>>(8*k))&0xff != 0 {
				want |= 1 << k
			}
		}
		if got := nonzeroMask(w); got != want {
			t.Fatalf("w=%#x mask %#x want %#x", w, got, want)
		}
	}
	for b := 0; b < 256; b++ {
		for k := 0; k < 8; k++ {
			if got, want := (spread[b]>>(8*k))&0xff, uint64(b>>k&1); got != want {
				t.Fatalf("spread[%d] byte %d = %d want %d", b, k, got, want)
			}
		}
	}
}

// TestBarrettExhaustive checks the reduction on every x < 2^16 for every odd
// modulus, which covers every e*b+c a MulAdd can form.
func TestBarrettExhaustive(t *testing.T) {
	for _, p := range oddModuli() {
		f := MustNew(p, Scalar)
		for x := uint32(0); x < 1<<16; x++ {
			if got := f.reduce(x); got != x%p {
				t.Fatalf("p=%d x=%d: %d want %d", p, x, got, x%p)
			}
		}
	}
}

// TestElemOpsMatchMontgomery compares the scalar element ops against the
// existing Montgomery implementation on every pair, for each target prime.
func TestElemOpsMatchMontgomery(t *testing.T) {
	for _, r := range refs {
		f := MustNew(r.p, Scalar)
		for a := uint32(0); a < r.p; a++ {
			for b := uint32(0); b < r.p; b++ {
				x, y := uint8(a), uint8(b)
				if f.AddElem(x, y) != r.add(x, y) || f.SubElem(x, y) != r.sub(x, y) || f.MulElem(x, y) != r.mul(x, y) {
					t.Fatalf("p=%d a=%d b=%d: add %d/%d sub %d/%d mul %d/%d", r.p, a, b,
						f.AddElem(x, y), r.add(x, y), f.SubElem(x, y), r.sub(x, y), f.MulElem(x, y), r.mul(x, y))
				}
			}
		}
	}
}

func randVec(r *rand.Rand, n int, p uint32) []byte {
	v := make([]byte, n)
	for i := range v {
		switch r.IntN(8) {
		case 0:
			v[i] = 0
		case 1:
			v[i] = uint8(p - 1)
		default:
			v[i] = uint8(r.Uint32N(p))
		}
	}
	return v
}

var testLengths = []int{0, 1, 7, 8, 9, 15, 16, 63, 64, 65, 127, 128, 129, 1000, 4099, 100003}

// TestVectorKernelsMatchMontgomery runs every vector kernel, in both modes,
// for p = 31, 61, 127, 251, on lengths that exercise the SWAR body and the
// scalar tail, and compares each element with the Montgomery reference.
func TestVectorKernelsMatchMontgomery(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for _, ref := range refs {
		for _, mode := range modes {
			f := MustNew(ref.p, mode)
			for _, n := range testLengths {
				name := fmt.Sprintf("p=%d/%s/n=%d", ref.p, mode, n)
				a, b, c := randVec(r, n, ref.p), randVec(r, n, ref.p), randVec(r, n, ref.p)
				words := make([]uint64, (n+63)/64+1)
				for i := range words {
					words[i] = r.Uint64()
				}
				bit := func(i int) uint8 { return uint8(words[i>>6] >> (i & 63) & 1) }

				got := make([]byte, n)
				f.Add(got, a, b)
				for i := range got {
					if got[i] != ref.add(a[i], b[i]) {
						t.Fatalf("%s Add[%d]", name, i)
					}
				}
				f.Sub(got, a, b)
				for i := range got {
					if got[i] != ref.sub(a[i], b[i]) {
						t.Fatalf("%s Sub[%d]", name, i)
					}
				}
				f.SubFromBits(got, words, a)
				for i := range got {
					if got[i] != ref.sub(bit(i), a[i]) {
						t.Fatalf("%s SubFromBits[%d]", name, i)
					}
				}
				f.SubFromBits(got, words, nil)
				for i := range got {
					if got[i] != bit(i) {
						t.Fatalf("%s SubFromBits(nil)[%d]", name, i)
					}
				}
				// in place: dst aliases a
				inPlace := append([]byte(nil), a...)
				f.SubFromBits(inPlace, words, inPlace)
				for i := range got {
					if inPlace[i] != ref.sub(bit(i), a[i]) {
						t.Fatalf("%s SubFromBits(in place)[%d]", name, i)
					}
				}
				f.MulAdd(got, a, b, c)
				for i := range got {
					if got[i] != ref.add(ref.mul(a[i], b[i]), c[i]) {
						t.Fatalf("%s MulAdd[%d]", name, i)
					}
				}
				inPlace = append(inPlace[:0], a...)
				f.MulAdd(inPlace, inPlace, b, c)
				for i := range got {
					if inPlace[i] != ref.add(ref.mul(a[i], b[i]), c[i]) {
						t.Fatalf("%s MulAdd(in place)[%d]", name, i)
					}
				}
				f.MulAddConst(got, a, 0, 0)
				for i := range got {
					if got[i] != 0 {
						t.Fatalf("%s MulAddConst(0,0)[%d]", name, i)
					}
				}
				if n > 0 {
					k, cc := uint8(r.Uint32N(ref.p)), uint8(r.Uint32N(ref.p))
					f.MulAddConst(got, a, k, cc)
					for i := range got {
						if got[i] != ref.add(ref.mul(a[i], k), cc) {
							t.Fatalf("%s MulAddConst[%d]", name, i)
						}
					}
				}
				acc := append([]byte(nil), a...)
				if !f.AddValid(acc, b) {
					t.Fatalf("%s AddValid rejected canonical input", name)
				}
				for i := range acc {
					if acc[i] != ref.add(a[i], b[i]) {
						t.Fatalf("%s AddValid[%d]", name, i)
					}
				}
				if !f.Valid(a) {
					t.Fatalf("%s Valid rejected canonical input", name)
				}
				// one noncanonical byte at every position class
				for _, pos := range []int{0, n / 2, n - 1} {
					if n == 0 {
						break
					}
					for _, badv := range []uint8{uint8(ref.p), 255, uint8(ref.p + (255-ref.p)/2)} {
						bad := append([]byte(nil), b...)
						bad[pos] = badv
						if f.Valid(bad) {
							t.Fatalf("%s Valid accepted %d at %d", name, badv, pos)
						}
						if f.AddValid(append([]byte(nil), a...), bad) {
							t.Fatalf("%s AddValid accepted %d at %d", name, badv, pos)
						}
					}
				}
				// zero/nonzero extraction
				z := randVec(r, n, ref.p)
				for i := range z {
					if r.IntN(3) == 0 {
						z[i] = 0
					}
				}
				zw := make([]uint64, (n+63)/64)
				f.NonzeroBits(zw, z)
				bm := make([]byte, (n+7)/8)
				f.NonzeroBitmapMSB(bm, z)
				cnt := 0
				for i := range z {
					nz := z[i] != 0
					if nz {
						cnt++
					}
					if (zw[i>>6]>>(i&63)&1 == 1) != nz {
						t.Fatalf("%s NonzeroBits[%d]", name, i)
					}
					if (bm[i>>3]&(0x80>>(i&7)) != 0) != nz {
						t.Fatalf("%s NonzeroBitmapMSB[%d]", name, i)
					}
				}
				for i := n; i < len(zw)*64; i++ {
					if zw[i>>6]>>(i&63)&1 != 0 {
						t.Fatalf("%s NonzeroBits set bit %d past n", name, i)
					}
				}
				if got := f.CountNonzero(z); got != cnt {
					t.Fatalf("%s CountNonzero %d want %d", name, got, cnt)
				}
			}
		}
	}
}

// TestModesAgreeAllModuli runs the vector kernels in both modes for every odd
// modulus 3..255 on random data and checks the two modes agree byte for byte.
func TestModesAgreeAllModuli(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for _, p := range oddModuli() {
		s, w := MustNew(p, Scalar), MustNew(p, SWAR)
		n := 1031
		a, b, c := randVec(r, n, p), randVec(r, n, p), randVec(r, n, p)
		words := []uint64{r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64()}
		x, y := make([]byte, n), make([]byte, n)
		for _, k := range []struct {
			name string
			run  func(f *Field, d []byte)
		}{
			{"Add", func(f *Field, d []byte) { f.Add(d, a, b) }},
			{"Sub", func(f *Field, d []byte) { f.Sub(d, a, b) }},
			{"SubFromBits", func(f *Field, d []byte) { f.SubFromBits(d, words, a) }},
			{"MulAdd", func(f *Field, d []byte) { f.MulAdd(d, a, b, c) }},
			{"AddValid", func(f *Field, d []byte) { copy(d, a); f.AddValid(d, b) }},
		} {
			k.run(s, x)
			k.run(w, y)
			for i := range x {
				if x[i] != y[i] || uint32(x[i]) >= p {
					t.Fatalf("p=%d %s[%d]: scalar %d swar %d", p, k.name, i, x[i], y[i])
				}
			}
		}
	}
}
