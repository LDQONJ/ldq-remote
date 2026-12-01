package tunnel

import "errors"

// GF(2^8) systematic Cauchy Reed-Solomon erasure coding.
// Uses AES-style primitive polynomial x^8 + x^4 + x^3 + x^2 + 1 (0x11d) with generator 2.

const (
	rsMaxDataShards   = 64
	rsMaxParityShards = 32
)

var (
	gfExp [512]byte
	gfLog [256]byte
	gfInv [256]byte
	gfMul [256][256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
	for a := 1; a < 256; a++ {
		gfInv[a] = gfExp[255-int(gfLog[a])]
		for b := 1; b < 256; b++ {
			gfMul[a][b] = gfExp[int(gfLog[a])+int(gfLog[b])]
		}
	}
}

// rsCauchyCoeff returns the generator matrix entry at parity row p (0 <= p < rsMaxParityShards)
// and data column j (0 <= j < dataShards).
// Offset y_j by rsMaxParityShards ensures parityIndex < rsMaxParityShards never collides
// with y_j = rsMaxParityShards + j, so any incremental parity index p in [0, rsMaxParityShards)
// works without changing existing rows when NACKs request additional parity shards.
func rsCauchyCoeff(parityIdx, dataCol int) byte {
	return gfInv[byte(parityIdx)^byte(rsMaxParityShards+dataCol)]
}

func gfAddMulSlice(dst, src []byte, coeff byte) {
	if coeff == 0 {
		return
	}
	if coeff == 1 {
		for i := range dst {
			dst[i] ^= src[i]
		}
		return
	}
	row := &gfMul[coeff]
	for i := range dst {
		dst[i] ^= row[src[i]]
	}
}

func encodeRSParityShard(data [][]byte, shardSize, parityIdx int) ([]byte, error) {
	k := len(data)
	if k <= 0 || k > rsMaxDataShards {
		return nil, errors.New("invalid RS data shard count")
	}
	if parityIdx < 0 || parityIdx >= rsMaxParityShards {
		return nil, errors.New("invalid RS parity shard index")
	}
	out := make([]byte, shardSize)
	for j := 0; j < k; j++ {
		gfAddMulSlice(out, data[j], rsCauchyCoeff(parityIdx, j))
	}
	return out, nil
}

func encodeRSParity(data [][]byte, parityCount int) ([][]byte, error) {
	k := len(data)
	if k <= 0 || k > rsMaxDataShards || parityCount < 0 || parityCount > rsMaxParityShards {
		return nil, errors.New("invalid RS parameters")
	}
	if parityCount == 0 {
		return nil, nil
	}
	shardSize := len(data[0])
	for j := 1; j < k; j++ {
		if len(data[j]) != shardSize {
			return nil, errors.New("mismatched RS shard lengths")
		}
	}
	parity := make([][]byte, parityCount)
	for p := 0; p < parityCount; p++ {
		s, err := encodeRSParityShard(data, shardSize, p)
		if err != nil {
			return nil, err
		}
		parity[p] = s
	}
	return parity, nil
}

// decodeRS reconstructs missing data shards shards[0..dataCount-1] in place using any
// dataCount non-nil shards present across shards[0..len(shards)-1].
func decodeRS(shards [][]byte, dataCount int) error {
	if dataCount <= 0 || dataCount > rsMaxDataShards || len(shards) < dataCount || len(shards) > dataCount+rsMaxParityShards {
		return errors.New("invalid RS decode layout")
	}

	missingData := false
	shardSize := -1
	avail := make([]int, 0, dataCount)
	for idx, s := range shards {
		if s == nil {
			if idx < dataCount {
				missingData = true
			}
			continue
		}
		if shardSize < 0 {
			shardSize = len(s)
		} else if len(s) != shardSize {
			return errors.New("mismatched RS shard length in decode")
		}
		if len(avail) < dataCount {
			avail = append(avail, idx)
		}
	}
	if !missingData {
		return nil
	}
	if len(avail) < dataCount || shardSize < 0 {
		return errors.New("insufficient RS shards for recovery")
	}

	// Build augmented matrix [M | I] of size k x (2k) for Gauss-Jordan inversion over GF(2^8).
	k := dataCount
	mat := make([][]byte, k)
	for r := 0; r < k; r++ {
		row := make([]byte, 2*k)
		srcIdx := avail[r]
		if srcIdx < k {
			row[srcIdx] = 1
		} else {
			pIdx := srcIdx - k
			for c := 0; c < k; c++ {
				row[c] = rsCauchyCoeff(pIdx, c)
			}
		}
		row[k+r] = 1
		mat[r] = row
	}

	for col := 0; col < k; col++ {
		pivot := -1
		for r := col; r < k; r++ {
			if mat[r][col] != 0 {
				pivot = r
				break
			}
		}
		if pivot < 0 {
			return errors.New("singular RS decode matrix")
		}
		if pivot != col {
			mat[col], mat[pivot] = mat[pivot], mat[col]
		}
		inv := gfInv[mat[col][col]]
		if inv != 1 {
			invRow := &gfMul[inv]
			for j := col; j < 2*k; j++ {
				mat[col][j] = invRow[mat[col][j]]
			}
		}
		for r := 0; r < k; r++ {
			if r == col || mat[r][col] == 0 {
				continue
			}
			factor := mat[r][col]
			fRow := &gfMul[factor]
			for j := col; j < 2*k; j++ {
				mat[r][j] ^= fRow[mat[col][j]]
			}
		}
	}

	for dst := 0; dst < k; dst++ {
		if shards[dst] != nil {
			continue
		}
		recovered := make([]byte, shardSize)
		for src := 0; src < k; src++ {
			coeff := mat[dst][k+src]
			if coeff != 0 {
				gfAddMulSlice(recovered, shards[avail[src]], coeff)
			}
		}
		shards[dst] = recovered
	}
	return nil
}
