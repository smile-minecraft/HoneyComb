package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/work"
)

// runVerifyContracts implements "hivework verify-contracts". It reads the
// project files of a worktree and prints the verification contracts it
// suggests. It never runs a command and never writes a file, so the caller
// decides whether to save the document as .hivework/verify-contracts.json.
func runVerifyContracts(_ context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlagSet("verify-contracts", stderr)
	root := flags.String("root", ".", "worktree to scan for project files")
	asJSON := flags.Bool("json", false, "print the document as JSON, ready to save as .hivework/verify-contracts.json")
	if code, ok := parseArgs(flags, args, stderr); !ok {
		return code
	}
	path := strings.TrimSpace(*root)
	if path == "" {
		path = "."
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return fail(stderr, "not a directory: %s", path)
	}

	document := work.SuggestedVerifyContracts(path)
	if *asJSON {
		if err := printJSON(stdout, document); err != nil {
			return fail(stderr, "write verify contracts: %v", err)
		}
		return exitOK
	}
	printVerifyContracts(stdout, path, document)
	return exitOK
}

// printVerifyContracts writes the readable summary of a suggestion document.
func printVerifyContracts(out io.Writer, root string, document work.VerifyContractDocument) {
	if len(document.Contracts) == 0 {
		fmt.Fprintf(out, "no verification contracts suggested for %s\n", root)
		return
	}
	fmt.Fprintf(out, "%d suggested verification contract(s) for %s:\n", len(document.Contracts), root)
	for _, contract := range document.Contracts {
		workDir := root
		if contract.Dir != "" {
			workDir = filepath.Join(root, filepath.FromSlash(contract.Dir))
		}
		fmt.Fprintf(out, "  %-24s %-40s %s\n", contract.ID, strings.Join(contract.Command, " "), workDir)
	}
	fmt.Fprintln(out, "save them with: hivework verify-contracts --root . --json > .hivework/verify-contracts.json")
}
