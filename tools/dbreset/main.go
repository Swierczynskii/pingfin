package main

import (
	"fmt"
	"os"

	"pingfin/internal/db"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dbreset:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("usage: dbreset [path]")
	}
	path := "pingfin.db"
	if v := os.Getenv("PINGFIN_DB_PATH"); v != "" {
		path = v
	}
	if len(args) == 1 {
		path = args[0]
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", path+suffix, err)
		}
	}
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		return err
	}
	defer func() { _ = mgr.Close() }()
	fmt.Printf("Initialized %s\n", path)
	return nil
}
