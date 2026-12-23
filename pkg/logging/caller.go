package logging

// CallerSkipper is implemented by a Logger that records where it was called
// from, so a Logger wrapping it can leave its own frames out.
type CallerSkipper interface {
	// WithCallerSkip returns a Logger that reports the caller n frames
	// further up the stack.
	WithCallerSkip(n int) Logger
}

// SkipCallers returns l reporting the caller n frames further up the stack,
// or l itself when it records no caller. A Logger that wraps another calls
// it with 1 for its own frame, and implements CallerSkipper by passing n on.
func SkipCallers(l Logger, n int) Logger {
	if s, ok := l.(CallerSkipper); ok {
		return s.WithCallerSkip(n)
	}
	return l
}
