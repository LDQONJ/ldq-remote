//go:build windows

package main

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

func protectProfileSecret(plain string) (string, error) {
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

func unprotectProfileSecret(stored string) (plain string, wasPlaintext bool, err error) {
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
