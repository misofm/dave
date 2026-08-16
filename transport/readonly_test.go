package transport

import (
	"bytes"
	"errors"
	"testing"
)

type exactValidator struct {
	endpoint Endpoint
	data     []byte
}

func (v exactValidator) ValidateReadOnlyQuery(endpoint Endpoint, data []byte) error {
	if endpoint != v.endpoint || !bytes.Equal(data, v.data) {
		return errors.New("unexpected query")
	}
	return nil
}

func validatedQuery(t *testing.T, id string, endpoint Endpoint, request, response []byte) Query {
	t.Helper()
	query, err := NewAdapterValidatedQuery(exactValidator{endpoint: endpoint, data: request}, id, endpoint, request, func(frame Frame) error {
		if !bytes.Equal(frame.Data, response) {
			return errors.New("not the response")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return query
}

func TestCompoundQueryRequiresValidatedSameEndpointUniqueSteps(t *testing.T) {
	first := validatedQuery(t, "identity", "device-1", []byte{1}, []byte{2})
	second := validatedQuery(t, "state", "device-1", []byte{3}, []byte{4})
	compound, err := NewCompoundQuery("identity-then-state", first, second)
	if err != nil {
		t.Fatal(err)
	}
	if compound.ID() != "identity-then-state" || compound.Endpoint() != "device-1" || !compound.AdapterValidated() {
		t.Fatalf("compound = %#v", compound)
	}
	steps := compound.Steps()
	steps[0] = Query{}
	if !compound.Steps()[0].AdapterValidated() {
		t.Fatal("Steps aliases compound storage")
	}

	other := validatedQuery(t, "other", "device-2", []byte{5}, []byte{6})
	for _, test := range []struct {
		name  string
		steps []Query
	}{
		{"too few", []Query{first}},
		{"zero value", []Query{first, {}}},
		{"mixed endpoint", []Query{first, other}},
		{"duplicate id", []Query{first, first}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewCompoundQuery("bad", test.steps...); err == nil {
				t.Fatal("invalid compound query was accepted")
			}
		})
	}
}

type countingCollector struct{ count int }

func (c *countingCollector) Consume(frame Frame) (bool, bool, error) {
	c.count++
	return true, c.count == 2, nil
}

func TestCollectingQueryCreatesFreshStateAndPreservesSequence(t *testing.T) {
	var seen uint64
	query, err := NewAdapterValidatedCollectingQuery(
		exactValidator{endpoint: "device-1", data: []byte{1}},
		"multipart", "device-1", []byte{1},
		func() ResponseCollector { return &countingCollector{} },
	)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := query.NewResponseCollector()
	second, _ := query.NewResponseCollector()
	if first == second {
		t.Fatal("collector factory reused mutable state")
	}
	if accepted, complete, err := first.Consume(Frame{Endpoint: "device-1", Data: []byte{2}}); err != nil || !accepted || complete {
		t.Fatalf("first frame = %t, %t, %v", accepted, complete, err)
	}
	if accepted, complete, err := first.Consume(Frame{Endpoint: "device-1", Data: []byte{3}}); err != nil || !accepted || !complete {
		t.Fatalf("second frame = %t, %t, %v", accepted, complete, err)
	}

	single, err := NewAdapterValidatedQuery(exactValidator{endpoint: "device-1", data: []byte{9}}, "single", "device-1", []byte{9}, func(frame Frame) error {
		seen = frame.Sequence
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := single.Match(Frame{Endpoint: "device-1", Data: []byte{8}, Sequence: 42}); err != nil || seen != 42 {
		t.Fatalf("Match sequence = %d, err = %v", seen, err)
	}
}
