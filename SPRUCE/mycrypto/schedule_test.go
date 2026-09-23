package mycrypto

import "testing"

func TestReconstructionSchedule(t *testing.T) {
	tests := []struct {
		inputLen, bitsPerLayer int
		depth, finalSuffix     int
	}{
		{128, 4, 32, 4},
		{126, 4, 32, 2},
		{128, 5, 26, 3},
		{130, 8, 17, 2},
	}
	for _, test := range tests {
		if got := TreeDepth(test.inputLen, test.bitsPerLayer); got != test.depth {
			t.Errorf("TreeDepth(%d, %d) = %d, want %d", test.inputLen, test.bitsPerLayer, got, test.depth)
		}
		if got := FinalSuffixBits(test.inputLen, test.bitsPerLayer); got != test.finalSuffix {
			t.Errorf("FinalSuffixBits(%d, %d) = %d, want %d", test.inputLen, test.bitsPerLayer, got, test.finalSuffix)
		}
	}
}
