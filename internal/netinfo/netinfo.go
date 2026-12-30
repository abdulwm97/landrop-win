package netinfo

import (
	"net"
	"sort"
	"strings"
	"time"
)

// Candidate describes a scored IPv4 LAN interface address.
type Candidate struct {
	InterfaceName string `json:"interface_name"`
	IP            string `json:"ip"`
	Score         int    `json:"score"`
}

type rawIface struct {
	Name string
	IP   net.IP
}

var virtualAdapterTokens = []string{
	"vethernet",
	"wsl",
	"docker",
	"hyper-v",
	"virtualbox",
	"vbox",
	"vmware",
	"vmnet",
	"tailscale",
	"zerotier",
	"wireguard",
	"nordlynx",
	"openvpn",
	"loopback",
	"teredo",
	"isatap",
	"bluetooth",
	"npcap",
	"hamachi",
	"radmin",
	"virtual",
}

var physicalAdapterTokens = []string{
	"ethernet",
	"wi-fi",
	"wifi",
	"wlan",
	"lan",
}

var (
	rfc1918_192 = mustParseCIDR("192.168.0.0/16")
	rfc1918_10  = mustParseCIDR("10.0.0.0/8")
	rfc1918_172 = mustParseCIDR("172.16.0.0/12")
	cgnatNet    = mustParseCIDR("100.64.0.0/10")
)

func mustParseCIDR(cidr string) *net.IPNet {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(err)
	}
	return n
}

// DetectLANIP returns the best primary LAN IPv4 address, or "127.0.0.1" if none found.
func DetectLANIP() string {
	candidates := ListCandidateIPs()
	if len(candidates) == 0 {
		return "127.0.0.1"
	}
	return candidates[0].IP
}

// ListCandidateIPs inspects host network interfaces and returns ranked IPv4 LAN candidates.
func ListCandidateIPs() []Candidate {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}

	var raws []rawIface
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			raws = append(raws, rawIface{Name: iface.Name, IP: ip})
		}
	}

	return SelectBestIP(raws, detectDefaultRouteIP())
}

// SelectBestIP filters and ranks IPv4 interface candidates.
func SelectBestIP(candidates []rawIface, defaultRouteIP string) []Candidate {
	var ranked []Candidate
	for _, c := range candidates {
		ip4 := c.IP.To4()
		if ip4 == nil {
			continue
		}
		if ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsLinkLocalMulticast() || ip4.IsMulticast() || ip4.IsUnspecified() {
			continue
		}

		score := 0
		lowerName := strings.ToLower(c.Name)

		if isVirtualAdapter(lowerName) {
			score -= 100
		}
		if cgnatNet.Contains(ip4) {
			score -= 80
		}

		switch {
		case rfc1918_192.Contains(ip4):
			score += 55
		case rfc1918_10.Contains(ip4):
			score += 50
		case rfc1918_172.Contains(ip4):
			score += 40
		}

		if isPhysicalAdapter(lowerName) {
			score += 30
		}

		ipStr := ip4.String()
		if defaultRouteIP != "" && ipStr == defaultRouteIP {
			score += 25
		}

		ranked = append(ranked, Candidate{
			InterfaceName: c.Name,
			IP:            ipStr,
			Score:         score,
		})
	}

	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].Score != ranked[j].Score {
			return ranked[i].Score > ranked[j].Score
		}
		if ranked[i].IP != ranked[j].IP {
			return ranked[i].IP < ranked[j].IP
		}
		return ranked[i].InterfaceName < ranked[j].InterfaceName
	})

	return ranked
}

func isVirtualAdapter(lowerName string) bool {
	for _, token := range virtualAdapterTokens {
		if strings.Contains(lowerName, token) {
			return true
		}
	}
	// Check short interface prefixes/segments like "wg0", "tap0", "tun1".
	fields := strings.FieldsFunc(lowerName, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '(' || r == ')' || r == '.'
	})
	for _, f := range fields {
		if hasPrefixDigits(f, "wg") || hasPrefixDigits(f, "tap") || hasPrefixDigits(f, "tun") {
			return true
		}
	}
	return false
}

func hasPrefixDigits(s, prefix string) bool {
	if s == prefix {
		return true
	}
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	rest := s[len(prefix):]
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isPhysicalAdapter(lowerName string) bool {
	for _, token := range physicalAdapterTokens {
		if strings.Contains(lowerName, token) {
			return true
		}
	}
	return false
}

func detectDefaultRouteIP() string {
	conn, err := net.DialTimeout("udp4", "1.1.1.1:80", 300*time.Millisecond)
	if err != nil {
		return ""
	}
	defer conn.Close()
	localAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || localAddr.IP == nil {
		return ""
	}
	ip4 := localAddr.IP.To4()
	if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
		return ""
	}
	return ip4.String()
}
