// Command vpnagent runs on the VPN hub.
//
//	vpnagent run          keep OpenVPN and WireGuard equal to the API's peer list
//	vpnagent auth <file>  OpenVPN auth-user-pass-verify (via-file): exit 0 allows
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"zyad.cloud/internal/vpnagent"
)

func main() {
	os.Exit(execute(os.Args[1:], os.Getenv, os.Stderr))
}

// execute returns 0 or 1 and nothing else: OpenVPN 2.6 reads exit code 2 from
// auth-user-pass-verify as "authentication deferred", not as a refusal.
func execute(args []string, getenv func(string) string, stderr io.Writer) int {
	var err error
	switch {
	case len(args) == 2 && args[0] == "auth":
		err = vpnagent.Authenticate(vpnagent.StateDir(getenv), args[1])
	case len(args) == 1 && args[0] == "run":
		err = run(getenv, slog.New(slog.NewTextHandler(stderr, nil)))
	default:
		err = fmt.Errorf("usage: vpnagent run | vpnagent auth <file>")
	}
	if err != nil {
		fmt.Fprintln(stderr, "vpnagent:", err)
		return 1
	}
	return 0
}

func run(getenv func(string) string, log *slog.Logger) error {
	cfg, err := vpnagent.LoadConfig(getenv)
	if err != nil {
		return err
	}
	api, err := vpnagent.NewClient(cfg.APIURL, cfg.TokenFile)
	if err != nil {
		return err
	}
	openVPN := vpnagent.NewOpenVPN(cfg.StateDir, cfg.OpenVPNSocket, log)
	if err := openVPN.EnsureDirs(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	vpnagent.Run(ctx, api, []vpnagent.Backend{openVPN, vpnagent.NewWireGuard(cfg.WGInterface, cfg.StateDir, log)}, cfg.Interval, log)
	return nil
}
