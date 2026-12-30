package config

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const homeEnv = "REXY_HOME"

// Home is always absolute, because a relative path breaks the SQLite URI.
func Home() (string, error) {
	if v := os.Getenv(homeEnv); v != "" {
		return filepath.Abs(v)
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".rexy"), nil
}

func DBPath(home string) string { return filepath.Join(home, "rexy.db") }

func ServicePath(home string) string { return filepath.Join(home, "service.json") }

func SaltPath(home string) string { return filepath.Join(home, "salt") }

func LoadOrCreateSalt(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		if len(b) < 16 {
			return nil, fmt.Errorf("salt file %s is too short", path)
		}
		return b, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, salt, 0o600); err != nil {
		return nil, err
	}
	return salt, nil
}
