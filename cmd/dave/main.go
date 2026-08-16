package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/misofm/dave/conformance"
	"github.com/misofm/dave/conformance/capture"
	"github.com/misofm/dave/internal/strictjson"
	"github.com/misofm/dave/probe"
	"github.com/misofm/dave/probe/catalog"
	"github.com/misofm/dave/profile"
	"github.com/misofm/dave/runtime"
	"github.com/misofm/dave/trace"
	"github.com/misofm/dave/transport"
	"github.com/misofm/dave/transport/coremidi"
	"github.com/misofm/dave/wire"
)

const maxRequestBytes = 1 << 20

const daveVersion = "v0alpha1-dev"

type readOnlyMIDI interface {
	transport.ReadOnly
	Close() error
}

var (
	listCoreMIDIEndpoints = coremidi.ListEndpoints
	openCoreMIDIEndpoint  = func(endpoint transport.Endpoint) (readOnlyMIDI, error) {
		return coremidi.OpenEndpoint(endpoint)
	}
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "validate": // Kept as a compact alias during v0alpha.
		return runProfileValidate(args[1:], stdout, stderr)
	case "profile":
		if len(args) < 2 || args[1] != "validate" {
			printUsage(stderr)
			return 2
		}
		return runProfileValidate(args[2:], stdout, stderr)
	case "plan":
		return runPlan(args[1:], stdout, stderr)
	case "midi":
		if len(args) < 2 || args[1] != "list" {
			printUsage(stderr)
			return 2
		}
		return runMIDIList(args[2:], stdout, stderr)
	case "conformance":
		if len(args) < 2 {
			printUsage(stderr)
			return 2
		}
		switch args[1] {
		case "verify":
			return runConformanceVerify(args[2:], stdout, stderr)
		case "capture":
			return runConformanceCapture(args[2:], stdout, stderr)
		default:
			printUsage(stderr)
			return 2
		}
	default:
		printUsage(stderr)
		return 2
	}
}

func runMIDIList(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: dave midi list")
		return 2
	}
	descriptors, err := listCoreMIDIEndpoints()
	if err != nil {
		fmt.Fprintf(stderr, "list CoreMIDI endpoints: %v\n", err)
		return 1
	}
	if len(descriptors) == 0 {
		fmt.Fprintln(stdout, "no unambiguous duplex CoreMIDI endpoints found")
		return 0
	}
	for _, descriptor := range descriptors {
		fmt.Fprintf(stdout, "%q\t%q\n", descriptor.Endpoint, descriptor.Name)
	}
	return 0
}

