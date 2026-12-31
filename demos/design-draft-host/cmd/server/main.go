// Command server starts the design-draft-host service.
//
// Settings come from the environment:
//
//	DDH_DATA_DIR    data folder (default "data")
//	DDH_ADMIN_ADDR  admin listener (default 127.0.0.1:8791)
//	DDH_VIEW_ADDR   read-only view listener (default 127.0.0.1:8792)
//	DDH_ROOTS       folders that push_revision may read, separated by the path
//	                list separator (default: the repository root and its
//	                .worktrees folder, found from the working folder)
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
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"design-draft-host/internal/admin"
	"design-draft-host/internal/mcpserver"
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
	// Roots are the absolute folders that push_revision may read. Empty means
	// DDH_ROOTS is not set: run then uses defaultRoots.
	Roots []string
	// AllowLogins limits the view listener to these tailnet logins. Empty
	// means no limit.
	AllowLogins []string
}

// parseRoots splits a list of absolute folders with os.PathListSeparator. It
// skips empty items and refuses a relative one.
func parseRoots(list string) ([]string, error) {
	var roots []string
	for _, r := range filepath.SplitList(list) {
		if r == "" {
			continue
		}
		if !filepath.IsAbs(r) {
			return nil, fmt.Errorf("root %q: the path must be absolute", r)
		}
		roots = append(roots, filepath.Clean(r))
	}
	return roots, nil
}

// defaultRoots walks up from start to the first folder that has a .git entry
// and returns the roots of the path policy for it. It returns nil when there is
// no such folder.
//
// In a linked worktree, .git is a file. The roots are then the main repository
// and its .worktrees folder, and also the worktree itself, which can lie
// outside both. A worktree that the engine creates elsewhere needs DDH_ROOTS.
func defaultRoots(start string) []string {
	for dir := start; ; {
		if fi, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			if fi.Mode().IsRegular() {
				if main := mainRepoRoot(dir); main != "" && main != dir {
					return append(store.DefaultRoots(main), dir)
				}
			}
			return store.DefaultRoots(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

// mainRepoRoot returns the main repository folder of the linked worktree in
// dir. It follows the gitdir line of the .git file, then the commondir file of
// that folder. It returns "" when a file is missing or has another form.
func mainRepoRoot(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return ""
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return ""
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(dir, gitdir)
	}
	common, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return ""
	}
	commonDir := strings.TrimSpace(string(common))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitdir, commonDir)
	}
	commonDir = filepath.Clean(commonDir)
	if filepath.Base(commonDir) != ".git" {
		return ""
	}
	return filepath.Dir(commonDir)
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
	if c.Roots, err = parseRoots(getenv("DDH_ROOTS")); err != nil {
		return config{}, fmt.Errorf("DDH_ROOTS: %w", err)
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
	roots := cfg.Roots
	if len(roots) == 0 {
		wd, _ := os.Getwd()
		roots = defaultRoots(wd)
	}
	policy, err := store.NewPathPolicy(roots, st.Dir())
	if err != nil {
		adminLn.Close()
		viewLn.Close()
		return err
	}
	if len(roots) == 0 {
		logger.Warn("no source roots: push_revision with a path is refused; set DDH_ROOTS")
	}
	logger.Info("source roots for push_revision", "roots", roots)
	mcpHandler := mcpserver.New(st, policy, "http://"+cfg.ViewAddr, logger)
	adminSrv := newServer(admin.New(st, token, port, logger, mcpHandler))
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
