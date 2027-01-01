package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

type Config struct {
	Addr      string
	DataDir   string
	SecretKey []byte
}

func Load() (Config, error) {
	cfg := Config{
		Addr:    envOr("SYNCODE_ADDR", "127.0.0.1:8080"),
		DataDir: envOr("SYNCODE_DATA_DIR", "./data"),
	}

	rawKey := strings.TrimSpace(os.Getenv("SYNCODE_SECRET_KEY"))
	if rawKey == "" {
		return Config{}, errors.New("SYNCODE_SECRET_KEY wajib diisi (buat dengan: openssl rand -base64 32)")
	}
	key, err := decodeKey(rawKey)
	if err != nil {
		return Config{}, fmt.Errorf("SYNCODE_SECRET_KEY tidak valid: %w", err)
	}
	cfg.SecretKey = key
	return cfg, nil
}

func envOr(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func decodeKey(raw string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(raw); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	return nil, errors.New("harus base64 dari tepat 32 byte")
}
