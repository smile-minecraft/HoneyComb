package main

import (
	"context"
	"io"
	"os"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/mcpserver"
)

// runMCP implements "hivework mcp": it serves the Model Context Protocol over
// stdio, so nothing but protocol messages is written to stdout.
func runMCP(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlagSet("mcp", stderr)
	db := flags.String("db", "", "path of the HiveWork database")
	if code, ok := parseArgs(flags, args, stderr); !ok {
		return code
	}

	eng, err := openEngine(ctx, databasePath(*db))
	if err != nil {
		return fail(stderr, "open database: %v", err)
	}
	defer func() { _ = eng.Close() }()

	server, err := mcpserver.New(eng)
	if err != nil {
		return fail(stderr, "start protocol server: %v", err)
	}
	if err := server.Serve(ctx, os.Stdin, stdout); err != nil {
		return fail(stderr, "protocol server: %v", err)
	}
	return exitOK
}
