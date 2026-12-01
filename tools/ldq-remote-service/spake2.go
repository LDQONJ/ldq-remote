package tunnel

import (
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"

	"golang.org/x/crypto/argon2"
)

// RFC 9382 Appendix B compressed generator points for P-256 SPAKE2.
const (
	spake2P256MHex = "02886e2f97ace46e55ba9dd7242579f2993b64e16ef3dcab95afd497333d8fa12f"
	spake2P256NHex = "03d8bbd6c639c62937b04d997f38c3770719c629d7014d49a24b4f98baa1292b49"
)

var (
	spake2Curve   = elliptic.P256()
	spake2MX      *big.Int
	spake2MY      *big.Int
	spake2NX      *big.Int
	spake2NY      *big.Int
	spake2InitErr error
)

func init() {
	mBytes := mustDecodeHexBytes(spake2P256MHex)
	nBytes := mustDecodeHexBytes(spake2P256NHex)
	spake2MX, spake2MY = elliptic.UnmarshalCompressed(spake2Curve, mBytes)
	spake2NX, spake2NY = elliptic.UnmarshalCompressed(spake2Curve, nBytes)
	if isP256Infinity(spake2MX, spake2MY) || !spake2Curve.IsOnCurve(spake2MX, spake2MY) ||
		isP256Infinity(spake2NX, spake2NY) || !spake2Curve.IsOnCurve(spake2NX, spake2NY) {
		spake2InitErr = errors.New("invalid RFC 9382 P-256 SPAKE2 constants")
	}
}

func mustDecodeHexBytes(s string) []byte {
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		var v byte
		for j := 0; j < 2; j++ {
			c := s[i*2+j]
			v <<= 4
			switch {
			case c >= '0' && c <= '9':
				v |= c - '0'
			case c >= 'a' && c <= 'f':
				v |= c - 'a' + 10
			case c >= 'A' && c <= 'F':
				v |= c - 'A' + 10
			}
		}
		out[i] = v
	}
	return out
}

func isP256Infinity(x, y *big.Int) bool {
	return x == nil || y == nil || (x.Sign() == 0 && y.Sign() == 0)
}

func unmarshalP256CompressedPoint(raw []byte) (*big.Int, *big.Int, error) {
	if len(raw) != 33 || (raw[0] != 0x02 && raw[0] != 0x03) {
		return nil, nil, errors.New("配对密钥交换数据无效")
	}
	x, y := elliptic.UnmarshalCompressed(spake2Curve, raw)
	if isP256Infinity(x, y) || !spake2Curve.IsOnCurve(x, y) {
		return nil, nil, errors.New("配对密钥交换点校验失败")
	}
	return x, y, nil
}

func marshalP256CompressedPoint(x, y *big.Int) ([]byte, error) {
	if isP256Infinity(x, y) || !spake2Curve.IsOnCurve(x, y) {
		return nil, errors.New("配对密钥交换点无效")
	}
	return elliptic.MarshalCompressed(spake2Curve, x, y), nil
}

func randomP256Scalar() ([]byte, error) {
	order := spake2Curve.Params().N
	orderMinusOne := new(big.Int).Sub(order, big.NewInt(1))
	r, err := rand.Int(rand.Reader, orderMinusOne)
	if err != nil {
		return nil, err
	}
	r.Add(r, big.NewInt(1))
	out := make([]byte, 32)
	r.FillBytes(out)
	return out, nil
}

