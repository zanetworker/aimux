package cmd

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/ledger"
	aimuxotel "github.com/zanetworker/aimux/internal/otel"
)

// idleCompact is how long a session goes without events before the
// collector saves its totals and drops its spans from memory.
const idleCompact = 30 * time.Minute

// collectReplayBytes is how much received telemetry the collector keeps in memory for readers on this machine.
const collectReplayBytes = 64 << 20

func newCollectCmd() *cobra.Command {
	var port int
	var flushInterval time.Duration
	var writeLedger bool

	cmd := &cobra.Command{
		Use:   "collect",
		Short: "Run headless OTEL collector",
		Long:  "Listen for OTLP/HTTP spans from Claude Code and persist per-tool token breakdowns to ~/.aimux/data/context/. Designed to run as a launchd agent.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _ := config.Load(config.DefaultPath())

			if port == 0 {
				port = cfg.OTELReceiverPort()
			}

			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("home dir: %w", err)
			}
			dataDir := filepath.Join(home, ".aimux", "data", "context")

			store := aimuxotel.NewSpanStore()
			receiver := aimuxotel.NewReceiverWithVersion(store, port, rootCmd.Version)
			// The one receiver on this machine: the TUI and the dashboard read what it received instead of
			// listening themselves.
			if err := receiver.KeepForReplay(collectReplayBytes, aimuxotel.ReplayTokenPath(filepath.Join(home, ".aimux"))); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "aimux collect: readers cannot share this receiver: %v\n", err)
			}
			if writeLedger {
				// What only the harness knows goes to the ledger. A ledger that cannot be opened is said in
				// health and on stderr; the collector still receives.
				writer, err := ledger.OpenWriter(filepath.Join(home, ".aimux", "ledger"), "collector")
				if err != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "aimux collect: the ledger is off: %v\n", err)
				} else {
					defer func() { _ = writer.Close() }()
				}
				receiver.SetLedger(writer)
			}
			if err := receiver.Start(); err != nil {
				return fmt.Errorf("start receiver on :%d: %w", port, err)
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "aimux collect: listening on :%d, flushing every %s to %s\n", port, flushInterval, dataDir)

			tracker := aimuxotel.NewTracker(dataDir)
			ticker := time.NewTicker(flushInterval)
			defer ticker.Stop()

			sig := make(chan os.Signal, 1)
			signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

			for {
				select {
				case <-ticker.C:
					if store.HasData() {
						_ = tracker.Flush(store)
					}
					// Every tick, even when empty: retries failed state saves.
					_ = tracker.Compact(store, time.Now().Add(-idleCompact))
				case <-sig:
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), "shutting down...")
					receiver.Stop()
					// Save every session so a restart keeps its counts.
					if err := tracker.Compact(store, time.Now().Add(time.Second)); err != nil {
						_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "aimux collect: final save failed: %v\n", err)
					}
					return nil
				}
			}
		},
	}

	cmd.Flags().IntVar(&port, "port", 0, "OTEL receiver port (default: from config or 4318)")
	cmd.Flags().BoolVar(&writeLedger, "ledger", true, "Write what only the harness knows to the ledger: a tool call's duration and class of failure, a subagent's kind")
	cmd.Flags().DurationVar(&flushInterval, "flush-interval", 10*time.Second, "How often to write tracker JSON")

	return cmd
}
