package mycrypto

import (
    "crypto/aes"
    "crypto/cipher"
    "crypto/rand"
    "encoding/binary"
    "log"
    "sync"

    bloom "github.com/bits-and-blooms/bloom/v3"
    "psu/modp"
)

// SampleBytes is how many PRG bytes are consumed to produce one random field
// element. It is deliberately wider than a field element: q is only 6 bits, so
// reducing a short draw mod q would be badly biased (a single byte gives a
// 256 mod 61 = 12 in 256, i.e. ~4.7%, skew towards the low residues). Reducing
// a 64-bit draw leaves a bias of at most q/2^64 ~= 2^-58, which is negligible
// even summed over every element in a run.
//
// This is a local-computation width only. Field elements on the wire are one
// byte each; see elemBytes in the server package.
const SampleBytes = 8

// TreeDepth is the number of reconstruction layers, including the exact final
// suffix layer.
func TreeDepth(inputLen, bitsPerLayer int) int {
    return (inputLen + bitsPerLayer - 1) / bitsPerLayer
}

// FinalSuffixBits is the width of the exact final reconstruction layer.
func FinalSuffixBits(inputLen, bitsPerLayer int) int {
    if remainder := inputLen % bitsPerLayer; remainder != 0 {
        return remainder
    }
    return bitsPerLayer
}

// numNonzero is the number of nonzero field elements, used to draw the Beaver
// mask b uniformly from F_q \ {0}.
var numNonzero = modp.Modulus().Uint64() - 1

// randElement reduces SampleBytes of PRG output into a uniform field element.
func randElement(z *modp.Element, raw []byte) {
    z.SetUint64(binary.BigEndian.Uint64(raw))
}

// randNonzeroElement reduces SampleBytes of PRG output into a field element
// drawn uniformly from the nonzero elements. Mapping into 1 + [0, q-1) keeps
// the draw uniform, unlike clamping a zero result up to one.
func randNonzeroElement(z *modp.Element, raw []byte) {
    z.SetUint64(1 + binary.BigEndian.Uint64(raw)%numNonzero)
}



//expand a seed using aes in CTR mode
func AesPRG(msgLen, numThreads int, seed []byte) []byte {

    baseChunk := msgLen / numThreads
    extraBytes := msgLen % numThreads
    maxChunk := baseChunk
    if extraBytes > 0 {
        maxChunk++
    }

    ct := make([]byte, msgLen)
    c, err := aes.NewCipher(seed)
    if err != nil {
        log.Println("Couldn't inititate new cipher")
        panic(err)
    }

    empty := make([]byte, maxChunk)
    blocker := make(chan int)
    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraBytes {
            size++
        }
        end := start + size
        go func(s, e int) {
            iv := make([]byte, 16)
            iv[0] = byte(s & 0xff)
            iv[1] = byte((s >> 8) & 0xff)
            iv[2] = byte((s >> 16) & 0xff)
            iv[3] = byte((s >> 24) & 0xff)
            ctr := cipher.NewCTR(c, iv)
            ctr.XORKeyStream(ct[s:e], empty[:e-s])
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }

    return ct
}

//splits a message into additive shares mod a prime
func Share(numShares, numThreads int, msg []modp.Element) [][]modp.Element {
    numBlocks := len(msg)
    shares := make([][]modp.Element, numShares)
    for i := range shares {
        shares[i] = make([]modp.Element, numBlocks)
    }
    if numShares == 1 || numBlocks == 0 {
        copy(shares[0], msg)
        return shares
    }

    seed := make([]byte, 16)
    if _, err := rand.Read(seed); err != nil {
        panic(err)
    }
    // raw layout: share i (1-indexed) occupies
    // [(i-1)*numBlocks*SampleBytes, i*numBlocks*SampleBytes)
    raw := AesPRG((numShares-1)*numBlocks*SampleBytes, numThreads, seed)

    baseChunk := numBlocks / numThreads
    extraBlocks := numBlocks % numThreads
    blocker := make(chan int, numThreads)

    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraBlocks {
            size++
        }
        end := start + size
        go func(s, e int) {
            for j := s; j < e; j++ {
                shares[0][j] = msg[j]
                for i := 1; i < numShares; i++ {
                    offset := ((i-1)*numBlocks + j) * SampleBytes
                    randElement(&shares[i][j], raw[offset:offset+SampleBytes])
                    shares[0][j].Sub(&shares[0][j], &shares[i][j])
                }
            }
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }

    return shares
}

