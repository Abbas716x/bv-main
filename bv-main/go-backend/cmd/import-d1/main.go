package main

import (
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func main() {
	dumpPath := flag.String("dump", "", "Path to a Wrangler D1 SQL export")
	databasePath := flag.String("db", "", "Destination SQLite database path")
	flag.Parse()
	if *dumpPath == "" || *databasePath == "" {
		fmt.Fprintln(os.Stderr, "usage: import-d1 -dump <d1-export.sql> -db <tx71.db>")
		os.Exit(2)
	}

	if info, err := os.Stat(*databasePath); err == nil && info.Size() > 0 {
		fmt.Fprintln(os.Stderr, "refusing to import into a non-empty database; back it up and use a new destination")
		os.Exit(1)
	} else if err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "check destination:", err)
		os.Exit(1)
	}

	dump, err := os.ReadFile(*dumpPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read D1 export:", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(filepath.Dir(*databasePath), 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "create destination directory:", err)
		os.Exit(1)
	}

	db, err := sql.Open("sqlite", *databasePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open destination:", err)
		os.Exit(1)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		fmt.Fprintln(os.Stderr, "prepare destination:", err)
		os.Exit(1)
	}
	if _, err := db.Exec(string(dump)); err != nil {
		fmt.Fprintln(os.Stderr, "import D1 export:", err)
		os.Exit(1)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		fmt.Fprintln(os.Stderr, "enable foreign keys:", err)
		os.Exit(1)
	}

	var branchCount int64
	if err := db.QueryRow(`SELECT COUNT(*) FROM branches`).Scan(&branchCount); err != nil {
		fmt.Fprintln(os.Stderr, "verify imported branches:", err)
		os.Exit(1)
	}
	fmt.Printf("D1 export imported successfully; branches=%d\n", branchCount)
}
