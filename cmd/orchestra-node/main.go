package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"orchestra-node/internal/k3s"
	"orchestra-node/internal/service"
	"orchestra-node/internal/store"
	"orchestra-node/internal/web"
	webassets "orchestra-node/web"
)

// Version is printed by -version and in the log at start. A build can stamp it
// with -ldflags "-X main.Version=0.1.0".
var Version = "dev"

const (
	// 127.0.0.1:8085 avoids colliding with headnode (:8080) and infra-node (:8095) (OD-21).
	defaultAddr    = "127.0.0.1:8085"
	defaultDataDir = "/var/lib/orchestra-node"
)

func main() {
	serviceAction := flag.String("service", "", "manage the systemd service: install, uninstall, start, stop, restart, status")
	addr := flag.String("addr", defaultAddr, "address to listen on, as host:port")
	dataDir := flag.String("data", defaultDataDir, "folder for orchestra-node.db (mode 0700)")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *version {
		fmt.Println(Version)
		return
	}

	if *serviceAction == "" && flag.NArg() > 0 {
		switch strings.ToLower(flag.Arg(0)) {
		case "user":
			if err := userCommand(flag.Args()[1:], *dataDir); err != nil {
				fmt.Fprintf(os.Stderr, "orchestra-node: %v\n", err)
				os.Exit(1)
			}
			return
		case "install", "uninstall", "start", "stop", "restart", "status":
			*serviceAction = strings.ToLower(flag.Arg(0))
			sub := flag.NewFlagSet(*serviceAction, flag.ExitOnError)
			sub.StringVar(addr, "addr", *addr, "")
			sub.StringVar(dataDir, "data", *dataDir, "")
			_ = sub.Parse(flag.Args()[1:])
		}
	}

	listenHost, err := checkAddr(*addr)
	if err != nil {
		slog.Error("invalid -addr", "addr", *addr, "err", err)
		os.Exit(1)
	}

	if *serviceAction != "" {
		if err := service.HandleAction(*serviceAction, *addr, *dataDir); err != nil {
			slog.Error("service action failed", "action", *serviceAction, "err", err)
			os.Exit(1)
		}
		return
	}

	if err := serve(*addr, listenHost, *dataDir); err != nil {
		slog.Error("server stopped with error", "err", err)
		os.Exit(1)
	}
}

func serve(addr, listenHost, dataDir string) error {
	warning, err := store.PrepareDir(dataDir)
	if err != nil {
		return fmt.Errorf("prepare data directory: %w", err)
	}
	if warning != "" {
		slog.Warn(warning)
	}

	db, err := store.OpenDB(filepath.Join(dataDir, store.DBFile))
	if err != nil {
		return err
	}
	defer db.Close()

	if imported, err := store.ImportLegacyAuthJSON(db, dataDir); err != nil {
		return fmt.Errorf("import legacy auth.json: %w", err)
	} else if imported > 0 {
		slog.Info("imported legacy auth.json users as admin", "count", imported)
	}

	if n, err := store.CountUsers(db); err == nil && n == 0 {
		slog.Warn("no users yet; create the first admin", "cmd", fmt.Sprintf("orchestra-node user create --admin -data %s <name>", dataDir))
	}

	mgr := k3s.NewManager(dataDir)
	app := web.NewServer(mgr, db)
	app.Version = Version

	static, err := webassets.Static()
	if err != nil {
		return fmt.Errorf("load web files: %w", err)
	}

	mux := http.NewServeMux()
	// No method on "/": "GET /" would conflict with the "/api/" catch-all.
	mux.Handle("/", static)
	app.Routes(mux)

	srv := &http.Server{
		Addr:              addr,
		Handler:           web.Secure(mux),
		ReadHeaderTimeout: 10 * time.Second,
		// An install streams for minutes, so the write side gets a long limit.
		WriteTimeout: 30 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	slog.Info("orchestra-node listening", "version", Version, "addr", "http://"+addr, "data", dataDir)
	if !isLoopbackHost(listenHost) {
		slog.Warn("listening on non-loopback address; put Caddy with HTTPS in front on a public server", "addr", addr)
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		slog.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		return nil
	}
}

func checkAddr(addr string) (string, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("port must be between 1 and 65535")
	}
	return host, nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
