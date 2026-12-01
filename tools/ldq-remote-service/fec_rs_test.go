package tunnel

import (
	"bytes"
	"math/rand"
	"testing"
)

func TestCauchyRSEncodeDecodeAllPatterns(t *testing.T) {
	rng := rand.New(rand.NewSource(42))

	cases := []struct {
		k, m, sz int
	}{
		{1, 2, 17},
		{2, 2, 64},
		{6, 3, 1100},
		{12, 5, 1100},
		{24, 10, 1100},
		{32, 12, 512},
	}

	for _, tc := range cases {
		orig := make([][]byte, tc.k)
		for i := range orig {
			orig[i] = make([]byte, tc.sz)
			rng.Read(orig[i])
		}
		parity, err := encodeRSParity(orig, tc.m)
		if err != nil {
			t.Fatalf("encodeRSParity(%d,%d): %v", tc.k, tc.m, err)
		}

		for trial := 0; trial < 20; trial++ {
			shards := make([][]byte, tc.k+tc.m)
			for i := 0; i < tc.k; i++ {
				shards[i] = append([]byte(nil), orig[i]...)
			}
			for i := 0; i < tc.m; i++ {
				shards[tc.k+i] = append([]byte(nil), parity[i]...)
			}

			// Drop up to tc.m arbitrary shards (data + parity mixed).
			perm := rng.Perm(tc.k + tc.m)
			dropCount := tc.m
			if trial == 0 {
				dropCount = tc.m // worst-case boundary: keep exactly tc.k shards
			}
			for d := 0; d < dropCount; d++ {
				shards[perm[d]] = nil
			}
			if err := decodeRS(shards, tc.k); err != nil {
				t.Fatalf("decodeRS(%d,%d) trial %d failed: %v", tc.k, tc.m, trial, err)
			}
			for i := 0; i < tc.k; i++ {
				if !bytes.Equal(shards[i], orig[i]) {
					t.Fatalf("mismatch at (%d,%d) trial %d shard %d", tc.k, tc.m, trial, i)
				}
			}
		}

		// Insufficient shards (> m dropped) must cleanly report an error.
		tooFew := make([][]byte, tc.k+tc.m)
		for i := 0; i < tc.k-1; i++ {
			tooFew[i] = append([]byte(nil), orig[i]...)
		}
		if err := decodeRS(tooFew, tc.k); err == nil {
			t.Fatalf("expected error with only %d/%d shards", tc.k-1, tc.k)
		}
	}
}
