package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds runtime settings for the dashboard server.
type Config struct {
	BindAddr    string
	Port        int
	DataDir     string
	SecretKey   []byte // 32-byte AES-256 / HMAC key
	TrustProxy  bool
	MapStyleURL string
}

// ListenAddr returns host:port for http.Server.
func (c Config) ListenAddr() string {
	return fmt.Sprintf("%s:%d", c.BindAddr, c.Port)
}

// DBPath returns the SQLite database file path inside DataDir.
func (c Config) DBPath() string {
	return filepath.Join(c.DataDir, "telemetry.db")
}

// Load reads Config from environment variables and ensures DataDir and SecretKey exist.
func Load(log *slog.Logger) (Config, error) {
	cfg := Config{
		BindAddr:    envOr("BIND_ADDR", "0.0.0.0"),
		Port:        8080,
		DataDir:     envOr("DATA_DIR", "./data"),
		TrustProxy:  true,
		MapStyleURL: envOr("MAP_STYLE_URL", "https://tiles.openfreemap.org/styles/positron"),
	}

	if rawPort := strings.TrimSpace(os.Getenv("PORT")); rawPort != "" {
		p, err := strconv.Atoi(rawPort)
		if err != nil || p < 1 || p > 65535 {
			return Config{}, fmt.Errorf("invalid PORT %q", rawPort)
		}
		cfg.Port = p
	}

	if rawTrust := strings.TrimSpace(os.Getenv("TRUST_PROXY")); rawTrust != "" {
		b, err := strconv.ParseBool(rawTrust)
		if err != nil {
			return Config{}, fmt.Errorf("invalid TRUST_PROXY %q", rawTrust)
		}
		cfg.TrustProxy = b
	}

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return Config{}, fmt.Errorf("create DATA_DIR %s: %w", cfg.DataDir, err)
	}

	key, err := loadOrCreateSecretKey(cfg.DataDir, os.Getenv("APP_SECRET_KEY"), log)
	if err != nil {
		return Config{}, err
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

func loadOrCreateSecretKey(dataDir, rawHex string, log *slog.Logger) ([]byte, error) {
	rawHex = strings.TrimSpace(rawHex)
	if rawHex != "" {
		b, err := hex.DecodeString(rawHex)
		if err != nil || len(b) != 32 {
			return nil, errors.New("APP_SECRET_KEY must be 64 hex characters (32 bytes)")
		}
		return b, nil
	}

	secretFile := filepath.Join(dataDir, ".app_secret")
	if b, err := os.ReadFile(secretFile); err == nil {
		decoded, decErr := hex.DecodeString(strings.TrimSpace(string(b)))
		if decErr == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate secret key: %w", err)
	}
	if err := os.WriteFile(secretFile, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("persist generated secret key: %w", err)
	}
	if log != nil {
		log.Warn("APP_SECRET_KEY unset; generated local key (set APP_SECRET_KEY in production)", "path", secretFile)
	}
	return key, nil
}
