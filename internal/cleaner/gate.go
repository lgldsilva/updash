package cleaner

import (
	"context"
	"fmt"
	"time"

	"github.com/lgldsilva/updash/internal/model"
)

// gateKey marks a run context with the user's cancellation context (the gate).
type gateKey struct{}

// runContext returns the context one item runs under. It is detached from the
// user's cancellation, so a command already running finishes, and it is
// bounded by the item timeout, which is reapplied because WithoutCancel drops
// deadlines. The user's context travels as the gate that stops the next step.
func runContext(gate context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	run, cancel := context.WithTimeout(context.WithoutCancel(gate), timeout)
	return context.WithValue(run, gateKey{}, gate), cancel
}

// gateOf returns the user's cancellation context. A context without a gate
// (a direct call) is its own gate.
func gateOf(ctx context.Context) context.Context {
	if gate, ok := ctx.Value(gateKey{}).(context.Context); ok {
		return gate
	}
	return ctx
}

// gateErr reports whether the user cancelled. It only stops the next step; it
// never kills a command that is already running.
func gateErr(ctx context.Context) error {
	return gateOf(ctx).Err()
}

// notStarted is the result of an item the user cancelled before it started.
func notStarted(item *model.Item, err error) *Result {
	return &Result{Item: item, Success: false, Error: "cancelled before start: " + err.Error()}
}

// cancelledLeft is the error text for work skipped after a cancel.
func cancelledLeft(n int) string {
	return fmt.Sprintf("cancelled: %d step(s) not started", n)
}
