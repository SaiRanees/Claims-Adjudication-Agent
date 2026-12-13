package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
)

const defaultDegraded = "evals/extraction/degraded"

// degradedList writes the degraded set's split file (week 8, session 3): the 25 dev and 25 test
// packets the rule in evals/extraction/degraded.go picks from the scenarios' split. It writes the
// file once, only while it holds no packet, and never changes it: a scenario's line is for good.
func degradedList(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("degraded", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", defaultDegraded, "directory holding the set's split.csv")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	path := filepath.Join(*out, "split.csv")
	have, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	split, err := extraction.Split()
	if err != nil {
		return err
	}
	want := extraction.DegradedSplitFile(split)
	switch {
	case bytes.Equal(have, want):
		fmt.Fprintf(stdout, "%s already lists the %d packets\n", path, 2*extraction.DegradedPerHalf)
		return nil
	case bytes.Count(have, []byte("\n")) > 1:
		return fmt.Errorf("%s already lists packets and differs from the rule's; it is written once and never changed", path)
	}
	if err := os.MkdirAll(*out, 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(path, want, 0o600); err != nil { //nolint:gosec // the -out folder the developer names
		return err
	}
	fmt.Fprintf(stdout, "wrote %d packets into %s\n", 2*extraction.DegradedPerHalf, path)
	return nil
}
