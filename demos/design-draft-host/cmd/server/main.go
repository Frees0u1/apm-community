// Command server starts the design-draft-host service.
//
// Settings come from the environment:
//
//	DDH_DATA_DIR    data folder (default "data")
//	DDH_ADMIN_ADDR  admin listener (default 127.0.0.1:8791)
//	DDH_VIEW_ADDR   read-only view listener (default 127.0.0.1:8792)
//	DDH_ALLOW_LOGINS  comma-separated tailnet logins allowed on the view
//	                  listener (default: empty, no limit)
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
	"strings"
	"syscall"
	"time"

	"design-draft-host/internal/admin"
	"design-draft-host/internal/store"
	"design-draft-host/internal/view"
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
	// AllowLogins limits the view listener to these tailnet logins. Empty
	// means no limit.
	AllowLogins []string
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
	c.AllowLogins = splitList(getenv("DDH_ALLOW_LOGINS"))
	return c, nil
}

// splitList splits s on commas, removes outer spaces and drops empty entries.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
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
	adminLn, err := net.Listen("tcp4", cfg.AdminAddr)
	if err != nil {
		return err
	}
	viewLn, err := net.Listen("tcp4", cfg.ViewAddr)
	if err != nil {
		adminLn.Close()
		return err
	}
	adminSrv := newServer(admin.New(st, token, port, logger))
	viewSrv := newServer(viewHandler(cfg, st, logger))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("admin listener", "url", "http://"+cfg.AdminAddr+"/", "data", st.Dir())
	logger.Info("view listener", "url", "http://"+cfg.ViewAddr+"/", "allowed_logins", len(cfg.AllowLogins))
	return serveAll(ctx, []listener{{adminSrv, adminLn}, {viewSrv, viewLn}})
}

// viewHandler builds the read-only handler and limits it to cfg.AllowLogins.
func viewHandler(cfg config, st *store.Store, logger *slog.Logger) http.Handler {
	return view.AllowLogins(cfg.AllowLogins, view.New(st, logger))
}

func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
}

type listener struct {
	srv *http.Server
	ln  net.Listener
}

// serveAll serves every listener until ctx ends or one Serve fails. It then
// shuts down all servers, waits for them, and returns the first failure.
func serveAll(ctx context.Context, ls []listener) error {
	errs := make(chan error, len(ls))
	for _, l := range ls {
		go func() { errs <- l.srv.Serve(l.ln) }()
	}
	var first error
	select {
	case <-ctx.Done():
	case err := <-errs:
		// A Serve that returns before shutdown is a failure, also a nil one.
		first = err
		if first == nil || errors.Is(first, http.ErrServerClosed) {
			first = errors.New("a server stopped")
		}
		errs <- nil // keep the count: this goroutine has reported
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, l := range ls {
		l.srv.Shutdown(shutdown)
	}
	for range ls {
		if err := <-errs; err != nil && !errors.Is(err, http.ErrServerClosed) && first == nil {
			first = err
		}
	}
	return first
}
