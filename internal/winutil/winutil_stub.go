//go:build !windows

package winutil

import "errors"

var errUnsupported = errors.New("unsupported on non-Windows platform")

// FirewallStatus summarizes whether LanDrop's Private inbound rule is active and the current Windows network profile.
type FirewallStatus struct {
	RuleEnabled     bool   `json:"rule_enabled"`
	NetworkCategory string `json:"network_category"`
}

func OpenPathOrURL(_ string) error        { return errUnsupported }
func PickFiles() ([]string, error)        { return nil, errUnsupported }
func SendToShortcutPath() (string, error) { return "", errUnsupported }
func IsSendToInstalled() bool                       { return false }
func InstallSendTo(_ string) error                  { return errUnsupported }
func RemoveSendTo() error                           { return errUnsupported }
func IsContextMenuInstalled() bool                  { return false }
func InstallContextMenu(_ string) error             { return errUnsupported }
func RemoveContextMenu() error                      { return errUnsupported }
func IsExplorerIntegrationInstalled() bool          { return false }
func InstallExplorerIntegration(_ string) error     { return errUnsupported }
func RemoveExplorerIntegration() error              { return errUnsupported }
func IsAutoStartEnabled() bool                      { return false }
func SetAutoStart(_ bool, _ string) error { return errUnsupported }
func CheckFirewallStatus(_ int) FirewallStatus {
	return FirewallStatus{NetworkCategory: "Unknown"}
}
func ConfirmDialog(_, _ string) bool               { return false }
func ApplyFirewallLocal(_ int, _ bool) error         { return errUnsupported }
func ConfigureFirewallPrivate(_ int, _ bool) error   { return errUnsupported }
func OpenNetworkSettings() error                     { return errUnsupported }
