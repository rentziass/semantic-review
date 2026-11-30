package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"semantic-review/internal/review"
	"semantic-review/internal/web"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "semantic-review:", err)
		os.Exit(1)
	}
}

func run() error {
	flags := flag.NewFlagSet("semantic-review", flag.ContinueOnError)
	repo := flags.String("repo", ".", "repository directory")
	references := flags.Bool("references", false, "analyze explicit Go references in the saved working tree (active build configuration, including tests)")
	browser := flags.Bool("web", false, "serve a read-only browser review on localhost")
	port := flags.Int("port", 0, "web server port (0 selects an available port)")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: semantic-review [-repo directory] [-references] [-web [-port number]] BASE HEAD")
		flags.PrintDefaults()
	}
	if err := flags.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return fmt.Errorf("parsing arguments: %w", err)
	}
	if flags.NArg() != 2 {
		flags.Usage()
		return fmt.Errorf("expected two committed Git revisions")
	}
	if *port < 0 || *port > 65535 {
		return fmt.Errorf("port must be between 0 and 65535")
	}
	if *port != 0 && !*browser {
		return fmt.Errorf("-port requires -web")
	}
	if *browser && *references {
		return fmt.Errorf("-references analyzes the working tree and is only supported in JSON mode")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := review.Compare(ctx, *repo, flags.Arg(0), flags.Arg(1))
	if err != nil {
		return fmt.Errorf("building review: %w", err)
	}
	if *browser {
		if err := web.Serve(ctx, result, *port, os.Stdout); err != nil {
			return fmt.Errorf("running web review: %w", err)
		}
		return nil
	}
	if *references {
		review.EnrichReferences(ctx, &result)
		if result.ReferenceAnalysis.Status == "error" {
			fmt.Fprintln(os.Stderr, "semantic-review: reference analysis:", result.ReferenceAnalysis.Reason)
		}
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		return fmt.Errorf("writing JSON: %w", err)
	}
	return nil
}
