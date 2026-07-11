// Package env defines the stable descriptor for BQL query functions and
// holds the global function registry and the compile-time overload
// resolver.
//
// A BQL function is polymorphic: one name may carry several overloads
// distinguished by their ordered input type signature, resolved once at
// compile time. The [Function] descriptor names one such overload — its
// signature, result type, flavor, and implementation. The [Scalar],
// [Accumulator], and [NewAccumulator] types implement the two function
// flavors the engine evaluates; every [Scalar] receives the query-wide
// context, and context-free functions are adapted with [Pure].
//
// Built-in libraries and a future pkg/query/goplug register overloads at
// init time via [Register]; the compiler binds a call site to one overload
// via [Resolve]. The registry is keyed by lowercased function name and
// holds the set of overloads sharing that name.
//
// This package depends only on pkg/query/types and pkg/query/price, so an
// out-of-tree goplug plugin (loaded via pkg/ext/goplug) can compile
// against the descriptor and register overloads without pulling in any
// heavier orchestration package.
package env
