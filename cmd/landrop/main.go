package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"landrop/internal/clipboard"
	"landrop/internal/config"
	"landrop/internal/netinfo"
	"landrop/internal/notify"
	"landrop/internal/queue"
	"landrop/internal/server"
	"landrop/internal/tray"
	"landrop/internal/winutil"
)

var version = "dev"

type cliOptions struct {
	configPath    string
	sendPaths     []string
	noBrowser     bool
	showVersion   bool
	applyFirewall bool
	port          int
	switchPrivate bool
}

func parseArgs(args []string) cliOptions {
	var opts cliOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--version" || arg == "-v":
			opts.showVersion = true
		case arg == "--no-browser":
			opts.noBrowser = true
		case arg == "--apply-firewall":
			opts.applyFirewall = true
		case arg == "--switch-private":
			opts.switchPrivate = true
		case arg == "--port" && i+1 < len(args):
			i++
			if p, err := strconv.Atoi(args[i]); err == nil {
				opts.port = p
			}
		case strings.HasPrefix(arg, "--port="):
			if p, err := strconv.Atoi(strings.TrimPrefix(arg, "--port=")); err == nil {
				opts.port = p
			}
		case arg == "--config" && i+1 < len(args):
			i++
			opts.configPath = args[i]
		case strings.HasPrefix(arg, "--config="):
			opts.configPath = strings.TrimPrefix(arg, "--config=")
		case strings.HasPrefix(arg, "--send="):
			p := strings.TrimPrefix(arg, "--send=")
			if p != "" {
				opts.sendPaths = append(opts.sendPaths, p)
			}
		case arg == "--send":
			// Consume all following non-flag arguments (Explorer "Send To" passes multiple paths).
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				i++
				opts.sendPaths = append(opts.sendPaths, args[i])
			}
		default:
			// Treat bare positional paths as --send targets for Explorer drag-and-drop convenience.
			if !strings.HasPrefix(arg, "-") {
				opts.sendPaths = append(opts.sendPaths, arg)
			}
		}
	}
	return opts
}

func main() {
	opts := parseArgs(os.Args[1:])
	if opts.showVersion {
		fmt.Printf("landrop %s\n", version)
		return
	}

	if opts.applyFirewall {
		port := opts.port
		if port < 1 || port > 65535 {
			port = config.DefaultPort
			if cfgPath, err := config.ResolveConfigPath(opts.configPath); err == nil {
				if cfg, _, err := config.LoadOrCreate(cfgPath); err == nil {
					port = cfg.Port
				}
			}
		}
		if err := winutil.ApplyFirewallLocal(port, opts.switchPrivate); err != nil {
			fmt.Fprintln(os.Stderr, "LanDrop:", err)
			os.Exit(1)
		}
		return
	}

	cfgPath, err := config.ResolveConfigPath(opts.configPath)
	if err != nil {
		fatalError("Failed to resolve config path: " + err.Error())
	}
	cfg, isFirstRun, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		fatalError("Failed to load config: " + err.Error())
	}

	_ = notify.EnsureAUMID()

	// Single-instance IPC check: authenticated with this user's token so Fast User Switching never hijacks another user's instance.
	if isInstanceRunning(cfg.Port, cfg.Token) {
		if len(opts.sendPaths) > 0 {
			if err := forwardQueueToRunning(cfg.Port, cfg.Token, opts.sendPaths); err != nil {
				fatalError("Failed to queue files in running LanDrop instance: " + err.Error())
			}
			return
		}
		if !opts.noBrowser {
			_ = winutil.OpenPathOrURL(fmt.Sprintf("http://127.0.0.1:%d/setup", cfg.Port))
		}
		return
	}

	expiry := time.Duration(cfg.ExpiryHours) * time.Hour
	q, err := queue.New(config.QueuePathForConfig(cfgPath), expiry)
	if err != nil {
		fatalError("Failed to initialize outbound queue: " + err.Error())
	}

	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
	}

	clip := clipboard.New()
	notif := notify.New()
	ntfyClient := notify.NewNtfyClient()
	srv := server.New(server.Options{
		Config:     cfg,
		ConfigPath: cfgPath,
		Queue:      q,
		Clipboard:  clip,
		Notifier:   notif,
		Pusher:     ntfyClient,
		System:     windowsSystemControl{exePath: exePath},
		LANIPFunc:  netinfo.DetectLANIP,
		IconPNG:    tray.AppIconPNG(),
	})

	ln, boundPort, err := bindAvailablePort(cfg.Port)
	if err != nil {
		fatalError(fmt.Sprintf("No available port starting at %d: %v", cfg.Port, err))
	}
	if boundPort != cfg.Port {
		cfg.Port = boundPort
		cfg.FirewallPrompted = false
		_ = config.Save(cfgPath, cfg)
	}

	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
			notify.ShowToast("LanDrop — Server Error", err.Error(), "")
		}
	}()

	if len(opts.sendPaths) > 0 {
		srv.QueueFiles(opts.sendPaths)
	} else if !opts.noBrowser {
		if isFirstRun {
			// Enable Explorer right-click integration out of the box (reversible anytime on /setup or tray).
			_ = winutil.InstallExplorerIntegration(exePath)
		}
		maybePromptFirewallSetup(cfg, cfgPath)
		_ = winutil.OpenPathOrURL(fmt.Sprintf("http://127.0.0.1:%d/setup", cfg.Port))
		if isFirstRun {
			cfg.FirstRunCompleted = true
			_ = config.Save(cfgPath, cfg)
		}
	}

	tray.Run(tray.Options{
		Config:    cfg,
		Server:    srv,
		Clipboard: clip,
		Pusher:    ntfyClient,
		LANIPFunc: netinfo.DetectLANIP,
		ExePath:   exePath,
		OnQuit: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = httpServer.Shutdown(ctx)
		},
	})
}

