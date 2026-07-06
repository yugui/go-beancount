// Package goplug loads go-beancount extension plugins from Go plugin shared
// objects (.so files) built with `go build -buildmode=plugin`.
//
// # Contract
//
// A plugin .so MUST export two symbols:
//
//   - Manifest — a value of type [Manifest] carrying the plugin's
//     metadata. Read by the loader before any plugin code runs so an
//     incompatible plugin is rejected without side effects.
//   - InitPlugin — a function of type func() error. Invoked after the
//     Manifest check passes. Its job is to register the plugin's
//     implementations into whichever extension registries it serves.
//     Returning a non-nil error aborts the load.
//
// goplug itself is registry-agnostic: it knows nothing about what a plugin
// registers, only that it must export Manifest and InitPlugin. The
// registries a plugin may target are:
//
//   - [github.com/yugui/go-beancount/pkg/ledger/postproc.Register] — post-processors
//   - [github.com/yugui/go-beancount/pkg/quote/source.Register] — quote sources
//   - [github.com/yugui/go-beancount/pkg/query/env.Register] — BQL functions
//   - [github.com/yugui/go-beancount/pkg/importer.RegisterFactory] and
//     [github.com/yugui/go-beancount/pkg/importer/hook.RegisterFactory] —
//     importer and hook kinds
//
// Because Go plugins share the host process's runtime and linked packages,
// a call to one of these Register functions inside the plugin mutates the
// same registry the host reads from — there is no separate per-plugin
// registry.
//
// # Build constraints
//
// Plugins must be built with:
//
//   - The same Go toolchain version as the host binary.
//   - The same module dependency graph — including the same version of
//     github.com/yugui/go-beancount — as the host binary.
//   - GOOS supporting Go plugins: linux, freebsd, or darwin.
//   - cgo enabled (plugin mode requires it).
//
// Go's standard library [plugin.Open] enforces build-graph parity by
// rejecting a .so whose package build IDs don't match the host's. This
// package additionally checks [APIVersion] (currently 2) against the
// plugin-supplied value so operators get a clearer message when the goplug
// contract itself evolves incompatibly.
//
// # Example
//
// A minimal post-processor plugin looks like this:
//
//	package main
//
//	import (
//	    "context"
//
//	    "github.com/yugui/go-beancount/pkg/ledger/postproc"
//	    "github.com/yugui/go-beancount/pkg/ext/goplug"
//	)
//
//	var Manifest = goplug.Manifest{
//	    APIVersion: goplug.APIVersion,
//	    Name:       "github.com/example/hello",
//	    Version:    "v0.1.0",
//	}
//
//	var plug postproc.PluginFunc = func(ctx context.Context, in postproc.Input) (postproc.Result, error) {
//	    return postproc.Result{}, nil
//	}
//
//	func InitPlugin() error {
//	    postproc.Register("github.com/example/hello", plug)
//	    return nil
//	}
//
// Build it with:
//
//	go build -buildmode=plugin -o hello.so ./path/to/plugin
//
// And load it from the host:
//
//	if err := goplug.Load("hello.so"); err != nil { ... }
//	if err := postproc.Apply(ctx, ledger); err != nil { ... } // plugin runs
//	                                                          // when its directive
//	                                                          // is encountered;
//	                                                          // findings land in
//	                                                          // ledger.Diagnostics.
package goplug
