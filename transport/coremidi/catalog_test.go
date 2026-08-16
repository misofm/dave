package coremidi

import (
	"reflect"
	"testing"

	"github.com/misofm/dave/transport"
)

func TestPairDuplexUsesStableEntityAndUniqueIDs(t *testing.T) {
	sources := []nativeEndpoint{
		{UniqueID: 102, EntityUniqueID: 20, Name: "Keyboard B"},
		{UniqueID: 501, EntityUniqueID: 50, Name: "Other source"},
		{UniqueID: 101, EntityUniqueID: 10, Name: "Keyboard"},
	}
	destinations := []nativeEndpoint{
		{UniqueID: 202, EntityUniqueID: 10, Name: "Keyboard"},
		{UniqueID: 203, EntityUniqueID: 20, Name: "Keyboard B"},
		{UniqueID: 601, EntityUniqueID: 60, Name: "Other destination"},
	}
	got, err := pairDuplex(sources, destinations)
	if err != nil {
		t.Fatal(err)
	}
	want := []Descriptor{
		{Endpoint: transport.Endpoint("coremidi:entity:10:source:101:destination:202"), Name: "Keyboard", EntityUniqueID: 10, SourceUniqueID: 101, DestinationUniqueID: 202},
		{Endpoint: transport.Endpoint("coremidi:entity:20:source:102:destination:203"), Name: "Keyboard B", EntityUniqueID: 20, SourceUniqueID: 102, DestinationUniqueID: 203},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paired descriptors = %#v, want %#v", got, want)
	}
}

func TestPairDuplexSkipsAmbiguousEntities(t *testing.T) {
	got, err := pairDuplex(
		[]nativeEndpoint{{UniqueID: 1, EntityUniqueID: 9}, {UniqueID: 2, EntityUniqueID: 9}},
		[]nativeEndpoint{{UniqueID: 3, EntityUniqueID: 9}},
	)
	if err != nil || len(got) != 0 {
		t.Fatalf("ambiguous entity pairing = %#v, %v", got, err)
	}
}

func TestPairDuplexFailsClosedForUnstableOrExcessiveCatalog(t *testing.T) {
	got, err := pairDuplex(
		[]nativeEndpoint{{UniqueID: 1, EntityUniqueID: 0, Name: "no entity"}, {UniqueID: 0, EntityUniqueID: 2, Name: "no id"}},
		[]nativeEndpoint{{UniqueID: 3, EntityUniqueID: 2, Name: "destination"}},
	)
	if err != nil || len(got) != 0 {
		t.Fatalf("unstable endpoint pairing = %#v, %v", got, err)
	}
	tooMany := make([]nativeEndpoint, MaxEndpoints+1)
	if _, err := pairDuplex(tooMany, nil); err == nil {
		t.Fatal("pairDuplex accepted oversized source catalog")
	}
}

func TestValidateDescriptorRejectsForgedEndpoint(t *testing.T) {
	descriptor := Descriptor{Endpoint: "coremidi:entity:1:source:2:destination:3", EntityUniqueID: 1, SourceUniqueID: 2, DestinationUniqueID: 3}
	if err := validateDescriptor(descriptor); err != nil {
		t.Fatal(err)
	}
	descriptor.Endpoint = "coremidi:index:0"
	if err := validateDescriptor(descriptor); err == nil {
		t.Fatal("validateDescriptor accepted forged transient endpoint")
	}
}
