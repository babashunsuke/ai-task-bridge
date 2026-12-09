// Command ai-task-bridge is the MCP server for inter-agent work coordination.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/app"
	"github.com/babashunsuke/ai-task-bridge/internal/config"
	"github.com/babashunsuke/ai-task-bridge/internal/mcpserver"
	"github.com/babashunsuke/ai-task-bridge/internal/scheduler"
)

var version = "0.1.0"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		printHint(err, cfgPathFromArgs())
		os.Exit(1)
	}
}

// cfgPathFromArgs extracts --config from argv for use in hints.
func cfgPathFromArgs() string {
	for i, a := range os.Args[1:] {
		if a == "--config" || a == "-config" {
			if i+2 < len(os.Args) {
				return os.Args[i+2]
			}
		}
		if v, ok := strings.CutPrefix(a, "--config="); ok {
			return v
		}
	}
	return "/etc/ai-task-bridge/config.yaml"
}

// printHint writes actionable next steps to stderr so that `systemctl status`
// and `journalctl -u ai-task-bridge` show what to fix.
func printHint(err error, cfgPath string) {
	msg := err.Error()
	hint := ""
	switch {
	case strings.Contains(msg, "Credential") && strings.Contains(msg, "was not found"),
		strings.Contains(msg, "cannot obtain the Gitea token"):
		hint = "The Gitea token is not registered.\n" +
			"  Either store it (encrypted, recommended):\n" +
			"    sudo ai-task-bridge-cli --config " + cfgPath + " gitea-token set\n" +
			"  or disable Gitea for now:\n" +
			"    set gitea.enabled: false in " + cfgPath
	case strings.Contains(msg, "cannot read the configuration file"):
		hint = "The configuration file is missing.\n" +
			"  Install the sample: sudo cp /usr/share/doc/ai-task-bridge/examples/config.yaml.example " + cfgPath + "\n" +
			"  then edit it for your environment."
	case strings.Contains(msg, "cannot parse the configuration file"):
		hint = "The configuration file is invalid (unknown key, wrong type, or bad YAML).\n" +
			"  Check it with: sudo ai-task-bridge-cli --config " + cfgPath + " config validate\n" +
			"  Compare with the current template:\n" +
			"    diff -u " + cfgPath + " /usr/share/doc/ai-task-bridge/examples/config.yaml.example"
	case strings.Contains(msg, "address already in use"):
		hint = "The listen address is already taken by another process.\n" +
			"  Find it:  sudo ss -tlnp | grep ':8140'\n" +
			"  Change server.listen in " + cfgPath + " (the default port is 8140)."
	case strings.Contains(msg, "permission denied"):
		hint = "A file or directory is not accessible to the ai-task-bridge user.\n" +
			"  Check ownership: sudo ls -l /var/lib/ai-task-bridge /srv/ai-task-exchange\n" +
			"  Expected owner: ai-task-bridge:ai-task-bridge (0750)."
	case strings.Contains(msg, "cannot connect to SQLite"), strings.Contains(msg, "cannot open SQLite"):
		hint = "The database could not be opened.\n" +
			"  Check the path and permissions: sudo ls -l /var/lib/ai-task-bridge\n" +
			"  Initialise it: sudo ai-task-bridge-cli --config " + cfgPath + " db migrate"
	}
	if hint == "" {
		hint = "Check the service log for details: sudo journalctl -u ai-task-bridge -n 50"
	}
	fmt.Fprintln(os.Stderr, "\nhint:")
	for _, line := range strings.Split(strings.TrimRight(hint, "\n"), "\n") {
		fmt.Fprintln(os.Stderr, "  "+line)
	}
}

func run() error {
	cfgPath := flag.String("config", "/etc/ai-task-bridge/config.yaml", "path to the configuration file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ai-task-bridge", version)
		return nil
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	logger := app.NewLogger(cfg.Log.Level, cfg.Log.Format, os.Stdout)
	logger = logger.With("service", "ai-task-bridge", "version", version)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.Build(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer a.Close()

	deps := mcpserver.Deps{
		Authenticator: a.Auth,
		Service:       a.Store,
		Logger:        logger,
		Limits: mcpserver.Limits{
			DefaultPageSize:     cfg.Limits.DefaultPageSize,
			MaxPageSize:         cfg.Limits.MaxPageSize,
			MaxRequestBodyBytes: cfg.Server.MaxBodyBytes,
		},
		ServerName:    "ai-task-bridge",
		ServerVersion: version,
	}
	mux := http.NewServeMux()
	mux.Handle(cfg.Server.MCPPath, mcpserver.AuthMiddleware(a.Auth, logger,
		mcpserver.StreamableHandler(deps)))
	mux.HandleFunc(cfg.Server.HealthPath, func(w http.ResponseWriter, r *http.Request) {
		sum, err := a.StatusSummary(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintf(w, `{"status":"error","message":%q}`, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status":"ok","version":%q,"schema_version":%v}`, version, sum["schema_version"])
	})

	srv := &http.Server{
		Addr:         cfg.Server.Listen,
		Handler:      mux,
		ReadTimeout:  time.Duration(cfg.Server.ReadTimeoutSec) * time.Second,
		WriteTimeout: time.Duration(cfg.Server.WriteTimeoutSec) * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	// scheduler: lease reaping and Gitea sync retries
	sched := scheduler.New(scheduler.Options{
		LeaseReapInterval: time.Duration(cfg.Lease.ReapIntervalSeconds) * time.Second,
		GiteaSyncInterval: time.Duration(cfg.Gitea.SyncIntervalSeconds) * time.Second,
		Store:             a.Store,
		Syncer:            a.Syncer,
		Logger:            logger,
		Cleaner:           app.CleanupAdapter{Store: a.Store},
		Cleanup: &scheduler.CleanupSchedule{
			Enabled:       cfg.Retention.Enabled,
			RunAt:         cfg.Retention.RunAt,
			OlderThanDays: cfg.Retention.CompletedTaskDays,
			AuditDays:     cfg.Retention.AuditDays,
		},
	})
	go sched.Run(ctx)

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting the MCP server", "listen", cfg.Server.Listen, "path", cfg.Server.MCPPath)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
