package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"semantic-review/internal/review"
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
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: semantic-review [-repo directory] [-references] BASE HEAD")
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	result, err := review.Compare(ctx, *repo, flags.Arg(0), flags.Arg(1))
	if err != nil {
		return fmt.Errorf("building review: %w", err)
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