//combine additive shares to recover message
func Merge(numThreads int, shares [][]modp.Element) []modp.Element {

    numShares := len(shares)
    numBlocks := len(shares[0])

    for i := 1; i < numShares; i++ {
        if len(shares[i]) != numBlocks {
            panic("messages being merged have different lengths")
        }
    }

    elements := make([]modp.Element, numBlocks)

    baseChunk := numBlocks / numThreads
    extraBlocks := numBlocks % numThreads
    blocker := make(chan int, numThreads)

    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraBlocks {
            size++
        }
        end := start + size
        go func(s, e int) {
            for j := s; j < e; j++ {
                elements[j] = shares[0][j]
                for i := 1; i < numShares; i++ {
                    elements[j].Add(&elements[j], &shares[i][j])
                }
            }
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }

    return elements
}

func GenBeavers(numBeavers, numShares, numThreads int, seed []byte) ([][]modp.Element, [][]modp.Element, [][]modp.Element) {

    baseChunk := numBeavers / numThreads
    extraBeavers := numBeavers % numThreads

    raw := AesPRG(2*SampleBytes*numBeavers, numThreads, seed)

    a := make([]modp.Element, numBeavers)
    b := make([]modp.Element, numBeavers)
    c := make([]modp.Element, numBeavers)

    blocker := make(chan int)
    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraBeavers {
            size++
        }
        end := start + size
        go func(s, e int) {
            for i := s; i < e; i++ {
                randElement(&a[i], raw[SampleBytes*i:SampleBytes*(i+1)])
                // b is the multiplicative mask: the value opened at the end of
                // the protocol is b*x, and a set bloom position is recognised
                // by being nonzero. A zero b would silently turn a set position
                // into an unset one, so b is drawn from the nonzero elements.
                // a needs no such treatment -- it only masks x in the opened
                // epsilon = x - a, and forcing it nonzero would instead leak
                // that x != epsilon, which is a real 1-in-q hint at this size.
                randNonzeroElement(&b[i], raw[SampleBytes*(numBeavers+i):SampleBytes*(numBeavers+i+1)])
                c[i].Mul(&a[i], &b[i])
            }
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }

    return Share(numShares, numThreads, a), Share(numShares, numThreads, b), Share(numShares, numThreads, c)
}

// SeedBytes is the AES key length of a per-party share seed.
const SeedBytes = 16

// ExpandShare derives a party's additive share of numElems field elements from
// its seed. It must be called with the same numElems and numThreads used by
// subtractSeededShares on party 0: AesPRG partitions its keystream by thread,
// so the expansion is only reproducible under an identical split.
func ExpandShare(numElems, numThreads int, seed []byte) []modp.Element {
    share := make([]modp.Element, numElems)
    if numElems == 0 {
        return share
    }
    raw := AesPRG(SampleBytes*numElems, numThreads, seed)

    baseChunk := numElems / numThreads
    extraElts := numElems % numThreads
    blocker := make(chan int)
    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraElts {
            size++
        }
        end := start + size
        go func(s, e int) {
            for j := s; j < e; j++ {
                randElement(&share[j], raw[SampleBytes*j:SampleBytes*(j+1)])
            }
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }

    return share
}

// subtractSeededShares turns the plaintext vector acc into party 0's additive
// share by subtracting every other party's seeded share, so that acc plus all
// ExpandShare(seeds[i]) recovers the original value. seeds[0] is ignored. Only
// one peer expansion is resident at a time, so peak memory is independent of
// the number of parties.
func subtractSeededShares(acc []modp.Element, numThreads int, seeds [][]byte) {
    n := len(acc)
    if n == 0 {
        return
    }

    baseChunk := n / numThreads
    extraElts := n % numThreads
    blocker := make(chan int)

    for i := 1; i < len(seeds); i++ {
        raw := AesPRG(SampleBytes*n, numThreads, seeds[i])
        start := 0
        for t := 0; t < numThreads; t++ {
            size := baseChunk
            if t < extraElts {
                size++
            }
            end := start + size
            go func(s, e int) {
                var share modp.Element
                for j := s; j < e; j++ {
                    randElement(&share, raw[SampleBytes*j:SampleBytes*(j+1)])
                    acc[j].Sub(&acc[j], &share)
                }
                blocker <- 1
            }(start, end)
            start = end
        }
        for t := 0; t < numThreads; t++ {
            <-blocker
        }
    }
}

