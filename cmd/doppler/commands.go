package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/health"
	"github.com/aaldebs99/doppler/internal/notify"
	"github.com/aaldebs99/doppler/internal/pihole"
	"github.com/aaldebs99/doppler/internal/schedule"
	"github.com/aaldebs99/doppler/internal/syncer"
)

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2

	shutdownTimeout   = 5 * time.Second
	readHeaderTimeout = 5 * time.Second
)

// loadConfig loads the config and, for serve, applies the serve-only rules.
func loadConfig(path string, env []string, serve bool, stderr io.Writer) (config.Config, bool) {
	cfg, err := config.Load(path, env)
	if err == nil && serve {
		err = cfg.ValidateServe()
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "doppler: invalid config:\n%v\n", err)
		return config.Config{}, false
	}
	return cfg, true
}

func runValidate(path string, env []string, stdout, stderr io.Writer) int {
	cfg, ok := loadConfig(path, env, false, stderr)
	if !ok {
		return exitUsage
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "doppler: render config: %v\n", err)
		return exitFailed
	}
	_, _ = stdout.Write(out)
	return exitOK
}

// newSyncer wires the real Pi-hole client factory into a Syncer.
func newSyncer(cfg config.Config, log *slog.Logger) *syncer.Syncer {
	factory := func(inst config.Instance) (syncer.Client, error) {
		return pihole.New(pihole.Options{
			BaseURL:       inst.URL,
			Password:      inst.Password.Reveal(),
			Timeout:       cfg.HTTP.Timeout.Std(),
			Retries:       cfg.HTTP.Retries,
			TLSSkipVerify: cfg.HTTP.TLSSkipVerify,
			Logger:        log,
		})
	}
	return syncer.New(cfg, factory, log)
}

func newNotifier(cfg config.Config, log *slog.Logger) *notify.Notifier {
	return notify.New(cfg.Webhooks.Success.Reveal(), cfg.Webhooks.Failure.Reveal(), cfg.HTTP.Timeout.Std(), log)
}

func runOnce(ctx context.Context, path string, env []string, stderr io.Writer) int {
	cfg, ok := loadConfig(path, env, false, stderr)
	if !ok {
		return exitUsage
	}
	log := newLogger(stderr, cfg.Log)
	// A signal never cuts the sync short, as in serve: a half-synced replica is worse than a slow
	// shutdown, a restartdns fallback must not run on a dead context, and the orchestrator's grace
	// period bounds the wait.
	stop := context.AfterFunc(ctx, func() { log.Info("shutdown requested; finishing current sync") })
	defer stop()
	runCtx := context.WithoutCancel(ctx)
	report := newSyncer(cfg, log).Run(runCtx)
	newNotifier(cfg, log).Send(runCtx, report)
	if report.Failed {
		return exitFailed
	}
	return exitOK
}

func runServe(ctx context.Context, path string, env []string, stderr io.Writer) int {
	cfg, ok := loadConfig(path, env, true, stderr)
	if !ok {
		return exitUsage
	}
	log := newLogger(stderr, cfg.Log)
	trigger, err := schedule.NewTrigger(cfg.Schedule)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "doppler: invalid config:\n%v\n", err)
		return exitUsage
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Health.Listen)
	if err != nil {
		log.Error("health listen failed", "err", err)
		return exitFailed
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	state := &health.State{}
	slack := cfg.HTTP.Timeout.Std() * time.Duration(cfg.HTTP.Retries+1)
	srv := &http.Server{
		Handler:           health.Handler(state, time.Now, slack),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	log.Info("serving health", "addr", ln.Addr().String())

	sy, notifier := newSyncer(cfg, log), newNotifier(cfg, log)
	// A signal stops the loop between runs, never inside one: a half-synced replica is worse
	// than a slow shutdown, and the orchestrator's grace period bounds the wait.
	var running atomic.Bool
	go func() {
		<-ctx.Done()
		if running.Load() {
			log.Info("shutdown requested; finishing current sync")
		}
	}()
	runOne := func(loopCtx context.Context) {
		runCtx := context.WithoutCancel(loopCtx)
		running.Store(true)
		defer running.Store(false)
		start := time.Now()
		report := sy.Run(runCtx)
		state.SetReport(report)
		notifier.Send(runCtx, report)
		if next, err := trigger.Next(time.Now()); err == nil {
			state.Tick(start, next.Sub(start))
		}
	}
	loopErr := make(chan error, 1)
	go func() { loopErr <- schedule.Loop(ctx, trigger, schedule.RealClock{}, runOne) }()

	code := exitOK
	var loopDone error
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("health server failed", "err", err)
			code = exitFailed
		}
		cancel()
		loopDone = <-loopErr
	case loopDone = <-loopErr:
	}
	if !errors.Is(loopDone, context.Canceled) && !errors.Is(loopDone, context.DeadlineExceeded) {
		log.Error("schedule stopped", "err", loopDone)
		code = exitFailed
	}
	shutCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer stop()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Error("health shutdown failed", "err", err)
	}
	return code
}
