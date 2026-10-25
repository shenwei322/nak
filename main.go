// Package main implements a small outbound proxy kernel.
//
// It exists because a general-purpose kernel carries far more than this host
// needs. On a 1.6 GB server the full kernel spent memory on a virtual network
// interface, a geo database, per-connection process matching, and health checks
// for every node, which drove the machine into the OOM killer. This kernel does
// exactly one job: expose one SOCKS5 listener per region, forward TCP through the
// region's nodes, and fail over when a node stops answering.
//
// Deliberately absent: TUN, DNS interception, UDP relay, rule engine, geo
// database, process matching. AI API traffic is plain TCP to a known host, so
// none of that is on the path.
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
	"strings"
	"syscall"
	"time"

	"github.com/shenwei322/nak/admin"
	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/control"
	"github.com/shenwei322/nak/menu"
	"github.com/shenwei322/nak/proxy"
	"github.com/shenwei322/nak/region"
	"github.com/shenwei322/nak/socks"
)

func main() {
	configPath := flag.String("f", "", "path to the Clash-compatible profile")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *version {
		fmt.Println(control.Version)
		return
	}

	// No -f means the user typed `nak` by hand, which is a request for the menu
	// rather than for a daemon. systemd always passes -f, so the service path is
	// unaffected and a stray `nak` can never start a second kernel that fails to
	// bind the same ports.
	if *configPath == "" {
		path := defaultProfilePath()
		if err := menu.Run(menu.Options{ConfigPath: path, Version: control.Version}); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}

	if err := run(*configPath); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

// defaultProfilePath picks the profile the menu edits. The installed layout wins
// so the menu on a deployed host edits the file systemd actually reads.
func defaultProfilePath() string {
	const installed = "/opt/nak/sub.yaml"
	if _, err := os.Stat(installed); err == nil {
		return installed
	}
	return "sub.yaml"
}

func run(configPath string) error {
	profile, err := config.Load(configPath)
	if err != nil {
		return err
	}

	settings := profile.Settings()
	handler, handlerErr := newLogHandler(os.Stdout, settings.LogFormat, settings.LogLevel)
	if handlerErr != nil {
		return handlerErr
	}
	logger := slog.New(handler)

	registry := proxy.NewRegistry()
	built, err := proxy.Build(profile, logger)
	if err != nil {
		return err
	}
	registry.Add(built)
	logger.Info("proxies loaded", "count", len(built))

	regions := region.NewManager(registry, logger, settings)
	if err := regions.Initialize(profile); err != nil {
		return err
	}

	router, err := buildRouter(profile, logger)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Health checks are lazy: a region only polls while it carries traffic, so an
	// idle region costs nothing on a memory-constrained host.
	regions.StartHealthChecks(ctx)

	startSubscriptionRefresh(ctx, profile, configPath, logger)

	// Inbound protocol per listener, keyed by port for the same reason as the limits
	// below. A typo has to fail the start: serving SOCKS5 to a client configured for
	// something else produces a hang, not an error the operator can read.
	listenerModes := map[int]string{}
	for _, entry := range profile.Listeners {
		if !socks.KnownListenerType(entry.Type) {
			return fmt.Errorf("listener %q: unknown type %q", entry.Name, entry.Type)
		}
		if entry.Type != "" {
			listenerModes[entry.Port] = entry.Type
		}
	}

	// Rate limits are keyed by the listener's declared port, because ADR-002 makes
	// that port authoritative and a group name's port only a hint.
	rateLimits := map[int]float64{}
	for _, entry := range profile.Listeners {
		if entry.RateLimit == "" {
			continue
		}
		rate, parseErr := socks.ParseRateLimit(entry.RateLimit)
		if parseErr != nil {
			return fmt.Errorf("listener %q: %w", entry.Name, parseErr)
		}
		rateLimits[entry.Port] = rate
	}

	quotas := map[int]int64{}
	for _, entry := range profile.Listeners {
		if entry.Quota == "" {
			continue
		}
		total, parseErr := socks.ParseBytes(entry.Quota)
		if parseErr != nil {
			return fmt.Errorf("listener %q quota: %w", entry.Name, parseErr)
		}
		quotas[entry.Port] = int64(total)
	}

	var listeners []*socks.Server
	listenerByPort := map[int]*socks.Server{}
	for _, endpoint := range regions.Endpoints() {
		server := socks.NewServer(endpoint, regions, logger, settings.IdleTimeout)
		if router != nil {
			server.SetRouter(router)
		}
		if rate, ok := rateLimits[endpoint.Port]; ok {
			server.SetRateLimit(rate)
			logger.Warn("listener rate limit applied", "region", endpoint.Region, "bytes_per_second", rate)
		}
		if total, ok := quotas[endpoint.Port]; ok {
			server.SetQuota(total)
			logger.Warn("listener quota applied", "region", endpoint.Region, "total_bytes", total)
		}
		listenerByPort[endpoint.Port] = server
		listener, err := net.Listen("tcp", endpoint.Address)
		if err != nil {
			return fmt.Errorf("listen %s: %w", endpoint.Address, err)
		}
		listeners = append(listeners, server)
		mode := listenerModes[endpoint.Port]
		if mode == "" {
			mode = socks.ModeSocks
		}
		go func() {
			if serveErr := server.ServeAs(ctx, listener, mode); serveErr != nil && !errors.Is(serveErr, net.ErrClosed) {
				logger.Error("listener stopped", "address", endpoint.Address, "error", serveErr)
			}
		}()
		logger.Info("region listener ready", "region", endpoint.Region,
			"address", endpoint.Address, "type", mode)
	}
	defer func() {
		for _, server := range listeners {
			server.Close()
		}
	}()

	// A controller is optional: the console reads region metadata from it, but a
	// kernel without one still forwards traffic.
	var controllerServer *control.Server
	if address := strings.TrimSpace(settings.ExternalController); address != "" {
		// Operator edits live in an override file so they survive a restart without
		// rewriting the subscription profile the provider owns.
		overridePath := settings.OverridePath
		if overridePath == "" {
			overridePath = configPath + ".override.yaml"
		}
		adminManager := admin.NewManager(overridePath, registry, regions)
		if err := adminManager.Load(); err != nil {
			return fmt.Errorf("load override: %w", err)
		}

		controllerListener, err := net.Listen("tcp", address)
		if err != nil {
			return fmt.Errorf("controller listen %s: %w", address, err)
		}
		controllerServer, err = control.NewServer(regions, registry, adminManager, logger, settings)
		if err == nil {
			// The callback is what keeps port order stable across polls; a map here
			// would reshuffle the array on every request.
			order := make([]int, 0, len(listenerByPort))
			for _, entry := range profile.Listeners {
				if _, ok := listenerByPort[entry.Port]; ok {
					order = append(order, entry.Port)
				}
			}
			controllerServer.SetListenerStats(func() []control.ListenerStats {
				stats := make([]control.ListenerStats, 0, len(order))
				for _, port := range order {
					used, limit := listenerByPort[port].QuotaUsage()
					stats = append(stats, control.ListenerStats{
						Port: port, Used: used, Limit: limit, Rate: rateLimits[port],
					})
				}
				return stats
			})
		}
		if err != nil {
			return err
		}
		go func() {
			if serveErr := controllerServer.Serve(controllerListener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				logger.Error("controller stopped", "error", serveErr)
			}
		}()
		logger.Info("controller listening", "address", address, "override", overridePath)
	}

	<-ctx.Done()
	logger.Info("shutting down")

	if controllerServer != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = controllerServer.Shutdown(shutdownCtx)
	}
	return nil
}
