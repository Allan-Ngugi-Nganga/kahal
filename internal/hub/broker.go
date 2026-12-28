package hub

import (
	"context"
	"errors"
)

var ErrNotImplemented = errors.New("hub: broker backend not implemented")
var ErrBackpressure = errors.New("hub: broker queue full")

// Broker decouples ingestion from the local hub. The default is in-memory;
// ValkeyBroker is a deliberate stub for multi-node self-hosters.
type Broker interface {
	Publish(ctx context.Context, m Message) error
	Messages() <-chan Message
	Close() error
}

type MemoryBroker struct {
	ch chan Message
}

func NewMemoryBroker(capacity int) *MemoryBroker {
	if capacity <= 0 {
		capacity = 4096
	}
	return &MemoryBroker{ch: make(chan Message, capacity)}
}

func (b *MemoryBroker) Publish(ctx context.Context, m Message) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case b.ch <- m:
		return nil
	default:
		return ErrBackpressure
	}
}

func (b *MemoryBroker) Messages() <-chan Message { return b.ch }
func (b *MemoryBroker) Close() error             { return nil }

// ValkeyBroker is intentionally stubbed: a single node must not pay for a
// network hop in its hot path.
type ValkeyBroker struct {
	Addr    string
	Channel string
}

func (b *ValkeyBroker) Publish(context.Context, Message) error { return ErrNotImplemented }
func (b *ValkeyBroker) Messages() <-chan Message               { return nil }
func (b *ValkeyBroker) Close() error                           { return nil }
