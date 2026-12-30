//go:build !windows

package winutil

import "errors"

var errUnsupported = errors.New("unsupported on non-Windows platform")

func OpenPathOrURL(_ string) error      { return errUnsupported }
func PickFiles() ([]string, error)      { return nil, errUnsupported }
func SendToShortcutPath() (string, error) { return "", errUnsupported }
func IsSendToInstalled() bool           { return false }
func InstallSendTo(_ string) error      { return errUnsupported }
func RemoveSendTo() error               { return errUnsupported }
func IsAutoStartEnabled() bool          { return false }
func SetAutoStart(_ bool, _ string) error { return errUnsupported }
