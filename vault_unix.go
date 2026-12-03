//go:build !windows

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func tryLockVault(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func unixVaultKey() ([]byte, error) {
	if envKey := strings.TrimSpace(os.Getenv("PLN_VAULT_KEY")); envKey != "" {
		sum := sha256.Sum256([]byte(envKey))
		return sum[:], nil
	}
	keyPath := strings.TrimSpace(os.Getenv("PLN_VAULT_KEY_FILE"))
	if keyPath == "" {
		vaultPath := strings.TrimSpace(os.Getenv("PLN_VAULT"))
		if vaultPath == "" {
			vaultPath = "data/go/state.enc"
		}
		keyPath = filepath.Join(filepath.Dir(vaultPath), ".vault.key")
	}
	if raw, err := os.ReadFile(keyPath); err == nil {
		trimmed := strings.TrimSpace(string(raw))
		if decoded, derr := hex.DecodeString(trimmed); derr == nil && len(decoded) == 32 {
			return decoded, nil
		}
		if len(raw) >= 32 {
			sum := sha256.Sum256(raw)
			return sum[:], nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0600); err != nil {
		return nil, err
	}
	return key, nil
}

func crypt(data []byte, protect bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("vault kosong")
	}
	key, err := unixVaultKey()
	if err != nil {
		return nil, fmt.Errorf("vault key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if protect {
		nonce := make([]byte, gcm.NonceSize())
		if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
			return nil, err
		}
		return gcm.Seal(nonce, nonce, data, nil), nil
	}
	ns := gcm.NonceSize()
	if len(data) < ns+gcm.Overhead() {
		return nil, errors.New("data vault terenkripsi tidak valid")
	}
	return gcm.Open(nil, data[:ns], data[ns:], nil)
}
