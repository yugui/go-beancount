// Command beancheck loads a beancount ledger through the full processing
// pipeline (pad, balance, validations, plugins) and reports every diagnostic
// it finds.
//
// Usage:
//
//	beancheck [flags] <file>
//
// Out-of-tree postprocessors are loaded from goplug .so files named by the
// repeatable -plugin flag and by the BEANCOUNT_PLUGINS environment variable
// (a path-list-separated list, like PATH), so that plugin directives naming
// them resolve instead of reporting plugin-not-registered.
//
// beancheck exits 0 when the ledger is clean, 1 when the ledger has errors
// (or warnings under -strict), and 2 when beancheck itself cannot run (bad
// arguments, IO failure outside the ledger, plugin load failure, flag parse
// error).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/ext/goplug"
	"github.com/yugui/go-beancount/pkg/ext/goplug/goplugflag"
	"github.com/yugui/go-beancount/pkg/ledger/loader"

	// Side-effect: register every plugin shipped under
	// pkg/ledger/postproc/std and pkg/ledger/postproc/sprout so plugin
	// directives that name the upstream Python module path (e.g.
	// "beancount.plugins.check_closing" or
	// "beansprout.plugins.check_metadata") resolve through the
	// postproc registry. Subset selection by blank-importing
	// individual subpackages remains available to callers that build
	// their own loader frontend.
	_ "github.com/yugui/go-beancount/pkg/ledger/postproc/sprout"
	_ "github.com/yugui/go-beancount/pkg/ledger/postproc/std"
)

var (
	strict      = flag.Bool("strict", false, "treat warnings as errors")
	pluginPaths = goplugflag.Var(flag.CommandLine)
)

func usage() {
	out := flag.CommandLine.Output()
	fmt.Fprintln(out, "Usage: beancheck [flags] <file>")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Loads the beancount ledger rooted at <file>, runs the full plugin")
	fmt.Fprintln(out, "pipeline (pad, balance, validations, ...), and reports every diagnostic.")
	fmt.Fprintln(out, "Exits 1 if the ledger has errors, 2 if the checker itself could not run,")
	fmt.Fprintln(out, "0 otherwise.")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Out-of-tree postprocessors load from -plugin PATH (repeatable) and the")
	fmt.Fprintln(out, "BEANCOUNT_PLUGINS environment variable (a path-list-separated list).")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Flags:")
	flag.PrintDefaults()
}

func main() {
	flag.Usage = usage
	// flag.ExitOnError already maps parse failures to exit 2, matching our
	// "checker meta-failure" convention.
	flag.Parse()
	os.Exit(run(context.Background(), flag.Args(), *strict, *pluginPaths, os.Stderr))
}

// run is the testable entry point. It returns the process exit code. plugins
// are the -plugin flag values, combined with BEANCOUNT_PLUGINS.
func run(ctx context.Context, args []string, strict bool, plugins []string, stderr io.Writer) int {
	switch len(args) {
	case 0:
		// TODO: wire stdin to loader.LoadReader. The entry point now
		// exists, but stdin handling and base-directory configuration
		// are deferred to a follow-up so behavior stays explicit.
		fmt.Fprintln(stderr, "beancheck: no file argument (stdin not yet supported)")
		fmt.Fprintln(stderr, "Usage: beancheck [flags] <file>")
		return 2
	case 1:
		// register postprocessors before loading the ledger
		if err := goplug.LoadAll(plugins); err != nil {
			fmt.Fprintf(stderr, "beancheck: %v\n", err)
			return 2
		}
		return check(ctx, args[0], strict, stderr)
	default:
		fmt.Fprintln(stderr, "beancheck: expected exactly one file argument")
		fmt.Fprintln(stderr, "Usage: beancheck [flags] <file>")
		return 2
	}
}

// check loads filename and reports diagnostics. A non-nil loader error is a
// checker meta-failure (exit 2); all ledger content problems surface as
// diagnostics in ledger.Diagnostics and exit 1.
func check(ctx context.Context, filename string, strict bool, stderr io.Writer) int {
	ledger, err := loader.LoadFile(ctx, filename)
	if err != nil {
		fmt.Fprintf(stderr, "beancheck: %v\n", err)
		return 2
	}
	return report(stderr, ledger.Diagnostics, strict)
}

// report writes each diagnostic to w and returns the exit code per the
// exit-code table documented in the package doc. It is a pure function of its
// inputs so tests can drive it directly without invoking the loader.
//
// Diagnostics are sorted by source position before printing so output for a
// single file reads top-to-bottom. This is purely an output-layer concern:
// the loader API contract still surfaces diagnostics in append order
// (parser, lowering, plugins), and callers that need that order should read
// ledger.Diagnostics directly. Sorting is stable so plugins emitting
// multiple diagnostics at the same position remain in deterministic order.
func report(w io.Writer, diags []ast.Diagnostic, strict bool) int {
	sorted := make([]ast.Diagnostic, len(diags))
	copy(sorted, diags)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i].Span.Start, sorted[j].Span.Start
		if a.Filename != b.Filename {
			return a.Filename < b.Filename
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Column != b.Column {
			return a.Column < b.Column
		}
		return a.Offset < b.Offset
	})

	hasError := false
	hasWarning := false

	for _, d := range sorted {
		fmt.Fprintln(w, d)
		switch d.Severity {
		case ast.Error:
			hasError = true
		case ast.Warning:
			hasWarning = true
		}
	}

	switch {
	case hasError:
		return 1
	case hasWarning && strict:
		return 1
	default:
		return 0
	}
}
