// Command server starts the design-draft-host service.
//
// Settings come from the environment:
//
//	DDH_DATA_DIR    data folder (default "data")
//	DDH_ADMIN_ADDR  admin listener (default 127.0.0.1:8791)
//	DDH_VIEW_ADDR   view listener (default 127.0.0.1:8792)
//
// Both addresses must be IPv4 loopback addresses: 127.0.0.1 with a port.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"design-draft-host/internal/admin"
	"design-draft-host/internal/store"
)

const (
	defaultDataDir   = "data"
	defaultAdminAddr = "127.0.0.1:8791"
	defaultViewAddr  = "127.0.0.1:8792"
)

type config struct {
	DataDir   string
	AdminAddr string
	ViewAddr  string
}

// parseLoopback checks that addr is 127.0.0.1 with a port, and returns it in
// that form. It refuses an empty host, a host name, the unspecified address,
// IPv6, any other address and a missing or invalid port.
func parseLoopback(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("address %q: want 127.0.0.1:<port>", addr)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || ip != netip.AddrFrom4([4]byte{127, 0, 0, 1}) {
		return "", fmt.Errorf("address %q: the host must be the IPv4 loopback address 127.0.0.1", addr)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("address %q: the port must be a number from 1 to 65535", addr)
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(n)), nil
}

func loadConfig(getenv func(string) string) (config, error) {
	pick := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}
	c := config{DataDir: pick("DDH_DATA_DIR", defaultDataDir)}
	var err error
	if c.AdminAddr, err = parseLoopback(pick("DDH_ADMIN_ADDR", defaultAdminAddr)); err != nil {
		return config{}, fmt.Errorf("DDH_ADMIN_ADDR: %w", err)
	}
	if c.ViewAddr, err = parseLoopback(pick("DDH_VIEW_ADDR", defaultViewAddr)); err != nil {
		return config{}, fmt.Errorf("DDH_VIEW_ADDR: %w", err)
	}
	if c.AdminAddr == c.ViewAddr {
		return config{}, errors.New("DDH_ADMIN_ADDR and DDH_VIEW_ADDR must differ")
	}
	return c, nil
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("stop", "error", err.Error())
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir, store.Options{})
	if err != nil {
		return err
	}
	token, err := admin.LoadOrCreateToken(st.Dir())
	if err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(cfg.AdminAddr)
	ln, err := net.Listen("tcp4", cfg.AdminAddr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           admin.New(st, token, port, logger),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	logger.Info("admin listener", "url", "http://"+cfg.AdminAddr+"/", "data", st.Dir())
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
