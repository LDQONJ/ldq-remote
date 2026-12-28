//go:build windows

package tunnel

import (
	"encoding/base64"
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dpapiSecretPrefix  = "dpapi:v1:"
	dpapiSecretEntropy = "ldq-remote-profile-secret-v1"
)

// ProtectProfileSecret encrypts a sensitive desktop profile secret using Windows DPAPI
// bound to the current user account.
func ProtectProfileSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if strings.HasPrefix(plain, dpapiSecretPrefix) {
		return plain, nil
	}
	plainBytes := []byte(plain)
	defer clear(plainBytes)
	entropyBytes := []byte(dpapiSecretEntropy)

	inBlob := windows.DataBlob{
		Size: uint32(len(plainBytes)),
		Data: &plainBytes[0],
	}
	entropyBlob := windows.DataBlob{
		Size: uint32(len(entropyBytes)),
		Data: &entropyBytes[0],
	}
	var outBlob windows.DataBlob
	if err := windows.CryptProtectData(&inBlob, nil, &entropyBlob, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return "", err
	}
	if outBlob.Data != nil {
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	}
	if outBlob.Size == 0 || outBlob.Data == nil {
		return "", errors.New("dpapi returned empty ciphertext")
	}
	cipherBytes := unsafe.Slice(outBlob.Data, outBlob.Size)
	return dpapiSecretPrefix + base64.StdEncoding.EncodeToString(cipherBytes), nil
}

// UnprotectProfileSecret decrypts a Windows DPAPI-protected desktop profile secret.
func UnprotectProfileSecret(stored string) (plain string, wasPlaintext bool, err error) {
	if stored == "" {
		return "", false, nil
	}
	if !strings.HasPrefix(stored, dpapiSecretPrefix) {
		return stored, true, nil
	}
	enc := strings.TrimPrefix(stored, dpapiSecretPrefix)
	cipherBytes, decErr := base64.StdEncoding.DecodeString(enc)
	if decErr != nil || len(cipherBytes) == 0 {
		return "", false, errors.New("invalid encrypted profile secret")
	}
	entropyBytes := []byte(dpapiSecretEntropy)
	inBlob := windows.DataBlob{
		Size: uint32(len(cipherBytes)),
		Data: &cipherBytes[0],
	}
	entropyBlob := windows.DataBlob{
		Size: uint32(len(entropyBytes)),
		Data: &entropyBytes[0],
	}
	var outBlob windows.DataBlob
	if err := windows.CryptUnprotectData(&inBlob, nil, &entropyBlob, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return "", false, err
	}
	if outBlob.Data != nil {
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	}
	if outBlob.Size == 0 || outBlob.Data == nil {
		return "", false, errors.New("dpapi returned empty plaintext")
	}
	plainSlice := unsafe.Slice(outBlob.Data, outBlob.Size)
	res := string(plainSlice)
	clear(plainSlice)
	return res, false, nil
}

// ProtectProfileSecretForStateDir mirrors the non-Windows signature; DPAPI is user-scoped.
func ProtectProfileSecretForStateDir(_ string, plain string) (string, error) {
	return ProtectProfileSecret(plain)
}

// UnprotectProfileSecretForStateDir mirrors the non-Windows signature; DPAPI is user-scoped.
func UnprotectProfileSecretForStateDir(_ string, stored string) (string, bool, error) {
	return UnprotectProfileSecret(stored)
}
