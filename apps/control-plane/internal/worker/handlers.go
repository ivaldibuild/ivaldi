package worker

import (
	"context"
	"errors"
	"fmt"
	"slices"

	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// ErrUnknownMessage means no handler accepts the message's type and version.
// The control plane sends only what the last heartbeat advertised, so it
// points to a bug on one side.
var ErrUnknownMessage = errors.New("no handler for this message")

// Handlers finds the Handler for each message. Its zero value handles nothing.
type Handlers struct{ byType map[string]Handler }

// NewHandlers panics when two handlers claim one type, or one has no version.
func NewHandlers(handlers ...Handler) Handlers {
	byType := make(map[string]Handler, len(handlers))
	for _, h := range handlers {
		if _, taken := byType[h.Type()]; taken || len(h.Versions()) == 0 {
			panic(fmt.Sprintf("worker: message type %q needs exactly one handler with at least one version", h.Type()))
		}
		byType[h.Type()] = h
	}
	return Handlers{byType: byType}
}

// Contracts is what the heartbeat advertises. It is never nil, because the
// control plane requires the field.
func (h Handlers) Contracts() map[string][]int32 {
	contracts := make(map[string][]int32, len(h.byType))
	for name, handler := range h.byType {
		contracts[name] = handler.Versions()
	}
	return contracts
}

func (h Handlers) handle(ctx context.Context, m w.Message) error {
	handler, ok := h.byType[m.Type]
	if !ok || !slices.Contains(handler.Versions(), m.ContractVersion) {
		return ErrUnknownMessage
	}
	return handler.Handle(ctx, m)
}
