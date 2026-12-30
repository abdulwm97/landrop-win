package netinfo

import (
	"net"
	"testing"
)

func TestSelectBestIPPrefersPhysicalOverVirtual(t *testing.T) {
	candidates := []rawIface{
		{Name: "Loopback Pseudo-Interface 1", IP: net.ParseIP("127.0.0.1")},
		{Name: "Ethernet 2", IP: net.ParseIP("169.254.12.34")},
		{Name: "vEthernet (WSL (Hyper-V firewall))", IP: net.ParseIP("172.24.160.1")},
		{Name: "Docker Desktop", IP: net.ParseIP("172.17.0.1")},
		{Name: "Tailscale", IP: net.ParseIP("100.88.12.5")},
		{Name: "Ethernet", IP: net.ParseIP("192.168.1.42")},
		{Name: "wg0", IP: net.ParseIP("10.8.0.2")},
		{Name: "IPv6 Adapter", IP: net.ParseIP("fe80::1")},
	}

	ranked := SelectBestIP(candidates, "192.168.1.42")
	if len(ranked) == 0 {
		t.Fatalf("expected non-empty ranked candidates")
	}
	if ranked[0].IP != "192.168.1.42" {
		t.Fatalf("expected 192.168.1.42 to win, got %+v", ranked)
	}
	for _, c := range ranked {
		if c.IP == "127.0.0.1" || c.IP == "169.254.12.34" || c.IP == "fe80::1" {
			t.Fatalf("excluded IP appeared in ranked output: %+v", c)
		}
	}
}

func TestSelectBestIPFallbackWithoutDefaultRoute(t *testing.T) {
	candidates := []rawIface{
		{Name: "VMware Network Adapter VMnet8", IP: net.ParseIP("192.168.144.1")},
		{Name: "Wi-Fi", IP: net.ParseIP("10.0.0.25")},
	}

	ranked := SelectBestIP(candidates, "")
	if len(ranked) != 2 {
		t.Fatalf("expected 2 candidates, got %d", len(ranked))
	}
	if ranked[0].IP != "10.0.0.25" {
		t.Fatalf("expected Wi-Fi 10.0.0.25 to beat VMware adapter, got %+v", ranked)
	}
}

func TestSelectBestIPDefaultRouteDoesNotOverrideVirtualPenalty(t *testing.T) {
	candidates := []rawIface{
		{Name: "vEthernet (Default Switch)", IP: net.ParseIP("172.20.0.1")},
		{Name: "Ethernet", IP: net.ParseIP("192.168.0.15")},
	}
	ranked := SelectBestIP(candidates, "172.20.0.1")
	if ranked[0].IP != "192.168.0.15" {
		t.Fatalf("expected physical Ethernet to outrank vEthernet even with default route bonus, got %+v", ranked)
	}
}
