package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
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
	configPath  string
	sendPaths   []string
	noBrowser   bool
	showVersion bool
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

	cfgPath, err := config.ResolveConfigPath(opts.configPath)
	if err != nil {
		fatalError("Failed to resolve config path: " + err.Error())
	}
	cfg, isFirstRun, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		fatalError("Failed to load config: " + err.Error())
	}

	_ = notify.EnsureAUMID()

	// Single-instance IPC check: forward --send files or open /setup if already running.
	if isInstanceRunning(cfg.Port) {
		if len(opts.sendPaths) > 0 {
			if err := forwardQueueToRunning(cfg.Port, opts.sendPaths); err != nil {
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
		LANIPFunc:  netinfo.DetectLANIP,
		IconPNG:    tray.AppIconPNG(),
	})

	addr := fmt.Sprintf("0.0.0.0:%d", cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fatalError(fmt.Sprintf("Port %d is unavailable: %v", cfg.Port, err))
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
	} else if isFirstRun && !opts.noBrowser {
		_ = winutil.OpenPathOrURL(fmt.Sprintf("http://127.0.0.1:%d/setup", cfg.Port))
		cfg.FirstRunCompleted = true
		_ = config.Save(cfgPath, cfg)
	}

	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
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

func isInstanceRunning(port int) bool {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/internal/status", port))
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func forwardQueueToRunning(port int, paths []string) error {
	payload, err := json.Marshal(map[string][]string{"paths": paths})
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(
		fmt.Sprintf("http://127.0.0.1:%d/api/internal/queue", port),
		"application/json",
		bytes.NewReader(payload),
	)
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
