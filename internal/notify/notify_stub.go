//go:build !windows

package notify

// StubNotifier is a no-op notifier for non-Windows builds.
type StubNotifier struct{}

// New returns a new no-op notifier.
func New() *StubNotifier {
	return &StubNotifier{}
}

// EnsureAUMID is a no-op on non-Windows platforms.
func EnsureAUMID() error { return nil }

func (n *StubNotifier) NotifyFileReceived(_ []string, _ string)    {}
func (n *StubNotifier) NotifyClipboardUpdated(_, _ string)         {}
func (n *StubNotifier) NotifyFilesQueued(_ int, _ string)          {}

// ShowToast is a no-op on non-Windows platforms.
func ShowToast(_, _, _ string) {}