// GenBeaversSeeded generates numBeavers triples and returns only party 0's
// shares of a, b and c. Party i >= 1 never receives its shares over the wire:
// they are defined as ExpandShare(numBeavers, numThreads, seedsA[i]) and so on,
// so party 0 sends three 16-byte seeds instead of three full share vectors.
// Party 0's own share is the correction term and is computed in place, which
// keeps its footprint flat in numShares rather than quadratic.
func GenBeaversSeeded(numBeavers, numThreads int, seed []byte, seedsA, seedsB, seedsC [][]byte) ([]modp.Element, []modp.Element, []modp.Element) {

    baseChunk := numBeavers / numThreads
    extraBeavers := numBeavers % numThreads

    raw := AesPRG(2*SampleBytes*numBeavers, numThreads, seed)

    a := make([]modp.Element, numBeavers)
    b := make([]modp.Element, numBeavers)
    c := make([]modp.Element, numBeavers)

    blocker := make(chan int)
    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraBeavers {
            size++
        }
        end := start + size
        go func(s, e int) {
            for i := s; i < e; i++ {
                randElement(&a[i], raw[SampleBytes*i:SampleBytes*(i+1)])
                // b is the multiplicative mask: the value opened at the end of
                // the protocol is b*x, and a set bloom position is recognised
                // by being nonzero. A zero b would silently turn a set position
                // into an unset one, so b is drawn from the nonzero elements.
                // a needs no such treatment -- it only masks x in the opened
                // epsilon = x - a, and forcing it nonzero would instead leak
                // that x != epsilon, which is a real 1-in-q hint at this size.
                randNonzeroElement(&b[i], raw[SampleBytes*(numBeavers+i):SampleBytes*(numBeavers+i+1)])
                c[i].Mul(&a[i], &b[i])
            }
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }
    raw = nil // release before expanding peer shares

    subtractSeededShares(a, numThreads, seedsA)
    subtractSeededShares(b, numThreads, seedsB)
    subtractSeededShares(c, numThreads, seedsC)

    return a, b, c
}

// FakeTripleSeeds defines party 0's benchmark-only Beaver pool. These values
// are deterministic and fast to expand, not cryptographically pseudorandom.
type FakeTripleSeeds struct {
    MasterA uint64
    MasterB uint64
}

func splitMix64(x uint64) uint64 {
    x += 0x9e3779b97f4a7c15
    x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
    x = (x ^ (x >> 27)) * 0x94d049bb133111eb
    return x ^ (x >> 31)
}

func fakeElement(z *modp.Element, seed uint64, index int, nonzero bool) {
    value := splitMix64(seed + uint64(index)*0x9e3779b97f4a7c15)
    if nonzero {
        z.SetUint64(1 + value%(modp.Modulus().Uint64()-1))
    } else {
        z.SetUint64(value % modp.Modulus().Uint64())
    }
}

// GenFakeBeaversSeeded generates the complete benchmark-only triple at party
// 0. Every worker's additive shares are virtual zeros.
func GenFakeBeaversSeeded(numBeavers, numThreads int, seeds FakeTripleSeeds) ([]modp.Element, []modp.Element, []modp.Element) {
    a := make([]modp.Element, numBeavers)
    b := make([]modp.Element, numBeavers)
    c := make([]modp.Element, numBeavers)
    if numThreads < 1 {
        numThreads = 1
    }
    parallelRanges(numBeavers, numThreads, func(_ int, start, end int) {
        for i := start; i < end; i++ {
            fakeElement(&a[i], seeds.MasterA, i, false)
            fakeElement(&b[i], seeds.MasterB, i, true)
            c[i].Mul(&a[i], &b[i])
        }
    })
    return a, b, c
}

// BeaverRandomizeVirtualZero preserves the worker-side product loop and vector
// length while using benchmark-only b=0 and c=0 shares.
func BeaverRandomizeVirtualZero(epsilon []modp.Element, numThreads int) []modp.Element {
    result := make([]modp.Element, len(epsilon))
    if numThreads < 1 {
        numThreads = 1
    }
    parallelRanges(len(epsilon), numThreads, func(_ int, start, end int) {
        var zero modp.Element
        for i := start; i < end; i++ {
            result[i].Mul(&epsilon[i], &zero)
            result[i].Add(&result[i], &zero)
        }
    })
    return result
}


func BeaverRandomizeInto(dst, b, c, epsilon []modp.Element, numThreads int) {
    n := len(dst)
    baseChunk := n / numThreads
    extraElts := n % numThreads

    blocker := make(chan int)
    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraElts {
            size++
        }
        end := start + size
        go func(s, e int) {
            for i := s; i < e; i++ {
                dst[i].Mul(&epsilon[i], &b[i])
                dst[i].Add(&dst[i], &c[i])
            }
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }
}

