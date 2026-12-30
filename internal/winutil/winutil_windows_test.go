//go:build windows

package winutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseNetshProfileOutput(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "Private",
			output: "\r\nPrivate Profile Settings:\r\nState                                 ON\r\nOk.\r\n",
			want:   "Private",
		},
		{
			name:   "Public",
			output: "\r\nPublic Profile Settings:\r\nState                                 ON\r\nOk.\r\n",
			want:   "Public",
		},
		{
			name:   "Domain",
			output: "\r\nDomain Profile Settings:\r\nState                                 ON\r\nOk.\r\n",
			want:   "DomainAuthenticated",
		},
		{
			name:   "PrivateTakesPrecedence",
			output: "Public Profile Settings:\r\nPrivate Profile Settings:\r\n",
			want:   "Private",
		},
		{
			name:   "Unknown",
			output: "No profiles active.",
			want:   "Unknown",
		},
	}

	for _, tc := range cases {
		if got := parseNetshProfileOutput(tc.output); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParseNetshRuleOutput(t *testing.T) {
	good := `
Rule Name:                            LanDrop (TCP-In)
----------------------------------------------------------------------
Enabled:                              Yes
Direction:                            In
Profiles:                             Private
Protocol:                             TCP
LocalPort:                            8787
Action:                               Allow
Ok.
`
	if !parseNetshRuleOutput(good, 8787) {
		t.Fatalf("expected matching rule to return true")
	}
	if parseNetshRuleOutput(good, 9999) {
		t.Fatalf("expected wrong port to return false")
	}

	publicOnly := `
Rule Name:                            LanDrop (TCP-In)
Enabled:                              Yes
Direction:                            In
Profiles:                             Public
Protocol:                             TCP
LocalPort:                            8787
Action:                               Allow
Ok.
`
	if parseNetshRuleOutput(publicOnly, 8787) {
		t.Fatalf("expected Public-only rule to return false")
	}

	disabled := `
Rule Name:                            LanDrop (TCP-In)
Enabled:                              No
Direction:                            In
Profiles:                             Private
Protocol:                             TCP
LocalPort:                            8787
Action:                               Allow
Ok.
`
	if parseNetshRuleOutput(disabled, 8787) {
		t.Fatalf("expected disabled rule to return false")
	}
}

func TestCreateShortcutCOM(t *testing.T) {
	dir := t.TempDir()
	lnkPath := filepath.Join(dir, "LanDropTest.lnk")
	target := os.Args[0]
	if err := createShortcutCOM(lnkPath, target, "--send", filepath.Dir(target), target, "LanDrop test shortcut"); err != nil {
		t.Fatalf("createShortcutCOM failed: %v", err)
	}
	info, err := os.Stat(lnkPath)
	if err != nil {
		t.Fatalf("expected .lnk file to exist: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("expected non-empty .lnk file")
	}
}
