package tray

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"fyne.io/systray"

	"landrop/internal/config"
	"landrop/internal/netinfo"
	"landrop/internal/notify"
	"landrop/internal/server"
	"landrop/internal/winutil"
)

// Options configures the LanDrop system tray UI.
type Options struct {
	Config    *config.Config
	Server    *server.Server
	Clipboard server.Clipboard
	Pusher    server.Pusher
	LANIPFunc func() string
	ExePath   string
	OnQuit    func()
}

// Run starts the system tray loop on the calling thread and blocks until Quit is clicked.
func Run(opts Options) {
	if opts.LANIPFunc == nil {
		opts.LANIPFunc = netinfo.DetectLANIP
	}
	stopCh := make(chan struct{})

	onReady := func() {
		systray.SetIcon(TrayIconICO())
		systray.SetTitle("LanDrop")

		statusText := func() string {
			dn := strings.TrimSpace(opts.Config.DeviceName)
			if dn != "" {
				return fmt.Sprintf("LanDrop (%s) — http://%s:%d", dn, opts.LANIPFunc(), opts.Config.Port)
			}
			return fmt.Sprintf("LanDrop — http://%s:%d", opts.LANIPFunc(), opts.Config.Port)
		}
		systray.SetTooltip(statusText())

		mStatus := systray.AddMenuItem(statusText(), "Current LAN address")
		mStatus.Disable()
		systray.AddSeparator()

		mSetup := systray.AddMenuItem("Pair iPhone (QR Code / Setup Page)", "Open localhost setup and QR pairing page")
		mOpenDir := systray.AddMenuItem("Open Received Folder", "Open folder where files from iPhone are saved")
		systray.AddSeparator()

		mSendFiles := systray.AddMenuItem("Send File(s) to iPhone...", "Pick files to stage for your iPhone")
		mPushClip := systray.AddMenuItem("Push Clipboard to iPhone", "Notify or stage current PC clipboard for iPhone")
		systray.AddSeparator()

		sendToLabel := func(installed bool) string {
			if installed {
				return `Remove Explorer Right-Click ("Send to iPhone")`
			}
			return `Install Explorer Right-Click ("Send to iPhone")`
		}
		sendToInstalled := winutil.IsExplorerIntegrationInstalled()
		mSendTo := systray.AddMenuItemCheckbox(sendToLabel(sendToInstalled), "Toggle direct Explorer right-click and Send To menu entries", sendToInstalled)

		autoStart := winutil.IsAutoStartEnabled()
		mAutoStart := systray.AddMenuItemCheckbox("Start at Login", "Launch LanDrop automatically when signing into Windows", autoStart)
		mFirewall := systray.AddMenuItem("Configure Windows Firewall (Private)...", "Allow LanDrop on Private networks via Windows Firewall")
		systray.AddSeparator()

		mQuit := systray.AddMenuItem("Quit", "Exit LanDrop")

		// Refresh displayed LAN URL and toggle states periodically in case network or /setup changes them.
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					txt := statusText()
					mStatus.SetTitle(txt)
					systray.SetTooltip(txt)

					st := winutil.IsExplorerIntegrationInstalled()
					mSendTo.SetTitle(sendToLabel(st))
					if st {
						mSendTo.Check()
					} else {
						mSendTo.Uncheck()
					}

					as := winutil.IsAutoStartEnabled()
					if as {
						mAutoStart.Check()
					} else {
						mAutoStart.Uncheck()
					}
				case <-stopCh:
					return
				}
			}
		}()

		// Menu event loop.
		go func() {
			for {
				select {
				case <-stopCh:
					return
				case <-mSetup.ClickedCh:
					_ = winutil.OpenPathOrURL(fmt.Sprintf("http://127.0.0.1:%d/setup", opts.Config.Port))
				case <-mOpenDir.ClickedCh:
					_ = os.MkdirAll(opts.Config.ReceiveDir, 0o755)
					_ = winutil.OpenPathOrURL(opts.Config.ReceiveDir)
				case <-mSendFiles.ClickedCh:
					go func() {
						files, err := winutil.PickFiles()
						if err != nil {
							notify.ShowToast("LanDrop — Error", "Failed to open file picker: "+err.Error(), "")
							return
						}
						if len(files) == 0 {
							return
						}
						_, errs := opts.Server.QueueFiles(files)
						if len(errs) > 0 {
							notify.ShowToast("LanDrop — Queue Warning", strings.Join(errs, "; "), "")
						}
					}()
				case <-mPushClip.ClickedCh:
					go handlePushClipboard(opts)
				case <-mSendTo.ClickedCh:
					if winutil.IsExplorerIntegrationInstalled() {
						if err := winutil.RemoveExplorerIntegration(); err != nil {
							notify.ShowToast("LanDrop — Error", "Could not remove Explorer menu entries: "+err.Error(), "")
						} else {
							mSendTo.Uncheck()
							mSendTo.SetTitle(sendToLabel(false))
							notify.ShowToast("LanDrop", `Removed Explorer right-click and "Send To" entries.`, "")
						}
					} else {
						if err := winutil.InstallExplorerIntegration(opts.ExePath); err != nil {
							notify.ShowToast("LanDrop — Error", "Could not install Explorer menu entries: "+err.Error(), "")
						} else {
							mSendTo.Check()
							mSendTo.SetTitle(sendToLabel(true))
							notify.ShowToast("LanDrop", `Installed Explorer right-click and "Send To" entries.`, "")
						}
					}
				case <-mAutoStart.ClickedCh:
					next := !winutil.IsAutoStartEnabled()
					if err := winutil.SetAutoStart(next, opts.ExePath); err != nil {
						notify.ShowToast("LanDrop — Error", "Could not update Start at Login: "+err.Error(), "")
					} else if next {
						mAutoStart.Check()
						notify.ShowToast("LanDrop", "Start at Login enabled.", "")
					} else {
						mAutoStart.Uncheck()
						notify.ShowToast("LanDrop", "Start at Login disabled.", "")
					}
				case <-mFirewall.ClickedCh:
					go func() {
						fw := winutil.CheckFirewallStatus(opts.Config.Port)
						switchToPrivate := false
						if fw.NetworkCategory == "Public" {
							switchToPrivate = winutil.ConfirmDialog(
								"LanDrop — Switch Network to Private?",
								"Your current Windows network is set to Public, which blocks your iPhone.\n\nAlso switch it to Private in the same Administrator prompt?\n(Only click Yes on a trusted home network.)",
							)
						}
						if err := winutil.ConfigureFirewallPrivate(opts.Config.Port, switchToPrivate); err != nil {
							notify.ShowToast("LanDrop — Firewall", err.Error(), "")
							return
						}
						if switchToPrivate {
							notify.ShowToast("LanDrop — Ready", fmt.Sprintf("Switched network to Private and allowed TCP port %d.", opts.Config.Port), "")
						} else {
							notify.ShowToast("LanDrop — Firewall Ready", fmt.Sprintf("Inbound TCP port %d allowed on Private networks.", opts.Config.Port), "")
						}
					}()
				case <-mQuit.ClickedCh:
					systray.Quit()
					return
				}
			}
		}()
	}

	onExit := func() {
		close(stopCh)
		if opts.OnQuit != nil {
			opts.OnQuit()
		}
	}

	systray.Run(onReady, onExit)
}

