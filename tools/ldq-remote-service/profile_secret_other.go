//go:build !windows

package tunnel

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
)

const (
	localSecretPrefix = "aesgcm:v1:"
	localSecretAAD    = "ldq-remote-profile-secret-v1"
)

var (
	localSecretMu   sync.Mutex
	localSecretKeys = make(map[string][]byte)
)

func loadLocalSecretKey(stateDir string, createIfMissing bool) ([]byte, error) {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	keyPath := filepath.Clean(filepath.Join(dir, "profile_secret.key"))

	localSecretMu.Lock()
	defer localSecretMu.Unlock()

	if cached := localSecretKeys[keyPath]; len(cached) == 32 {
		cp := make([]byte, 32)
		copy(cp, cached)
		return cp, nil
	}

	if b, err := os.ReadFile(keyPath); err == nil && len(b) == 32 {
		stored := make([]byte, 32)
		copy(stored, b)
		localSecretKeys[keyPath] = stored
		cp := make([]byte, 32)
		copy(cp, b)
		return cp, nil
	} else if !createIfMissing {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("invalid profile_secret.key length")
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
			stored := make([]byte, 32)
			copy(stored, gen)
			localSecretKeys[keyPath] = stored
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
			stored := make([]byte, 32)
			copy(stored, b)
			localSecretKeys[keyPath] = stored
			cp := make([]byte, 32)
			copy(cp, b)
			return cp, nil
		}
	}
	return nil, openErr
}

// ProtectProfileSecretForStateDir encrypts a desktop profile secret with AES-256-GCM using
// profile_secret.key stored under stateDir (defaulting to DefaultStateDir()).
func ProtectProfileSecretForStateDir(stateDir, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if strings.HasPrefix(plain, localSecretPrefix) {
		return plain, nil
	}
	key, err := loadLocalSecretKey(stateDir, true)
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

// UnprotectProfileSecretForStateDir decrypts a desktop profile secret encrypted by
// ProtectProfileSecretForStateDir without creating a new key file on read failure.
func UnprotectProfileSecretForStateDir(stateDir, stored string) (plain string, wasPlaintext bool, err error) {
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
	key, err := loadLocalSecretKey(stateDir, false)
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

// ProtectProfileSecret encrypts a desktop profile secret using DefaultStateDir()/profile_secret.key.
func ProtectProfileSecret(plain string) (string, error) {
	return ProtectProfileSecretForStateDir("", plain)
}

// UnprotectProfileSecret decrypts a desktop profile secret using DefaultStateDir()/profile_secret.key.
func UnprotectProfileSecret(stored string) (plain string, wasPlaintext bool, err error) {
	return UnprotectProfileSecretForStateDir("", stored)
}