func BeaverRandomize(b, c, epsilon []modp.Element, numThreads int) []modp.Element {
    result := make([]modp.Element, len(b))
    BeaverRandomizeInto(result, b, c, epsilon, numThreads)
    return result
}


// BloomToField encodes a bloom filter as a vector of field elements, one per
// bit position: a set bit becomes 1 and an unset bit stays 0.
//
// Each party's vector is treated as an additive share, so the merged value at a
// position is the number of parties that set it -- at most Parties, which is far
// below q, so a position set by at least one party can never wrap around to
// zero. That makes the union exact. (The earlier encoding used a random element
// per set bit, which admitted a 1-in-q chance of several parties' values summing
// to zero and dropping a position from the union.)
func BloomToField(bf *bloom.BloomFilter, numThreads int) []modp.Element {

    bs := bf.BitSet()
    n := int(bs.Len())

    fieldBloom := make([]modp.Element, n)
    if n == 0 {
        return fieldBloom
    }

    baseChunk := n / numThreads
    extraBits := n % numThreads

    blocker := make(chan int, numThreads)
    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraBits {
            size++
        }
        end := start + size
        go func(s, e int) {
            for i := s; i < e; i++ {
                if bs.Test(uint(i)) {
                    fieldBloom[i].SetOne()
                }
            }
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }

    return fieldBloom
}


func BloomFromField(k, numThreads int, fieldBloom []modp.Element) *bloom.BloomFilter {

    length := len(fieldBloom)
    bf := bloom.New(uint(length), uint(k))
    bs := bf.BitSet()

    // distribute work by 64-bit words so goroutines never share a word
    numWords := (length + 63) / 64
    baseWords := numWords / numThreads
    extraWords := numWords % numThreads

    var zero modp.Element
    blocker := make(chan int)
    wordStart := 0
    for t := 0; t < numThreads; t++ {
        words := baseWords
        if t < extraWords {
            words++
        }
        startBit := wordStart * 64
        endBit := (wordStart + words) * 64
        if endBit > length {
            endBit = length
        }
        wordStart += words
        go func(start, end int) {
            for i := start; i < end; i++ {
                if fieldBloom[i] != zero {
                    bs.Set(uint(i))
                }
            }
            blocker <- 1
        }(startBit, endBit)
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }

    return bf
}



// unpackBitsInto unpacks into a caller-supplied buffer, avoiding allocation.
func unpackBitsInto(packed []byte, dst []byte) {
    for i := range dst {
        dst[i] = (packed[i/8] >> (7 - uint(i%8))) & 1
    }
}

// packBitsInto packs into a caller-supplied buffer, avoiding allocation.
func packBitsInto(bits []byte, dst []byte) {
    for i := range dst {
        dst[i] = 0
    }
    for i, b := range bits {
        if b != 0 {
            dst[i/8] |= 1 << (7 - uint(i%8))
        }
    }
}

type packedWorkerResult struct {
    arena []byte
    count int
}

