package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultPort        = 8787
	DefaultExpiryHours = 24
	DefaultNtfyServer  = "https://ntfy.sh"
	TokenByteLength    = 32
)

// Config holds LanDrop runtime configuration stored locally on the host.
type Config struct {
	Port              int    `json:"port"`
	Token             string `json:"token"`
	DeviceName        string `json:"device_name"`
	ReceiveDir        string `json:"receive_dir"`
	ExpiryHours       int    `json:"expiry_hours"`
	NtfyTopic         string `json:"ntfy_topic"`
	NtfyServer        string `json:"ntfy_server"`
	NtfyToken         string `json:"ntfy_token,omitempty"`
	FirstRunCompleted bool   `json:"first_run_completed"`
	FirewallPrompted  bool   `json:"firewall_prompted"`
}

// DefaultDeviceName returns the PC hostname, falling back to "Windows PC".
func DefaultDeviceName() string {
	name, err := os.Hostname()
	if err != nil {
		return "Windows PC"
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "Windows PC"
	}
	return name
}

// GenerateToken returns a cryptographically random 32-byte hex string (64 chars).
func GenerateToken() (string, error) {
	buf := make([]byte, TokenByteLength)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// DefaultReceiveDir returns %USERPROFILE%\Downloads (or equivalent).
func DefaultReceiveDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", "Downloads")
	}
	return filepath.Join(home, "Downloads")
}

// ResolveConfigPath determines the config.json location:
//  1. Explicit customPath if non-empty.
//  2. Portable mode: <exeDir>\config.json if config.json or portable.txt sits next to the executable.
//  3. Default: os.UserConfigDir()\LanDrop\config.json (%APPDATA%\LanDrop\config.json on Windows).
func ResolveConfigPath(customPath string) (string, error) {
	if strings.TrimSpace(customPath) != "" {
		return filepath.Abs(customPath)
	}

	if exePath, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exePath)
		portableConfig := filepath.Join(exeDir, "config.json")
		portableFlag := filepath.Join(exeDir, "portable.txt")
		if fileExists(portableConfig) || fileExists(portableFlag) {
			return portableConfig, nil
		}
	}

	userConfigDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(userConfigDir, "LanDrop", "config.json"), nil
}

// QueuePathForConfig returns the queue.json path next to config.json.
func QueuePathForConfig(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "queue.json")
}

// LoadOrCreate loads config from configPath or creates a new one with secure defaults.
// It returns (cfg, isFirstRun, err).
func LoadOrCreate(configPath string) (*Config, bool, error) {
	parentDir := filepath.Dir(configPath)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create config dir: %w", err)
	}

	data, err := os.ReadFile(configPath)
	if errors.Is(err, os.ErrNotExist) {
		token, err := GenerateToken()
		if err != nil {
			return nil, false, err
		}
		cfg := &Config{
			Port:              DefaultPort,
			Token:             token,
			DeviceName:        DefaultDeviceName(),
			ReceiveDir:        DefaultReceiveDir(),
			ExpiryHours:       DefaultExpiryHours,
			NtfyTopic:         "",
			NtfyServer:        DefaultNtfyServer,
			FirstRunCompleted: false,
			FirewallPrompted:  false,
		}
		if err := os.MkdirAll(cfg.ReceiveDir, 0o755); err != nil {
			return nil, false, fmt.Errorf("create receive dir: %w", err)
		}
		if err := Save(configPath, cfg); err != nil {
			return nil, false, err
		}
		return cfg, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read config: %w", err)
	}

	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, false, fmt.Errorf("parse config %s: %w", configPath, err)
	}

	dirty := false
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = DefaultPort
		dirty = true
	}
	if strings.TrimSpace(cfg.Token) == "" {
		token, err := GenerateToken()
		if err != nil {
			return nil, false, err
		}
		cfg.Token = token
		dirty = true
	}
	if strings.TrimSpace(cfg.DeviceName) == "" {
		cfg.DeviceName = DefaultDeviceName()
		dirty = true
	}
	if strings.TrimSpace(cfg.ReceiveDir) == "" {
		cfg.ReceiveDir = DefaultReceiveDir()
		dirty = true
	}
	if cfg.ExpiryHours <= 0 {
		cfg.ExpiryHours = DefaultExpiryHours
		dirty = true
	}
	if strings.TrimSpace(cfg.NtfyServer) == "" {
		cfg.NtfyServer = DefaultNtfyServer
		dirty = true
	}

	if err := os.MkdirAll(cfg.ReceiveDir, 0o755); err != nil {
		return nil, false, fmt.Errorf("create receive dir: %w", err)
	}
	if dirty {
		if err := Save(configPath, &cfg); err != nil {
			return nil, false, err
		}
	}

	return &cfg, !cfg.FirstRunCompleted, nil
}

// Save atomically writes cfg to configPath using a temp file and rename.
func Save(configPath string, cfg *Config) error {
	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	encoded, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(encoded); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpName, configPath); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	success = true
	return nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