func runConformanceCapture(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("conformance capture", flag.ContinueOnError)
	flags.SetOutput(stderr)
	endpointValue := flags.String("endpoint", "", "stable endpoint from dave midi list")
	profilePath := flags.String("profile", "", "exact device profile JSON")
	queryID := flags.String("query", "", "registered read-only query ID")
	firmware := flags.String("firmware", "", "device firmware version, or unknown")
	output := flags.String("output", "", "new bundle directory")
	license := flags.String("license", "", "evidence license, for example CC0-1.0")
	contributor := flags.String("contributor", "", "optional contributor name")
	consent := flags.Bool("consent-to-share", false, "confirm the captured state may be shared under --license")
	timeout := flags.Duration("timeout", 2*time.Second, "bounded query response timeout")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *endpointValue == "" || *profilePath == "" || *queryID == "" || *firmware == "" || *output == "" || *license == "" || !*consent {
		fmt.Fprintln(stderr, "usage: dave conformance capture --endpoint ID --profile DEVICE_PROFILE.json --query QUERY_ID --firmware VERSION --output NEW_DIR --license LICENSE --consent-to-share")
		fmt.Fprintln(stderr, "warning: device responses can contain personal patch data; inspect the bundle before publishing")
		return 2
	}
	if *timeout <= 0 || *timeout > probe.MaxTimeout {
		fmt.Fprintf(stderr, "timeout must be positive and no greater than %s\n", probe.MaxTimeout)
		return 2
	}

	profileDocument, parsedProfile, err := loadProfileDocument(*profilePath)
	if err != nil {
		fmt.Fprintf(stderr, "invalid profile: %v\n", err)
		return 1
	}
	endpoint := transport.Endpoint(*endpointValue)
	read, err := registeredRead(parsedProfile, *queryID, endpoint)
	if err != nil {
		fmt.Fprintf(stderr, "invalid registered query: %v\n", err)
		return 1
	}
	driver, err := openCoreMIDIEndpoint(endpoint)
	if err != nil {
		fmt.Fprintf(stderr, "open CoreMIDI endpoint: %v\n", err)
		return 1
	}
	config := probe.Config{
		TraceTransport: "coremidi", Endpoints: []transport.Endpoint{endpoint},
		DefaultTimeout: *timeout, MaxTimeout: *timeout,
		MaxFrames: probe.MaxFrames, QueueCapacity: probe.MaxQueueCapacity,
	}
	if query, ok := read.Single(); ok {
		config.Queries = []transport.Query{query}
	} else if compound, ok := read.Compound(); ok {
		config.CompoundQueries = []transport.CompoundQuery{compound}
	} else {
		_ = driver.Close()
		fmt.Fprintln(stderr, "invalid registered query: catalog returned an empty read")
		return 1
	}
	runner, err := probe.New(driver, config)
	if err != nil {
		_ = driver.Close()
		fmt.Fprintf(stderr, "configure read-only probe: %v\n", err)
		return 1
	}
	result, probeErr := runner.Run(context.Background(), probe.Request{Queries: []string{read.ID()}, Timeout: *timeout})
	if err := driver.Close(); err != nil {
		fmt.Fprintf(stderr, "close CoreMIDI endpoint: %v\n", err)
		return 1
	}
	if err := redactEndpointIdentifiers(result.Records); err != nil {
		fmt.Fprintf(stderr, "redact CoreMIDI endpoint identifiers: %v\n", err)
		return 1
	}
	_, err = capture.WriteBundle(*output, capture.Input{
		ProfileDocument: profileDocument,
		ProfileID:       parsedProfile.ID,
		Device: conformance.Device{
			Manufacturer: parsedProfile.Manufacturer, Model: parsedProfile.Model, Firmware: *firmware, Transport: "coremidi",
		},
		DaveVersion: daveVersion,
		Provenance:  conformance.Provenance{Contributor: *contributor, License: *license, Consent: true},
		Records:     result.Records,
		Evidence:    result.Evidence,
		Redactions:  []string{"CoreMIDI endpoint identifiers in trace metadata and probe.started"},
	})
	if err != nil {
		fmt.Fprintf(stderr, "write conformance bundle: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote read-only conformance bundle to %q; inspect all patch data before publishing\n", *output)
	if probeErr != nil {
		fmt.Fprintf(stderr, "probe did not complete: %v (failed evidence was preserved)\n", probeErr)
		return 1
	}
	return 0
}

func registeredRead(deviceProfile *profile.Profile, queryID string, endpoint transport.Endpoint) (catalog.Read, error) {
	return catalog.RegisteredReadForProfile(deviceProfile, queryID, endpoint)
}

func loadProfileDocument(path string) ([]byte, *profile.Profile, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	document, err := io.ReadAll(io.LimitReader(file, profile.MaxDocumentBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(document) > profile.MaxDocumentBytes {
		return nil, nil, fmt.Errorf("profile exceeds maximum size of %d bytes", profile.MaxDocumentBytes)
	}
	parsed, err := profile.Decode(bytes.NewReader(document))
	if err != nil {
		return nil, nil, err
	}
	return document, parsed, nil
}

func redactEndpointIdentifiers(records []trace.Record) error {
	aliases := make(map[string]string)
	nextAlias := func(endpoint string) string {
		if alias, exists := aliases[endpoint]; exists {
			return alias
		}
		alias := fmt.Sprintf("endpoint-%d", len(aliases)+1)
		aliases[endpoint] = alias
		return alias
	}
	for index := range records {
		if records[index].Semantic != nil && records[index].Semantic.Kind == "probe.started" {
			var started struct {
				Endpoints []string `json:"endpoints"`
				Queries   []string `json:"queries"`
			}
			if err := json.Unmarshal(records[index].Semantic.Data, &started); err != nil {
				return err
			}
			for endpointIndex := range started.Endpoints {
				started.Endpoints[endpointIndex] = nextAlias(started.Endpoints[endpointIndex])
			}
			document, err := json.Marshal(started)
			if err != nil {
				return err
			}
			records[index].Semantic.Data = document
		}
		if records[index].Metadata == nil {
			continue
		}
		if _, exists := records[index].Metadata["endpoint"]; !exists {
			continue
		}
		records[index].Metadata["endpoint"] = nextAlias(records[index].Metadata["endpoint"])
		redactions := records[index].Redactions[:0]
		for _, key := range records[index].Redactions {
			if key != "endpoint" {
				redactions = append(redactions, key)
			}
		}
		records[index].Redactions = redactions
	}
	return nil
}

func runConformanceVerify(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: dave conformance verify BUNDLE_DIR")
		return 2
	}
	manifest, err := conformance.VerifyDir(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "invalid conformance bundle: %v\n", err)
		return 1
	}
	passed, failed, skipped := 0, 0, 0
	for _, testCase := range manifest.Cases {
		switch testCase.Outcome {
		case "passed":
			passed++
		case "failed":
			failed++
		case "skipped":
			skipped++
		}
	}
	fmt.Fprintf(stdout, "verified read-only conformance bundle for %q %q firmware %q: %d passed, %d failed, %d skipped\n",
		manifest.Device.Manufacturer, manifest.Device.Model, manifest.Device.Firmware, passed, failed, skipped)
	return 0
}

func runProfileValidate(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: dave profile validate DEVICE_PROFILE.json")
		return 2
	}
	p, err := profile.LoadFile(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "invalid profile: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "valid %s (%q %q): %d transports, %d scopes, %d properties, %d actions\n",
		p.ID,
		p.Manufacturer,
		p.Model,
		len(p.Transports),
		len(p.StateScopes),
		len(p.Properties),
		len(p.Actions),
	)
	return 0
}