// BloomTree generates and probes candidates together so rejected children are
// never materialized. Work is divided into stable ranges, preserving candidate
// order regardless of the number of workers.
func BloomTree(bfs []*bloom.BloomFilter, numThreads, bitsPerLayer, bitLength int) [][]byte {
    if numThreads < 1 {
        numThreads = 1
    }

    var activePrefixes [][]byte
    for bfIdx, bf := range bfs {
        prefixBits := (bfIdx + 1) * bitsPerLayer
        numCandidates := 1 << prefixBits
        if activePrefixes != nil {
            numCandidates = len(activePrefixes) * (1 << bitsPerLayer)
        }

        packedLen := (prefixBits + 7) / 8
        localResults := make([]packedWorkerResult, numThreads)
        usedWorkers := parallelRanges(numCandidates, numThreads, func(worker, start, end int) {
            arena := make([]byte, 0, (end-start)*packedLen/8)
            candidate := make([]byte, packedLen)
            for index := start; index < end; index++ {
                clear(candidate)
                if activePrefixes == nil {
                    value := index << (packedLen*8 - prefixBits)
                    for byteIndex := packedLen - 1; byteIndex >= 0; byteIndex-- {
                        candidate[byteIndex] = byte(value)
                        value >>= 8
                    }
                } else {
                    parentIndex := index >> bitsPerLayer
                    suffix := index & ((1 << bitsPerLayer) - 1)
                    copy(candidate, activePrefixes[parentIndex])
                    setPackedSuffix(candidate, prefixBits-bitsPerLayer, bitsPerLayer, suffix)
                }
                if bf.Test(candidate) {
                    arena = append(arena, candidate...)
                }
            }
            localResults[worker] = packedWorkerResult{arena: arena, count: len(arena) / packedLen}
        })

        counts := make([]int, usedWorkers+1)
        byteCounts := make([]int, usedWorkers+1)
        for worker := 0; worker < usedWorkers; worker++ {
            counts[worker+1] = counts[worker] + localResults[worker].count
            byteCounts[worker+1] = byteCounts[worker] + len(localResults[worker].arena)
        }
        arena := make([]byte, byteCounts[usedWorkers])
        surviving := make([][]byte, counts[usedWorkers])
        for worker := 0; worker < usedWorkers; worker++ {
            copy(arena[byteCounts[worker]:byteCounts[worker+1]], localResults[worker].arena)
            for j := 0; j < localResults[worker].count; j++ {
                index := counts[worker] + j
                byteIndex := byteCounts[worker] + j*packedLen
                surviving[index] = arena[byteIndex : byteIndex+packedLen]
            }
        }
        activePrefixes = surviving
    }

    if len(bfs) == 0 {
        return nil
    }
    outputLen := (bitLength + 7) / 8
    if len(activePrefixes) == 0 || len(activePrefixes[0]) == outputLen {
        return activePrefixes
    }
    candidates := make([][]byte, len(activePrefixes))
    for i, prefix := range activePrefixes {
        candidates[i] = make([]byte, outputLen)
        copy(candidates[i], prefix)
    }
    return candidates
}

func parallelRanges(items, workers int, work func(worker, start, end int)) int {
    if items == 0 {
        return 0
    }
    if workers > items {
        workers = items
    }
    var wait sync.WaitGroup
    wait.Add(workers)
    start := 0
    for worker := 0; worker < workers; worker++ {
        size := items / workers
        if worker < items%workers {
            size++
        }
        end := start + size
        go func(worker, start, end int) {
            defer wait.Done()
            work(worker, start, end)
        }(worker, start, end)
        start = end
    }
    wait.Wait()
    return workers
}

func setPackedSuffix(dst []byte, prefixBits, suffixBits, suffix int) {
    for bit := 0; bit < suffixBits; bit++ {
        if suffix&(1<<(suffixBits-1-bit)) != 0 {
            position := prefixBits + bit
            dst[position/8] |= 1 << (7 - uint(position%8))
        }
    }
}


func LastLayer(candidates [][]byte, inputs map[string]bool, numThreads, bitsPerLayer, bitLength int) []modp.Element {

    numSuffixes := 1 << bitsPerLayer
    prefixBits := bitLength - bitsPerLayer

    // precompute all bit strings of length bitsPerLayer
    allSuffixes := make([][]byte, numSuffixes)
    for i := 0; i < numSuffixes; i++ {
        s := make([]byte, bitsPerLayer)
        for b := 0; b < bitsPerLayer; b++ {
            s[b] = byte((i >> (bitsPerLayer - 1 - b)) & 1)
        }
        allSuffixes[i] = s
    }

    total := len(candidates) * numSuffixes
    lastLayerShare := make([]modp.Element, total)
    if total == 0 {
        return lastLayerShare
    }

    baseChunk := len(candidates) / numThreads
    extraCandidates := len(candidates) % numThreads
    blocker := make(chan int, numThreads)

    start := 0
    for t := 0; t < numThreads; t++ {
        size := baseChunk
        if t < extraCandidates {
            size++
        }
        end := start + size
        go func(s, e int) {
            fullBits := make([]byte, bitLength)
            candidateBits := make([]byte, prefixBits)
            packedBuf := make([]byte, (bitLength+7)/8)
            for i := s; i < e; i++ {
                unpackBitsInto(candidates[i], candidateBits)
                copy(fullBits, candidateBits)
                for j, suffix := range allSuffixes {
                    copy(fullBits[prefixBits:], suffix)
                    packBitsInto(fullBits, packedBuf)
                    if inputs[string(packedBuf)] {
                        idx := i*numSuffixes + j
                        lastLayerShare[idx].SetOne()
                    }
                }
            }
            blocker <- 1
        }(start, end)
        start = end
    }
    for t := 0; t < numThreads; t++ {
        <-blocker
    }

    return lastLayerShare
}
