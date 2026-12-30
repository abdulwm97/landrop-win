package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateToken(t *testing.T) {
	t1, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	t2, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken second call failed: %v", err)
	}
	if len(t1) != TokenByteLength*2 {
		t.Fatalf("expected token length %d, got %d", TokenByteLength*2, len(t1))
	}
	if t1 == t2 {
		t.Fatalf("expected unique tokens, got identical %q", t1)
	}
}

func TestLoadOrCreateRoundTripAndFirstRun(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	cfg, firstRun, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate create failed: %v", err)
	}
	if !firstRun {
		t.Fatalf("expected firstRun=true on initial creation")
	}
	if cfg.Port != DefaultPort {
		t.Fatalf("expected port %d, got %d", DefaultPort, cfg.Port)
	}
	if len(cfg.Token) != TokenByteLength*2 {
		t.Fatalf("expected 64-char hex token, got len=%d", len(cfg.Token))
	}
	if cfg.ExpiryHours != DefaultExpiryHours {
		t.Fatalf("expected expiry %d, got %d", DefaultExpiryHours, cfg.ExpiryHours)
	}
	if cfg.NtfyServer != DefaultNtfyServer {
		t.Fatalf("expected ntfy server %q, got %q", DefaultNtfyServer, cfg.NtfyServer)
	}

	// Mark first run completed and save.
	cfg.FirstRunCompleted = true
	cfg.Port = 9090
	cfg.NtfyTopic = "my-topic"
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded, firstRun2, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate reload failed: %v", err)
	}
	if firstRun2 {
		t.Fatalf("expected firstRun=false after completion")
	}
	if loaded.Port != 9090 || loaded.Token != cfg.Token || loaded.NtfyTopic != "my-topic" {
		t.Fatalf("unexpected reloaded config: %+v", loaded)
	}
}

func TestLoadOrCreateRecoversInvalidFields(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"port": -1, "token": "", "receive_dir": "", "expiry_hours": 0, "ntfy_server": ""}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	cfg, firstRun, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate failed: %v", err)
	}
	if !firstRun {
		t.Fatalf("expected firstRun=true when FirstRunCompleted is false")
	}
	if cfg.Port != DefaultPort {
		t.Fatalf("expected repaired port %d, got %d", DefaultPort, cfg.Port)
	}
	if len(cfg.Token) != TokenByteLength*2 {
		t.Fatalf("expected regenerated token, got %q", cfg.Token)
	}
	if cfg.ReceiveDir == "" {
		t.Fatalf("expected repaired ReceiveDir")
	}
	if cfg.ExpiryHours != DefaultExpiryHours {
		t.Fatalf("expected repaired ExpiryHours %d, got %d", DefaultExpiryHours, cfg.ExpiryHours)
	}
	if cfg.NtfyServer != DefaultNtfyServer {
		t.Fatalf("expected repaired NtfyServer %q, got %q", DefaultNtfyServer, cfg.NtfyServer)
	}
}

func TestLoadOrCreateStripsUTF8BOM(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	receiveDir := filepath.Join(dir, "received")
	raw := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"port": 9191, "token": "abc123", "receive_dir": "`+filepath.ToSlash(receiveDir)+`", "expiry_hours": 12, "ntfy_server": "https://ntfy.sh", "first_run_completed": true}`)...)
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	cfg, firstRun, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate failed on BOM-prefixed JSON: %v", err)
	}
	if firstRun {
		t.Fatalf("expected firstRun=false")
	}
	if cfg.Port != 9191 || cfg.Token != "abc123" || cfg.ExpiryHours != 12 {
		t.Fatalf("unexpected config loaded from BOM file: %+v", cfg)
	}
}

func TestDefaultReceiveDirIsDownloads(t *testing.T) {
	dir := DefaultReceiveDir()
	if filepath.Base(dir) != "Downloads" {
		t.Fatalf("expected DefaultReceiveDir to end in Downloads, got %q", dir)
	}
}

func TestDeviceNameDefaultsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	cfg, _, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate failed: %v", err)
	}
	if cfg.DeviceName == "" {
		t.Fatalf("expected non-empty default DeviceName")
	}

	cfg.DeviceName = "Office-PC"
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	reloaded, _, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if reloaded.DeviceName != "Office-PC" {
		t.Fatalf("expected preserved DeviceName Office-PC, got %q", reloaded.DeviceName)
	}

	// Empty device_name in file gets backfilled automatically.
	if err := os.WriteFile(cfgPath, []byte(`{"port":8787,"token":"abc","device_name":"","receive_dir":"`+filepath.ToSlash(dir)+`","expiry_hours":24,"ntfy_server":"https://ntfy.sh"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	backfilled, _, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("backfill LoadOrCreate failed: %v", err)
	}
	if backfilled.DeviceName == "" {
		t.Fatalf("expected backfilled DeviceName")
	}
}

func TestResolveConfigPathCustom(t *testing.T) {
	dir := t.TempDir()
	custom := filepath.Join(dir, "custom.json")
	got, err := ResolveConfigPath(custom)
	if err != nil {
		t.Fatalf("ResolveConfigPath failed: %v", err)
	}
	absCustom, _ := filepath.Abs(custom)
	if got != absCustom {
		t.Fatalf("expected %q, got %q", absCustom, got)
	}
}
