// Command-line tool for listing archived dependencies in Go projects.
// Provides commands to scan go.mod files and report archived GitHub modules.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/urfave/cli/v3"
	"github.com/wayneashleyberry/gh-arc/internal/gomod"
)

func setDefaultLogger(level slog.Leveler) {
	handler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	})

	slog.SetDefault(slog.New(handler))
}

func main() {
	os.Exit(run())
}

// run wires up and executes the CLI, returning the process exit code. It is
// kept separate from main so that deferred cleanup runs before os.Exit.
func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	setDefaultLogger(slog.LevelInfo)

	cmd := &cli.Command{
		Name:  "arc",
		Usage: "List archived dependencies",
		// Handle exit codes in run() so deferred cleanup executes, rather than
		// letting urfave/cli call os.Exit directly.
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  "debug",
				Usage: "Print debug logs",
			},
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			if cmd.Bool("debug") {
				setDefaultLogger(slog.LevelDebug)
			}

			return ctx, nil
		},
		Commands: []*cli.Command{
			{
				Name:  "gomod",
				Usage: "List archived go modules",
				Flags: []cli.Flag{
					&cli.BoolFlag{
						Name:  "indirect",
						Usage: "Include indirect go modules",
					},
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					count, err := gomod.ListArchived(ctx, os.Stdout, cmd.Bool("indirect"))
					if err != nil {
						return fmt.Errorf("failed to list archived go modules: %w", err)
					}

					if count > 0 {
						return cli.Exit("", 1)
					}

					return nil
				},
			},
		},
	}

	err := cmd.Run(ctx, os.Args)
	if err == nil {
		return 0
	}

	var exitCoder cli.ExitCoder
	if errors.As(err, &exitCoder) {
		if msg := exitCoder.Error(); msg != "" {
			fmt.Fprintln(os.Stderr, msg)
		}

		return exitCoder.ExitCode()
	}

	fmt.Fprintln(os.Stderr, err)

	return 1
}