func handlePushClipboard(opts Options) {
	if opts.Clipboard == nil {
		notify.ShowToast("LanDrop", "Clipboard is unavailable.", "")
		return
	}
	text, err := opts.Clipboard.GetText()
	if err != nil {
		notify.ShowToast("LanDrop — Clipboard Error", err.Error(), "")
		return
	}
	if strings.TrimSpace(text) == "" {
		notify.ShowToast("LanDrop", "Windows clipboard is empty.", "")
		return
	}

	lanIP := opts.LANIPFunc()
	inboxURL := fmt.Sprintf("http://%s:%d/inbox?token=%s", lanIP, opts.Config.Port, url.QueryEscape(opts.Config.Token))

	if opts.Pusher != nil && strings.TrimSpace(opts.Config.NtfyTopic) != "" {
		if err := opts.Pusher.SendClipboardPush(
			opts.Config.NtfyServer,
			opts.Config.NtfyTopic,
			opts.Config.NtfyToken,
			opts.Config.DeviceName,
			text,
			inboxURL,
		); err != nil {
			notify.ShowToast("LanDrop — Push Failed", err.Error(), "")
			return
		}
		notify.ShowToast("LanDrop", "Clipboard pushed to iPhone via ntfy.", "")
		return
	}

	notify.ShowToast("LanDrop", "Clipboard is ready in your iPhone Mobile Inbox.", "")
}