func deriveSPAKE2PasswordScalar(pinCode string, ekm []byte, clientFP, hostFP string) (wBytes, negWBytes []byte, err error) {
	if spake2InitErr != nil {
		return nil, nil, spake2InitErr
	}
	cleanPin := NormalizePinCode(pinCode)
	if !IsValidPinCode(cleanPin) {
		return nil, nil, errors.New("配对码格式无效")
	}
	if len(ekm) == 0 {
		return nil, nil, errors.New("缺少连接通道绑定密钥")
	}

	h := sha256.New()
	_, _ = h.Write([]byte("ldq-spake2-p256-w-v1|"))
	_, _ = h.Write([]byte(NormalizeFingerprint(hostFP)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(NormalizeFingerprint(clientFP)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write(ekm)
	salt := h.Sum(nil)

	rawW := argon2.IDKey([]byte(cleanPin), salt, 2, 16*1024, 1, 40)
	defer clear(rawW)

	order := spake2Curve.Params().N
	orderMinusOne := new(big.Int).Sub(order, big.NewInt(1))
	wInt := new(big.Int).SetBytes(rawW)
	wInt.Mod(wInt, orderMinusOne)
	wInt.Add(wInt, big.NewInt(1)) // [1, order-1]

	wBytes = make([]byte, 32)
	wInt.FillBytes(wBytes)

	negWInt := new(big.Int).Sub(order, wInt)
	negWBytes = make([]byte, 32)
	negWInt.FillBytes(negWBytes)
	return wBytes, negWBytes, nil
}

func appendSPAKE2LengthPrefixed(dst, item []byte) []byte {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(item)))
	dst = append(dst, lenBuf[:]...)
	return append(dst, item...)
}

func deriveSPAKE2ConfirmKeys(
	ekm []byte,
	clientFP, hostFP, clientNonce string,
	pABytes, pBBytes, kCompressed, wBytes []byte,
) (kcA, kcB []byte) {
	tt := make([]byte, 0, 512)
	tt = appendSPAKE2LengthPrefixed(tt, []byte("ldq-spake2-p256-v1"))
	tt = appendSPAKE2LengthPrefixed(tt, ekm)
	tt = appendSPAKE2LengthPrefixed(tt, []byte(NormalizeFingerprint(clientFP)))
	tt = appendSPAKE2LengthPrefixed(tt, []byte(NormalizeFingerprint(hostFP)))
	tt = appendSPAKE2LengthPrefixed(tt, []byte(clientNonce))
	tt = appendSPAKE2LengthPrefixed(tt, pABytes)
	tt = appendSPAKE2LengthPrefixed(tt, pBBytes)
	tt = appendSPAKE2LengthPrefixed(tt, kCompressed)
	tt = appendSPAKE2LengthPrefixed(tt, wBytes)

	sum := sha512.Sum512(tt)
	clear(tt)
	ka := sum[32:64]

	macA := hmac.New(sha256.New, ka)
	_, _ = macA.Write([]byte("ldq-spake2-client-confirm"))
	kcA = macA.Sum(nil)

	macB := hmac.New(sha256.New, ka)
	_, _ = macB.Write([]byte("ldq-spake2-host-confirm"))
	kcB = macB.Sum(nil)

	clear(sum[:])
	return kcA, kcB
}

// SPAKE2ClientState holds client-side ephemeral P-256 SPAKE2 state between challenge and finish.
type SPAKE2ClientState struct {
	xBytes      []byte
	wBytes      []byte
	negWBytes   []byte
	ekm         []byte
	clientFP    string
	hostFP      string
	clientNonce string
	pABytes     []byte
}

// StartSPAKE2Client initiates a channel-bound P-256 SPAKE2 exchange for 6-digit PIN pairing.
func StartSPAKE2Client(
	pinCode string,
	ekm []byte,
	clientFP, hostFP, clientNonce string,
) (*SPAKE2ClientState, []byte, error) {
	wBytes, negWBytes, err := deriveSPAKE2PasswordScalar(pinCode, ekm, clientFP, hostFP)
	if err != nil {
		return nil, nil, err
	}
	xBytes, err := randomP256Scalar()
	if err != nil {
		clear(wBytes)
		clear(negWBytes)
		return nil, nil, fmt.Errorf("生成配对临时密钥失败: %w", err)
	}

	xgX, xgY := spake2Curve.ScalarBaseMult(xBytes)
	wmX, wmY := spake2Curve.ScalarMult(spake2MX, spake2MY, wBytes)
	pAX, pAY := spake2Curve.Add(xgX, xgY, wmX, wmY)
	pABytes, err := marshalP256CompressedPoint(pAX, pAY)
	if err != nil {
		clear(xBytes)
		clear(wBytes)
		clear(negWBytes)
		return nil, nil, err
	}

	st := &SPAKE2ClientState{
		xBytes:      xBytes,
		wBytes:      wBytes,
		negWBytes:   negWBytes,
		ekm:         append([]byte(nil), ekm...),
		clientFP:    NormalizeFingerprint(clientFP),
		hostFP:      NormalizeFingerprint(hostFP),
		clientNonce: clientNonce,
		pABytes:     append([]byte(nil), pABytes...),
	}
	return st, pABytes, nil
}

// Finish verifies the host's SPAKE2 point and confirmation MAC, then emits the client confirmation MAC.
func (s *SPAKE2ClientState) Finish(pBBytes, gotHostConfirm []byte) ([]byte, error) {
	if s == nil {
		return nil, errors.New("配对状态无效")
	}
	defer func() {
		clear(s.xBytes)
		clear(s.wBytes)
		clear(s.negWBytes)
		clear(s.ekm)
	}()

	pBX, pBY, err := unmarshalP256CompressedPoint(pBBytes)
	if err != nil {
		return nil, err
	}
	// K = x * (pB - w*N)
	nwnX, nwnY := spake2Curve.ScalarMult(spake2NX, spake2NY, s.negWBytes)
	baseX, baseY := spake2Curve.Add(pBX, pBY, nwnX, nwnY)
	if isP256Infinity(baseX, baseY) {
		return nil, errors.New("配对密钥交换计算无效")
	}
	kX, kY := spake2Curve.ScalarMult(baseX, baseY, s.xBytes)
	kCompressed, err := marshalP256CompressedPoint(kX, kY)
	if err != nil {
		return nil, err
	}
	defer clear(kCompressed)

	kcA, kcB := deriveSPAKE2ConfirmKeys(
		s.ekm, s.clientFP, s.hostFP, s.clientNonce,
		s.pABytes, pBBytes, kCompressed, s.wBytes,
	)
	if len(gotHostConfirm) != len(kcB) || !hmac.Equal(gotHostConfirm, kcB) {
		return nil, errors.New("配对码错误或通道校验失败")
	}
	return kcA, nil
}

// RespondSPAKE2Host responds to a client's P-256 SPAKE2 message A using the host's active PIN.
func RespondSPAKE2Host(
	pinCode string,
	ekm []byte,
	clientFP, hostFP, clientNonce string,
	pABytes []byte,
) (pBBytes, hostConfirm, wantClientConfirm []byte, err error) {
	pAX, pAY, err := unmarshalP256CompressedPoint(pABytes)
	if err != nil {
		return nil, nil, nil, err
	}
	wBytes, negWBytes, err := deriveSPAKE2PasswordScalar(pinCode, ekm, clientFP, hostFP)
	if err != nil {
		return nil, nil, nil, err
	}
	defer clear(wBytes)
	defer clear(negWBytes)

	yBytes, err := randomP256Scalar()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("生成配对临时密钥失败: %w", err)
	}
	defer clear(yBytes)

	ygX, ygY := spake2Curve.ScalarBaseMult(yBytes)
	wnX, wnY := spake2Curve.ScalarMult(spake2NX, spake2NY, wBytes)
	pBX, pBY := spake2Curve.Add(ygX, ygY, wnX, wnY)
	pBBytes, err = marshalP256CompressedPoint(pBX, pBY)
	if err != nil {
		return nil, nil, nil, err
	}

	// K = y * (pA - w*M)
	nwmX, nwmY := spake2Curve.ScalarMult(spake2MX, spake2MY, negWBytes)
	baseX, baseY := spake2Curve.Add(pAX, pAY, nwmX, nwmY)
	if isP256Infinity(baseX, baseY) {
		return nil, nil, nil, errors.New("配对密钥交换点无效")
	}
	kX, kY := spake2Curve.ScalarMult(baseX, baseY, yBytes)
	kCompressed, err := marshalP256CompressedPoint(kX, kY)
	if err != nil {
		return nil, nil, nil, err
	}
	defer clear(kCompressed)

	wantClientConfirm, hostConfirm = deriveSPAKE2ConfirmKeys(
		ekm, clientFP, hostFP, clientNonce,
		pABytes, pBBytes, kCompressed, wBytes,
	)
	return pBBytes, hostConfirm, wantClientConfirm, nil
}
