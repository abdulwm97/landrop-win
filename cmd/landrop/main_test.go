package main

import (
	"fmt"
	"net"
	"reflect"
	"testing"
)

func TestBindAvailablePortFallback(t *testing.T) {
	// Occupy a free local port, then ensure bindAvailablePort picks occupiedPort + 1.
	first, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("net.Listen failed: %v", err)
	}
	defer first.Close()

	occupiedPort := first.Addr().(*net.TCPAddr).Port
	ln, gotPort, err := bindAvailablePort(occupiedPort)
	if err != nil {
		t.Fatalf("bindAvailablePort failed: %v", err)
	}
	defer ln.Close()

	if gotPort != occupiedPort+1 {
		t.Fatalf("expected fallback port %d, got %d (occupied=%d)", occupiedPort+1, gotPort, occupiedPort)
	}
	// Verify listener actually bound to gotPort.
	if ln.Addr().(*net.TCPAddr).Port != gotPort {
		t.Fatalf("listener bound to %s, expected port %d", ln.Addr(), gotPort)
	}
	_ = fmt.Sprintf("ok:%d", gotPort)
}

func TestParseArgs(t *testing.T) {
	opts := parseArgs([]string{"--config", "c.json", "--no-browser", "--apply-firewall", "--port=9090", "--switch-private", "--send", "a.txt", "b.txt"})
	if opts.configPath != "c.json" {
		t.Fatalf("unexpected configPath: %q", opts.configPath)
	}
	if !opts.noBrowser || !opts.applyFirewall || !opts.switchPrivate {
		t.Fatalf("expected bool flags true: %+v", opts)
	}
	if opts.port != 9090 {
		t.Fatalf("expected port 9090, got %d", opts.port)
	}
	wantPaths := []string{"a.txt", "b.txt"}
	if !reflect.DeepEqual(opts.sendPaths, wantPaths) {
		t.Fatalf("sendPaths=%v, want %v", opts.sendPaths, wantPaths)
	}
}