func bindAvailablePort(startPort int) (net.Listener, int, error) {
	if startPort < 1 || startPort > 65535 {
		startPort = config.DefaultPort
	}
	var lastErr error
	maxPort := startPort + 20
	if maxPort > 65535 {
		maxPort = 65535
	}
	for p := startPort; p <= maxPort; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", p))
		if err == nil {
			return ln, p, nil
		}
		lastErr = err
	}
	return nil, 0, lastErr
}

func isInstanceRunning(port int, token string) bool {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/internal/status", port), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func forwardQueueToRunning(port int, token string, paths []string) error {
	payload, err := json.Marshal(map[string][]string{"paths": paths})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(
		http.MethodPost,
		fmt.Sprintf("http://127.0.0.1:%d/api/internal/queue", port),
		bytes.NewReader(payload),
	)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("IPC returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func fatalError(msg string) {
	notify.ShowToast("LanDrop — Error", msg, "")
	fmt.Fprintln(os.Stderr, "LanDrop:", msg)
	os.Exit(1)
}

type windowsSystemControl struct {
	exePath string
}

func (w windowsSystemControl) CheckFirewall(port int) winutil.FirewallStatus {
	return winutil.CheckFirewallStatus(port)
}

func maybePromptFirewallSetup(cfg *config.Config, cfgPath string) {
	if cfg.FirewallPrompted {
		return
	}
	fw := winutil.CheckFirewallStatus(cfg.Port)
	cfg.FirewallPrompted = true
	_ = config.Save(cfgPath, cfg)

	if fw.RuleEnabled && fw.NetworkCategory != "Public" {
		return
	}

	switchToPrivate := fw.NetworkCategory == "Public"
	var msg string
	if switchToPrivate {
		msg = fmt.Sprintf(
			"To let your iPhone connect safely, LanDrop needs to:\n\n"+
				"  1. Switch your current network from Public to Private\n"+
				"  2. Allow TCP port %d through Windows Firewall (Private networks only)\n\n"+
				"Only click Yes if you are on a trusted home network. Continue?",
			cfg.Port,
		)
	} else {
		msg = fmt.Sprintf(
			"Allow LanDrop through Windows Firewall on your Private network (TCP port %d) so your iPhone can connect?",
			cfg.Port,
		)
	}

	if !winutil.ConfirmDialog("LanDrop — Network Setup", msg) {
		return
	}

	if err := winutil.ConfigureFirewallPrivate(cfg.Port, switchToPrivate); err != nil {
		notify.ShowToast("LanDrop — Firewall", err.Error(), "")
		return
	}
	notify.ShowToast("LanDrop — Firewall Ready", fmt.Sprintf("Inbound TCP port %d is allowed on Private networks.", cfg.Port), "")
}

func (w windowsSystemControl) ConfigureFirewall(port int, switchPublicToPrivate bool) error {
	return winutil.ConfigureFirewallPrivate(port, switchPublicToPrivate)
}

func (w windowsSystemControl) OpenNetworkSettings() error {
	return winutil.OpenNetworkSettings()
}

func (w windowsSystemControl) IsSendToInstalled() bool {
	return winutil.IsExplorerIntegrationInstalled()
}

func (w windowsSystemControl) SetSendTo(enabled bool) error {
	if enabled {
		return winutil.InstallExplorerIntegration(w.exePath)
	}
	return winutil.RemoveExplorerIntegration()
}

func (w windowsSystemControl) IsAutoStartEnabled() bool {
	return winutil.IsAutoStartEnabled()
}

func (w windowsSystemControl) SetAutoStart(enabled bool) error {
	return winutil.SetAutoStart(enabled, w.exePath)
}

func (w windowsSystemControl) OpenReceiveDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return winutil.OpenPathOrURL(dir)
}
