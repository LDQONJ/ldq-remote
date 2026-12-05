//go:build !windows

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	tunnel "com.ldq/ldq-tunnel"
)

const (
	localSecretPrefix = "aesgcm:v1:"
	localSecretAAD    = "ldq-remote-profile-secret-v1"
)

var (
	localSecretMu  sync.Mutex
	localSecretKey []byte
)

func loadOrCreateLocalSecretKey() ([]byte, error) {
	localSecretMu.Lock()
	defer localSecretMu.Unlock()

	if len(localSecretKey) == 32 {
		cp := make([]byte, 32)
		copy(cp, localSecretKey)
		return cp, nil
	}

	keyPath := filepath.Join(tunnel.DefaultStateDir(), "profile_secret.key")
	if b, err := os.ReadFile(keyPath); err == nil && len(b) == 32 {
		localSecretKey = make([]byte, 32)
		copy(localSecretKey, b)
		cp := make([]byte, 32)
		copy(cp, localSecretKey)
		return cp, nil
	}

	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, err
	}
	gen := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, gen); err != nil {
		return nil, err
	}

	f, openErr := os.OpenFile(keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if openErr == nil {
		_, writeErr := f.Write(gen)
		closeErr := f.Close()
		if writeErr == nil && closeErr == nil {
			localSecretKey = make([]byte, 32)
			copy(localSecretKey, gen)
			cp := make([]byte, 32)
			copy(cp, gen)
			return cp, nil
		}
		_ = os.Remove(keyPath)
		if writeErr != nil {
			return nil, writeErr
		}
		return nil, closeErr
	}

	if errors.Is(openErr, os.ErrExist) {
		if b, err := os.ReadFile(keyPath); err == nil && len(b) == 32 {
			localSecretKey = make([]byte, 32)
			copy(localSecretKey, b)
			cp := make([]byte, 32)
			copy(cp, localSecretKey)
			return cp, nil
		}
	}
	return nil, openErr
}

func protectProfileSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if strings.HasPrefix(plain, localSecretPrefix) {
		return plain, nil
	}
	key, err := loadOrCreateLocalSecretKey()
	if err != nil {
		return "", err
	}
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	plainBytes := []byte(plain)
	defer clear(plainBytes)

	sealed := gcm.Seal(nonce, nonce, plainBytes, []byte(localSecretAAD))
	return localSecretPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func unprotectProfileSecret(stored string) (plain string, wasPlaintext bool, err error) {
	if stored == "" {
		return "", false, nil
	}
	if !strings.HasPrefix(stored, localSecretPrefix) {
		return stored, true, nil
	}
	raw, decErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, localSecretPrefix))
	if decErr != nil {
		return "", false, errors.New("invalid encrypted profile secret")
	}
	key, err := loadOrCreateLocalSecretKey()
	if err != nil {
		return "", false, err
	}
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", false, err
	}
	ns := gcm.NonceSize()
	if len(raw) <= ns {
		return "", false, errors.New("invalid encrypted profile secret length")
	}
	nonce, ciphertext := raw[:ns], raw[ns:]
	pt, openErr := gcm.Open(nil, nonce, ciphertext, []byte(localSecretAAD))
	if openErr != nil {
		return "", false, openErr
	}
	res := string(pt)
	clear(pt)
	return res, false, nil
}

func isDesktopRemoteSession() bool {
	return false
}
