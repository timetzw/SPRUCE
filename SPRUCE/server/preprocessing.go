package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"

	"psu/modp"
)

// prepMagic identifies files written by preprocessing/spruce_prep -out.
const prepMagic = "SPRPREP1"

// loadPreprocessing reads this party's additive shares of the single-side
// random triples ([a], [b], [c = a*b]) produced by ../preprocessing. The file
// layout is: 8-byte magic, u32 field, u32 parties, u32 party, u64 count
// (little-endian), then count bytes each of a, b and c, each in [0, q).
//
// Triples are consumed in file order, which is also the order SPRUCE uses
// them: Bloom prefix layers first, then the final layer. The first need
// triples are returned; the file may hold more.
func loadPreprocessing(path string, params Params, partyNum, need int) ([]byte, []byte, []byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)

	var hdr [28]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, nil, nil, fmt.Errorf("reading header: %w", err)
	}
	if string(hdr[:8]) != prepMagic {
		return nil, nil, nil, fmt.Errorf("bad magic %q", hdr[:8])
	}
	fileField := binary.LittleEndian.Uint32(hdr[8:12])
	parties := binary.LittleEndian.Uint32(hdr[12:16])
	party := binary.LittleEndian.Uint32(hdr[16:20])
	count := binary.LittleEndian.Uint64(hdr[20:28])
	if q := modp.Modulus().Uint64(); uint64(fileField) != q {
		return nil, nil, nil, fmt.Errorf("file field %d != SPRUCE field %d", fileField, q)
	}
	if int(parties) != params.Parties || int(party) != partyNum {
		return nil, nil, nil, fmt.Errorf("file is for party %d of %d, this is party %d of %d", party, parties, partyNum, params.Parties)
	}
	if count < uint64(need) {
		return nil, nil, nil, fmt.Errorf("file holds %d triples, SPRUCE reserves %d", count, need)
	}

	// Columns are stored back to back. Each one is read straight into the
	// online phase's 1-byte representation (the file already holds canonical
	// bytes) and its unused tail is skipped.
	read := func() ([]byte, error) {
		out := make([]byte, need)
		if _, err := io.ReadFull(r, out); err != nil {
			return nil, err
		}
		if !field.Valid(out) {
			return nil, errNoncanonical()
		}
		if _, err := io.CopyN(io.Discard, r, int64(count)-int64(need)); err != nil {
			return nil, err
		}
		return out, nil
	}
	a, err := read()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading a: %w", err)
	}
	b, err := read()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading b: %w", err)
	}
	c, err := read()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reading c: %w", err)
	}
	return a, b, c, nil
}
