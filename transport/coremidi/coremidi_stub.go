//go:build !darwin || !cgo

package coremidi

import (
	"context"

	"github.com/misofm/dave/transport"
)

// Driver is the compile-safe unavailable implementation outside macOS/cgo.
// It exists so callers can feature-detect through ErrUnavailable without
// importing platform-specific packages conditionally.
type Driver struct{}

func ListEndpoints() ([]Descriptor, error) { return nil, ErrUnavailable }

func Open(Descriptor) (*Driver, error) { return nil, ErrUnavailable }

func OpenEndpoint(transport.Endpoint) (*Driver, error) { return nil, ErrUnavailable }

func (*Driver) Descriptor() Descriptor { return Descriptor{} }

func (*Driver) Close() error { return ErrUnavailable }

func (*Driver) Listen(context.Context, transport.Endpoint, transport.Listener) (transport.Subscription, error) {
	return nil, ErrUnavailable
}

func (*Driver) Query(context.Context, transport.Query) (transport.QueryReceipt, error) {
	return transport.QueryReceipt{}, ErrUnavailable
}

var _ transport.ReadOnly = (*Driver)(nil)
