// Package coremidi provides a read-only CoreMIDI transport backend. The pure
// catalog pairing code is testable on every platform; native access is built
// only on macOS with cgo enabled.
package coremidi

import (
	"errors"
	"fmt"
	"sort"

	"github.com/misofm/dave/transport"
)

const (
	MaxEndpoints   = 256
	EndpointScheme = "coremidi"
)

var ErrUnavailable = errors.New("CoreMIDI is unavailable on this platform or without cgo")

// Descriptor is one safely paired CoreMIDI source/destination. All IDs are
// CoreMIDI unique IDs, not mutable catalog indexes. Endpoint is stable across
// re-enumeration as long as the CoreMIDI driver preserves those IDs.
type Descriptor struct {
	Endpoint            transport.Endpoint
	Name                string
	EntityUniqueID      int32
	SourceUniqueID      int32
	DestinationUniqueID int32
}

type nativeEndpoint struct {
	UniqueID       int32
	EntityUniqueID int32
	Name           string
}

// pairDuplex produces one descriptor only when a source and destination share
// the same nonzero CoreMIDI entity unique ID. This deliberately avoids guessing
// from catalog order or display names, which can pair the wrong physical port.
func pairDuplex(sources, destinations []nativeEndpoint) ([]Descriptor, error) {
	if len(sources) > MaxEndpoints || len(destinations) > MaxEndpoints {
		return nil, fmt.Errorf("CoreMIDI source or destination count exceeds %d", MaxEndpoints)
	}
	sourceByEntity := make(map[int32][]nativeEndpoint, len(sources))
	destinationByEntity := make(map[int32][]nativeEndpoint, len(destinations))
	for _, source := range sources {
		if source.UniqueID == 0 || source.EntityUniqueID == 0 {
			continue
		}
		sourceByEntity[source.EntityUniqueID] = append(sourceByEntity[source.EntityUniqueID], source)
	}
	for _, destination := range destinations {
		if destination.UniqueID == 0 || destination.EntityUniqueID == 0 {
			continue
		}
		destinationByEntity[destination.EntityUniqueID] = append(destinationByEntity[destination.EntityUniqueID], destination)
	}

	result := make([]Descriptor, 0)
	for entityID, pairedSources := range sourceByEntity {
		pairedDestinations := destinationByEntity[entityID]
		// A multi-source or multi-destination entity has no documented pairing
		// key below the entity level. Do not manufacture a Cartesian product
		// that could direct a read-only query to the wrong port.
		if len(pairedSources) != 1 || len(pairedDestinations) != 1 {
			continue
		}
		if len(result) >= MaxEndpoints {
			return nil, fmt.Errorf("CoreMIDI duplex pair count exceeds %d", MaxEndpoints)
		}
		source, destination := pairedSources[0], pairedDestinations[0]
		result = append(result, Descriptor{
			Endpoint:            endpointID(entityID, source.UniqueID, destination.UniqueID),
			Name:                pairName(source.Name, destination.Name),
			EntityUniqueID:      entityID,
			SourceUniqueID:      source.UniqueID,
			DestinationUniqueID: destination.UniqueID,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].EntityUniqueID != result[j].EntityUniqueID {
			return result[i].EntityUniqueID < result[j].EntityUniqueID
		}
		if result[i].SourceUniqueID != result[j].SourceUniqueID {
			return result[i].SourceUniqueID < result[j].SourceUniqueID
		}
		return result[i].DestinationUniqueID < result[j].DestinationUniqueID
	})
	return result, nil
}

func endpointID(entityID, sourceID, destinationID int32) transport.Endpoint {
	return transport.Endpoint(fmt.Sprintf("%s:entity:%d:source:%d:destination:%d", EndpointScheme, entityID, sourceID, destinationID))
}

func pairName(source, destination string) string {
	if source == "" {
		return destination
	}
	if destination == "" || source == destination {
		return source
	}
	return source + " / " + destination
}

func validateDescriptor(descriptor Descriptor) error {
	if descriptor.EntityUniqueID == 0 || descriptor.SourceUniqueID == 0 || descriptor.DestinationUniqueID == 0 {
		return fmt.Errorf("CoreMIDI descriptor requires nonzero entity, source, and destination unique IDs")
	}
	if descriptor.Endpoint != endpointID(descriptor.EntityUniqueID, descriptor.SourceUniqueID, descriptor.DestinationUniqueID) {
		return errors.New("CoreMIDI descriptor endpoint does not match stable unique IDs")
	}
	return nil
}
