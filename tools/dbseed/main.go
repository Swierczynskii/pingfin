// Command dbseed (re)creates the deterministic synthetic PingFin test
// database used by `mise run dev` and manual UI exploration. It is
// Go-only and never touches a real pingfin.db.
//
// Usage:
//
//	go run ./tools/dbseed [--if-missing] [path]
//
// Path defaults to PINGFIN_DB_PATH or data/dev.db. --if-missing leaves an
// existing seeded database untouched (so `mise run dev` keeps local UI
// edits between restarts); run without it to force a clean reseed.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"pingfin/internal/testdb"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "dbseed:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("dbseed", flag.ContinueOnError)
	ifMissing := fs.Bool("if-missing", false, "keep an existing seeded database instead of recreating it")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "Usage: dbseed [--if-missing] [path]")
		_, _ = fmt.Fprintln(fs.Output(), "\nCreate a deterministic synthetic PingFin database (default path: $PINGFIN_DB_PATH or data/dev.db).")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: dbseed [--if-missing] [path]")
	}
	path := "data/dev.db"
	if v := os.Getenv("PINGFIN_DB_PATH"); v != "" {
		path = v
	}
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	}
	if *ifMissing {
		if _, err := os.Stat(path); err == nil {
			_, _ = fmt.Fprintf(stdout, "Seeded database already exists: %s\n", path)
			return nil
		}
	}
	if err := testdb.Create(ctx, path); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Seeded %s (as of %s)\n", path, testdb.AsOf)
	return nil
}