func runPlan(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("plan", flag.ContinueOnError)
	flags.SetOutput(stderr)
	profilePath := flags.String("profile", "", "device profile JSON")
	requestPath := flags.String("request", "", "semantic request JSON")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *profilePath == "" || *requestPath == "" || flags.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: dave plan --profile DEVICE_PROFILE.json --request REQUEST.json")
		return 2
	}

	p, err := profile.LoadFile(*profilePath)
	if err != nil {
		fmt.Fprintf(stderr, "invalid profile: %v\n", err)
		return 1
	}
	request, err := loadRequest(*requestPath)
	if err != nil {
		fmt.Fprintf(stderr, "invalid request: %v\n", err)
		return 1
	}
	plan, err := wire.Build(p, request)
	if err != nil {
		var wireErr *wire.Error
		if errors.As(err, &wireErr) {
			fmt.Fprintf(stderr, "%s: %s\n", wireErr.Code, wireErr.Message)
		} else {
			fmt.Fprintf(stderr, "plan failed: %v\n", err)
		}
		return 1
	}

	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(plan); err != nil {
		fmt.Fprintf(stderr, "encode plan: %v\n", err)
		return 1
	}
	return 0
}

func loadRequest(path string) (runtime.Request, error) {
	f, err := os.Open(path)
	if err != nil {
		return runtime.Request{}, err
	}
	defer f.Close()

	document, err := io.ReadAll(io.LimitReader(f, maxRequestBytes+1))
	if err != nil {
		return runtime.Request{}, err
	}
	if len(document) > maxRequestBytes {
		return runtime.Request{}, fmt.Errorf("request exceeds maximum size of %d bytes", maxRequestBytes)
	}
	if err := strictjson.Validate(document); err != nil {
		return runtime.Request{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	var request runtime.Request
	if err := decoder.Decode(&request); err != nil {
		return runtime.Request{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return runtime.Request{}, errors.New("request contains more than one JSON value")
		}
		return runtime.Request{}, err
	}
	return request, nil
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage:")
	fmt.Fprintln(w, "  dave profile validate DEVICE_PROFILE.json")
	fmt.Fprintln(w, "  dave plan --profile DEVICE_PROFILE.json --request REQUEST.json")
	fmt.Fprintln(w, "  dave midi list")
	fmt.Fprintln(w, "  dave conformance capture --endpoint ID --profile DEVICE_PROFILE.json --query QUERY_ID --firmware VERSION --output NEW_DIR --license LICENSE --consent-to-share")
	fmt.Fprintln(w, "  dave conformance verify BUNDLE_DIR")
}
