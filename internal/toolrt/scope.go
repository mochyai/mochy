package toolrt

import "github.com/mochyai/mochy/internal/llm"

// scopeOpt is the implementation-specific option that carries a Scope.
// Only toolrt sets it, so a tool reached without WithScope sees none.
type scopeOpt struct {
	sc  Scope
	set bool
}

// WithScope passes sc to a plain InvokableTool as an explicit call option.
func WithScope(sc Scope) llm.ToolOption {
	return llm.WrapToolImplOptFn(func(o *scopeOpt) {
		o.sc = sc
		o.set = true
	})
}

// ScopeOf returns the Scope passed by WithScope; the last one wins. It
// reports false when the tool was called without one.
func ScopeOf(opts ...llm.ToolOption) (Scope, bool) {
	o := llm.GetToolImplOptions(&scopeOpt{}, opts...)
	return o.sc, o.set
}
