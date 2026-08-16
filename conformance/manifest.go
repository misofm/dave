// Package conformance validates offline evidence contributed by hardware owners.
// It deliberately does not open MIDI devices or execute test cases.
package conformance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/misofm/dave/internal/strictjson"
	"github.com/misofm/dave/probe"
	"github.com/misofm/dave/probe/catalog"
	deviceprofile "github.com/misofm/dave/profile"
	"github.com/misofm/dave/trace"
	"github.com/misofm/dave/transport"
)

const (
	SchemaV0Alpha1    = "urn:dave:conformance:v0alpha1"
	ManifestFilename  = "dave-conformance.json"
	maxManifestBytes  = 1 << 20
	maxArtifactBytes  = 64 << 20
	maxItems          = 4096
	maxTextCharacters = 4096
	ProfileMediaType  = "application/json"
	TraceMediaType    = "application/x-ndjson"
	ReportMediaType   = "application/vnd.dave.probe-evidence+json"
)

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type stepWindowEnd struct {
	QueryID   string `json:"queryID"`
	StepID    string `json:"stepID"`
	StepIndex int    `json:"stepIndex"`
	Outcome   string `json:"outcome"`
}

// Manifest binds a declared hardware/firmware identity to immutable evidence.
// Serial numbers are intentionally not part of this contract.
type Manifest struct {
	Schema     string     `json:"schema"`
	Profile    Profile    `json:"profile"`
	Device     Device     `json:"device"`
	Run        Run        `json:"run"`
	Provenance Provenance `json:"provenance"`
	Artifacts  []Artifact `json:"artifacts"`
	Cases      []Case     `json:"cases"`
	Redactions []string   `json:"redactions,omitempty"`
}

type Profile struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

type Device struct {
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	Firmware     string `json:"firmware"`
	Transport    string `json:"transport"`
}

type Run struct {
	DaveVersion string `json:"dave_version"`
	Mode        string `json:"mode"`
}

type Provenance struct {
	Contributor string `json:"contributor,omitempty"`
	License     string `json:"license"`
	Consent     bool   `json:"consent"`
}

type Artifact struct {
	Path      string `json:"path"`
	Role      string `json:"role"`
	MediaType string `json:"media_type"`
	SHA256    string `json:"sha256"`
	Bytes     int64  `json:"bytes"`
}

type Case struct {
	ID        string   `json:"id"`
	Operation string   `json:"operation"`
	Outcome   string   `json:"outcome"`
	Evidence  []string `json:"evidence,omitempty"`
	Detail    string   `json:"detail,omitempty"`
}

// Load reads and validates a manifest but does not inspect its artifacts.
func Load(r io.Reader) (Manifest, error) {
	document, err := io.ReadAll(io.LimitReader(r, maxManifestBytes+1))
	if err != nil {
		return Manifest{}, err
	}
	if len(document) > maxManifestBytes {
		return Manifest{}, fmt.Errorf("conformance manifest exceeds maximum size of %d bytes", maxManifestBytes)
	}
	if err := strictjson.Validate(document); err != nil {
		return Manifest{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return Manifest{}, errors.New("conformance manifest contains more than one JSON value")
		}
		return Manifest{}, err
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func LoadFile(path string) (Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return Manifest{}, err
	}
	defer f.Close()
	return Load(f)
}

func (m Manifest) Validate() error {
	if m.Schema != SchemaV0Alpha1 {
		return fmt.Errorf("schema must be %q", SchemaV0Alpha1)
	}
	if !requiredText(m.Profile.ID) || !sha256Pattern.MatchString(m.Profile.SHA256) {
		return errors.New("profile id and lowercase SHA-256 are required")
	}
	if !requiredText(m.Device.Manufacturer) || !requiredText(m.Device.Model) || !requiredText(m.Device.Firmware) || !requiredText(m.Device.Transport) {
		return errors.New("device manufacturer, model, firmware, and transport are required")
	}
	if !requiredText(m.Run.DaveVersion) || m.Run.Mode != "read-only" {
		return errors.New("run dave_version is required and mode must be read-only")
	}
	if !m.Provenance.Consent || !requiredText(m.Provenance.License) || !optionalText(m.Provenance.Contributor) {
		return errors.New("provenance consent and license are required")
	}
	if len(m.Artifacts) == 0 || len(m.Artifacts) > maxItems {
		return fmt.Errorf("artifacts must contain between 1 and %d items", maxItems)
	}
	if len(m.Cases) == 0 || len(m.Cases) > maxItems {
		return fmt.Errorf("cases must contain between 1 and %d items", maxItems)
	}
	artifacts := make(map[string]struct{}, len(m.Artifacts))
	profileArtifacts := 0
	traceArtifacts := 0
	reportArtifacts := 0
	for i, artifact := range m.Artifacts {
		if err := artifact.validate(); err != nil {
			return fmt.Errorf("artifact %d: %w", i, err)
		}
		if _, exists := artifacts[artifact.Path]; exists {
			return fmt.Errorf("artifact %d: duplicate path %q", i, artifact.Path)
		}
		artifacts[artifact.Path] = struct{}{}
		if artifact.Role == "profile" {
			profileArtifacts++
			if artifact.SHA256 != m.Profile.SHA256 {
				return fmt.Errorf("artifact %d: profile digest does not match declared profile digest", i)
			}
			if artifact.Bytes > deviceprofile.MaxDocumentBytes {
				return fmt.Errorf("artifact %d: profile exceeds maximum size of %d bytes", i, deviceprofile.MaxDocumentBytes)
			}
		}
		if artifact.Role == "trace" {
			traceArtifacts++
		}
		if artifact.Role == "report" {
			reportArtifacts++
		}
	}
	if profileArtifacts != 1 {
		return errors.New("artifacts must contain exactly one profile document")
	}
	if traceArtifacts != 1 {
		return errors.New("artifacts must contain exactly one trace document")
	}
	if reportArtifacts != 1 {
		return errors.New("artifacts must contain exactly one evidence report")
	}
	cases := make(map[string]struct{}, len(m.Cases))
	for i, testCase := range m.Cases {
		if !requiredText(testCase.ID) || !requiredText(testCase.Operation) {
			return fmt.Errorf("case %d: id and operation are required", i)
		}
		if !optionalText(testCase.Detail) {
			return fmt.Errorf("case %d: detail exceeds %d characters", i, maxTextCharacters)
		}
		if testCase.Operation != "query" && testCase.Operation != "observe" {
			return fmt.Errorf("case %d: operation must be query or observe", i)
		}
		switch testCase.Outcome {
		case "passed", "failed", "skipped":
		default:
			return fmt.Errorf("case %d: unsupported outcome %q", i, testCase.Outcome)
		}
		if _, exists := cases[testCase.ID]; exists {
			return fmt.Errorf("case %d: duplicate id %q", i, testCase.ID)
		}
		cases[testCase.ID] = struct{}{}
		if testCase.Outcome != "skipped" && len(testCase.Evidence) == 0 {
			return fmt.Errorf("case %d: non-skipped case requires evidence", i)
		}
		if len(testCase.Evidence) > maxItems {
			return fmt.Errorf("case %d: too many evidence references", i)
		}
		seenEvidence := make(map[string]struct{}, len(testCase.Evidence))
		for _, path := range testCase.Evidence {
			if _, ok := artifacts[path]; !ok {
				return fmt.Errorf("case %d: evidence %q is not a declared artifact", i, path)
			}
			if _, duplicate := seenEvidence[path]; duplicate {
				return fmt.Errorf("case %d: duplicate evidence %q", i, path)
			}
			seenEvidence[path] = struct{}{}
		}
	}
	if len(m.Redactions) > maxItems {
		return fmt.Errorf("redactions may not exceed %d items", maxItems)
	}
	for i, redaction := range m.Redactions {
		if !requiredText(redaction) {
			return fmt.Errorf("redaction %d must not be empty", i)
		}
	}
	return nil
}

func (a Artifact) validate() error {
	if !requiredText(a.Path) || !safeRelativePath(a.Path) {
		return fmt.Errorf("path %q must be a clean relative slash-separated path", a.Path)
	}
	if a.Role != "trace" && a.Role != "profile" && a.Role != "report" {
		return fmt.Errorf("unsupported role %q", a.Role)
	}
	wantMediaType := map[string]string{
		"profile": ProfileMediaType,
		"trace":   TraceMediaType,
		"report":  ReportMediaType,
	}[a.Role]
	if a.MediaType != wantMediaType {
		return fmt.Errorf("role %q requires media_type %q", a.Role, wantMediaType)
	}
	if !requiredText(a.MediaType) || !sha256Pattern.MatchString(a.SHA256) {
		return errors.New("media_type and lowercase SHA-256 are required")
	}
	if a.Bytes < 0 || a.Bytes > maxArtifactBytes {
		return fmt.Errorf("bytes must be between 0 and %d", maxArtifactBytes)
	}
	return nil
}

func requiredText(value string) bool {
	return strings.TrimSpace(value) != "" && optionalText(value)

}

func optionalText(value string) bool {
	if utf8.RuneCountInString(value) > maxTextCharacters {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func safeRelativePath(path string) bool {
	return path != "" && !filepath.IsAbs(path) && !strings.Contains(path, `\`) && filepath.ToSlash(filepath.Clean(path)) == path && path != "." && path != ".." && !strings.HasPrefix(path, "../")
}

// VerifyDir checks that every declared artifact is a regular, non-symlink file
// below dir and that its exact size and SHA-256 match the manifest.
func VerifyDir(dir string) (Manifest, error) {
	rootInfo, err := os.Lstat(dir)
	if err != nil {
		return Manifest{}, fmt.Errorf("bundle root: %w", err)
	}
	if !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return Manifest{}, errors.New("bundle root must be a non-symlink directory")
	}
	manifestPath := filepath.Join(dir, ManifestFilename)
	manifestInfo, err := os.Lstat(manifestPath)
	if err != nil {
		return Manifest{}, fmt.Errorf("load manifest: %w", err)
	}
	if !manifestInfo.Mode().IsRegular() || manifestInfo.Mode()&os.ModeSymlink != 0 {
		return Manifest{}, errors.New("conformance manifest is not a regular non-symlink file")
	}
	manifestFile, err := os.Open(manifestPath)
	if err != nil {
		return Manifest{}, fmt.Errorf("load manifest: %w", err)
	}
	openedManifestInfo, statErr := manifestFile.Stat()
	if statErr != nil || !os.SameFile(manifestInfo, openedManifestInfo) {
		manifestFile.Close()
		return Manifest{}, errors.New("conformance manifest changed while opening")
	}
	manifest, loadErr := Load(manifestFile)
	closeErr := manifestFile.Close()
	if loadErr != nil {
		return Manifest{}, fmt.Errorf("load manifest: %w", loadErr)
	}
	if closeErr != nil {
		return Manifest{}, fmt.Errorf("load manifest: %w", closeErr)
	}
	traces := make(map[string]probe.Evidence)
	traceRecords := make(map[string][]trace.Record)
	reports := make(map[string]probe.Evidence)
	var parsedProfile *deviceprofile.Profile
	for _, artifact := range manifest.Artifacts {
		path := filepath.Join(dir, filepath.FromSlash(artifact.Path))
		if err := rejectSymlinkComponents(dir, artifact.Path); err != nil {
			return Manifest{}, fmt.Errorf("artifact %q: %w", artifact.Path, err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return Manifest{}, fmt.Errorf("artifact %q: %w", artifact.Path, err)
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return Manifest{}, fmt.Errorf("artifact %q is not a regular non-symlink file", artifact.Path)
		}
		if info.Size() != artifact.Bytes {
			return Manifest{}, fmt.Errorf("artifact %q size: got %d, want %d", artifact.Path, info.Size(), artifact.Bytes)
		}
		if info.Size() > maxArtifactBytes {
			return Manifest{}, fmt.Errorf("artifact %q exceeds maximum size of %d bytes", artifact.Path, maxArtifactBytes)
		}
		f, err := os.Open(path)
		if err != nil {
			return Manifest{}, fmt.Errorf("artifact %q: %w", artifact.Path, err)
		}
		openedInfo, statErr := f.Stat()
		if statErr != nil || !os.SameFile(info, openedInfo) {
			f.Close()
			return Manifest{}, fmt.Errorf("artifact %q changed while opening", artifact.Path)
		}
		hash := sha256.New()
		var artifactDocument bytes.Buffer
		writer := io.Writer(hash)
		if artifact.Role == "profile" || artifact.Role == "trace" || artifact.Role == "report" {
			writer = io.MultiWriter(hash, &artifactDocument)
		}
		readBytes, copyErr := io.Copy(writer, io.LimitReader(f, maxArtifactBytes+1))
		closeErr := f.Close()
		if copyErr != nil {
			return Manifest{}, fmt.Errorf("artifact %q: %w", artifact.Path, copyErr)
		}
		if closeErr != nil {
			return Manifest{}, fmt.Errorf("artifact %q: %w", artifact.Path, closeErr)
		}
		if readBytes != artifact.Bytes {
			return Manifest{}, fmt.Errorf("artifact %q changed size while reading", artifact.Path)
		}
		actual := hex.EncodeToString(hash.Sum(nil))
		if actual != artifact.SHA256 {
			return Manifest{}, fmt.Errorf("artifact %q SHA-256 mismatch", artifact.Path)
		}
		if artifact.Role == "profile" {
			parsed, err := deviceprofile.Decode(bytes.NewReader(artifactDocument.Bytes()))
			if err != nil {
				return Manifest{}, fmt.Errorf("artifact %q profile: %w", artifact.Path, err)
			}
			if parsed.ID != manifest.Profile.ID {
				return Manifest{}, fmt.Errorf("artifact %q profile id %q does not match manifest id %q", artifact.Path, parsed.ID, manifest.Profile.ID)
			}
			parsedProfile = parsed
		}
		if artifact.Role == "trace" {
			records, err := trace.DecodeNDJSON(bytes.NewReader(artifactDocument.Bytes()))
			if err != nil {
				return Manifest{}, fmt.Errorf("artifact %q trace: %w", artifact.Path, err)
			}
			traceRecords[artifact.Path] = records
		}
		if artifact.Role == "report" {
			evidence, err := decodeEvidenceReport(artifactDocument.Bytes())
			if err != nil {
				return Manifest{}, fmt.Errorf("artifact %q evidence report: %w", artifact.Path, err)
			}
			reports[artifact.Path] = evidence
		}
	}
	if parsedProfile == nil {
		return Manifest{}, errors.New("profile artifact was not parsed")
	}
	if manifest.Device.Manufacturer != parsedProfile.Manufacturer || manifest.Device.Model != parsedProfile.Model {
		return Manifest{}, fmt.Errorf("manifest device %q / %q does not match profile %q / %q", manifest.Device.Manufacturer, manifest.Device.Model, parsedProfile.Manufacturer, parsedProfile.Model)
	}
	for path, records := range traceRecords {
		evidence, err := validateProbeTrace(records, parsedProfile, manifest.Device.Transport)
		if err != nil {
			return Manifest{}, fmt.Errorf("artifact %q trace evidence: %w", path, err)
		}
		traces[path] = evidence
	}
	if len(traces) != 1 || len(reports) != 1 {
		return Manifest{}, errors.New("bundle must contain exactly one parsed trace and evidence report")
	}
	var tracePath string
	var traceEvidence probe.Evidence
	for path, evidence := range traces {
		tracePath, traceEvidence = path, evidence
	}
	var reportPath string
	var reportEvidence probe.Evidence
	for path, evidence := range reports {
		reportPath, reportEvidence = path, evidence
	}
	if !reflect.DeepEqual(traceEvidence, reportEvidence) {
		return Manifest{}, errors.New("evidence report does not match terminal trace evidence")
	}
	if err := validateCaseClaims(manifest.Cases, tracePath, reportPath, traceEvidence); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func decodeEvidenceReport(document []byte) (probe.Evidence, error) {
	if err := strictjson.Validate(document); err != nil {
		return probe.Evidence{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	var evidence probe.Evidence
	if err := decoder.Decode(&evidence); err != nil {
		return probe.Evidence{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return probe.Evidence{}, errors.New("evidence report contains more than one JSON value")
		}
		return probe.Evidence{}, err
	}
	return evidence, nil
}

func validateProbeTrace(records []trace.Record, deviceProfile *deviceprofile.Profile, transportKind string) (probe.Evidence, error) {
	if len(records) < 2 || records[0].Semantic == nil || records[0].Semantic.Kind != "probe.started" {
		return probe.Evidence{}, errors.New("trace must begin with probe.started")
	}
	var started struct {
		Endpoints []string `json:"endpoints"`
		Queries   []string `json:"queries"`
	}
	startedDecoder := json.NewDecoder(bytes.NewReader(records[0].Semantic.Data))
	startedDecoder.DisallowUnknownFields()
	if err := startedDecoder.Decode(&started); err != nil {
		return probe.Evidence{}, fmt.Errorf("decode probe.started: %w", err)
	}
	var startedExtra any
	if err := startedDecoder.Decode(&startedExtra); !errors.Is(err, io.EOF) {
		if err == nil {
			return probe.Evidence{}, errors.New("probe.started contains more than one JSON value")
		}
		return probe.Evidence{}, err
	}
	if len(started.Endpoints) == 0 || len(started.Endpoints) > probe.MaxEndpoints || len(started.Queries) > 1 {
		return probe.Evidence{}, errors.New("trace must declare endpoints and at most one registered query")
	}
	for _, endpoint := range started.Endpoints {
		if !requiredText(endpoint) {
			return probe.Evidence{}, errors.New("probe.started endpoint is invalid")
		}
	}
	last := records[len(records)-1]
	if last.Semantic == nil || last.Semantic.Kind != "probe.evidence" {
		return probe.Evidence{}, errors.New("trace must end with probe.evidence")
	}
	decoder := json.NewDecoder(bytes.NewReader(last.Semantic.Data))
	decoder.DisallowUnknownFields()
	var evidence probe.Evidence
	if err := decoder.Decode(&evidence); err != nil {
		return probe.Evidence{}, fmt.Errorf("decode probe.evidence: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return probe.Evidence{}, errors.New("probe.evidence contains more than one JSON value")
		}
		return probe.Evidence{}, err
	}
	if !validProbeOutcome(evidence.Outcome) || evidence.ObservedFrames < 0 || evidence.DroppedFrames < 0 || evidence.DroppedFrames > evidence.ObservedFrames {
		return probe.Evidence{}, errors.New("probe evidence outcome or frame counts are invalid")
	}
	if evidence.Outcome == "complete" && evidence.DroppedFrames != 0 {
		return probe.Evidence{}, errors.New("complete probe evidence cannot contain dropped frames")
	}
	inbound := make(map[uint64]trace.Record)
	outbound := make([]trace.Record, 0, 1)
	for _, record := range records {
		if record.Raw != nil {
			if record.Raw.Transport != transportKind {
				return probe.Evidence{}, fmt.Errorf("raw frame transport %q does not match manifest transport %q", record.Raw.Transport, transportKind)
			}
			switch record.Raw.Direction {
			case trace.HostToDevice:
				outbound = append(outbound, record)
			case trace.DeviceToHost:
				inbound[record.Sequence] = record
			}
		}
	}
	if len(inbound)+evidence.DroppedFrames != evidence.ObservedFrames {
		return probe.Evidence{}, errors.New("probe evidence frame counts do not match trace frames")
	}
	if len(evidence.Queries) > probe.MaxQueries {
		return probe.Evidence{}, errors.New("probe evidence contains too many queries")
	}
	seen := make(map[string]struct{}, len(evidence.Queries))
	for index, query := range evidence.Queries {
		if !requiredText(query.ID) {
			return probe.Evidence{}, fmt.Errorf("probe query %d id is invalid", index)
		}
		if _, duplicate := seen[query.ID]; duplicate {
			return probe.Evidence{}, fmt.Errorf("probe query %d id %q is duplicated", index, query.ID)
		}
		seen[query.ID] = struct{}{}
		if !query.Matched {
			if query.ResponseSequence != 0 {
				return probe.Evidence{}, fmt.Errorf("unmatched probe query %q declares a response", query.ID)
			}
		}
	}
	if len(started.Queries) != len(evidence.Queries) {
		return probe.Evidence{}, errors.New("probe.started queries do not match terminal evidence")
	}
	if len(started.Queries) == 0 {
		if len(outbound) != 0 {
			return probe.Evidence{}, errors.New("passive observation trace contains an outbound frame")
		}
		return evidence, nil
	}
	queryID := started.Queries[0]
	if evidence.Queries[0].ID != queryID {
		return probe.Evidence{}, errors.New("probe.started query id does not match terminal evidence")
	}
	const verifierEndpoint transport.Endpoint = "conformance:registered-query"
	registered, err := catalog.RegisteredReadForProfile(deviceProfile, queryID, verifierEndpoint)
	if err != nil {
		return probe.Evidence{}, err
	}
	queryEvidence := evidence.Queries[0]
	if len(queryEvidence.Steps) == 0 {
		return probe.Evidence{}, fmt.Errorf("registered query %q requires structured causal step evidence", queryID)
	}
	if err := validateStructuredRead(records, started.Endpoints, outbound, inbound, evidence.Outcome, queryEvidence, registered, verifierEndpoint); err != nil {
		return probe.Evidence{}, err
	}
	return evidence, nil
}

func validateStructuredRead(records []trace.Record, startedEndpoints []string, outbound []trace.Record, inbound map[uint64]trace.Record, outcome string, evidence probe.QueryEvidence, registered catalog.Read, verifierEndpoint transport.Endpoint) error {
	steps := registered.Steps()
	if len(steps) == 0 || len(evidence.Steps) != len(steps) {
		return fmt.Errorf("registered query %q step evidence does not match its fixed recipe", evidence.ID)
	}
	if len(startedEndpoints) != 1 {
		return fmt.Errorf("registered query %q must declare exactly one endpoint", evidence.ID)
	}
	endpointAlias := startedEndpoints[0]
	if endpointAlias == "" {
		return fmt.Errorf("registered query %q endpoint alias is empty", evidence.ID)
	}
	for _, record := range inbound {
		if record.Metadata["endpoint"] != endpointAlias {
			return fmt.Errorf("registered query %q inbound endpoint does not match its request", evidence.ID)
		}
		if _, err := parseTransportSequence(record); err != nil {
			return err
		}
	}
	requested := 0
	allComplete := true
	previousRequest := uint64(0)
	rejectedObserved := false
	for index, stepEvidence := range evidence.Steps {
		step := steps[index]
		if stepEvidence.ID != step.ID() {
			return fmt.Errorf("registered query %q step %d id %q does not match fixed step %q", evidence.ID, index, stepEvidence.ID, step.ID())
		}
		if stepEvidence.RequestSequence != 0 && index > 0 && !evidence.Steps[index-1].Complete {
			return fmt.Errorf("registered query %q issued step %q after an incomplete predecessor", evidence.ID, step.ID())
		}
		if stepEvidence.RequestSequence == 0 {
			allComplete = false
			if stepEvidence.PriorInboundSequence != 0 || len(stepEvidence.AcceptedResponseSequences) != 0 ||
				stepEvidence.RejectedResponseSequence != 0 || stepEvidence.ResponseWindowEndSequence != 0 || stepEvidence.Complete {
				return fmt.Errorf("unissued registered query %q step %q declares evidence", evidence.ID, step.ID())
			}
			continue
		}
		if rejectedObserved {
			return fmt.Errorf("registered query %q issued step %q after a rejected response", evidence.ID, step.ID())
		}
		if requested != index {
			return fmt.Errorf("registered query %q issued a step after an unissued predecessor", evidence.ID)
		}
		requested++
		if stepEvidence.RequestSequence <= previousRequest {
			return fmt.Errorf("registered query %q step request sequences are not increasing", evidence.ID)
		}
		previousRequest = stepEvidence.RequestSequence
		if requested > len(outbound) {
			return fmt.Errorf("registered query %q step %q has no outbound trace frame", evidence.ID, step.ID())
		}
		requestRecord := outbound[requested-1]
		if requestRecord.Sequence != stepEvidence.RequestSequence || !bytes.Equal(requestRecord.Raw.Data, step.Bytes()) {
			return fmt.Errorf("registered query %q step %q outbound frame does not match fixed recipe", evidence.ID, step.ID())
		}
		if requestRecord.Metadata["endpoint"] != endpointAlias ||
			requestRecord.Metadata["queryID"] != evidence.ID ||
			requestRecord.Metadata["stepID"] != step.ID() ||
			requestRecord.Metadata["stepIndex"] != strconv.Itoa(index) ||
			requestRecord.Metadata["priorInboundSequence"] != strconv.FormatUint(stepEvidence.PriorInboundSequence, 10) {
			return fmt.Errorf("registered query %q step %q outbound metadata is not causally bound", evidence.ID, step.ID())
		}
		var maxRecordedBefore uint64
		for _, record := range records {
			if record.Sequence >= requestRecord.Sequence {
				break
			}
			if record.Raw == nil || record.Raw.Direction != trace.DeviceToHost || record.Metadata["endpoint"] != endpointAlias {
				continue
			}
			sequence, err := parseTransportSequence(record)
			if err != nil {
				return err
			}
			if sequence > maxRecordedBefore {
				maxRecordedBefore = sequence
			}
		}
		if stepEvidence.PriorInboundSequence < maxRecordedBefore {
			return fmt.Errorf("registered query %q step %q receipt predates recorded inbound sequence %d", evidence.ID, step.ID(), maxRecordedBefore)
		}
		if stepEvidence.Complete {
			if stepEvidence.ResponseWindowEndSequence != 0 {
				return fmt.Errorf("registered query %q completed step %q declares a failure response window", evidence.ID, step.ID())
			}
		} else if err := validateStepWindowEnd(records, evidence.ID, step.ID(), index, outcome, requestRecord.Sequence, stepEvidence.ResponseWindowEndSequence); err != nil {
			return err
		}
		collector, err := step.NewResponseCollector()
		if err != nil {
			return fmt.Errorf("registered query %q step %q collector: %w", evidence.ID, step.ID(), err)
		}
		acceptedIndex := 0
		computedComplete := false
		computedRejected := uint64(0)
		for _, record := range records {
			if stepEvidence.ResponseWindowEndSequence != 0 && record.Sequence >= stepEvidence.ResponseWindowEndSequence {
				break
			}
			if record.Sequence <= requestRecord.Sequence || record.Raw == nil {
				continue
			}
			if record.Raw.Direction == trace.HostToDevice {
				break
			}
			if record.Raw.Direction != trace.DeviceToHost {
				continue
			}
			if record.Metadata["endpoint"] != endpointAlias {
				return fmt.Errorf("registered query %q response endpoint does not match its request", evidence.ID)
			}
			transportSequence, err := parseTransportSequence(record)
			if err != nil {
				return err
			}
			if transportSequence <= stepEvidence.PriorInboundSequence {
				continue
			}
			accepted, complete, err := collector.Consume(transport.Frame{Endpoint: verifierEndpoint, Data: record.Raw.Data, Sequence: transportSequence})
			if err != nil {
				if outcome != probe.ErrResponse || stepEvidence.RejectedResponseSequence != record.Sequence {
					return fmt.Errorf("registered query %q step %q response rejected without matching failure evidence: %w", evidence.ID, step.ID(), err)
				}
				computedRejected = record.Sequence
				break
			}
			if complete && !accepted {
				return fmt.Errorf("registered query %q step %q collector completed without an accepted frame", evidence.ID, step.ID())
			}
			if accepted {
				if acceptedIndex >= len(stepEvidence.AcceptedResponseSequences) || stepEvidence.AcceptedResponseSequences[acceptedIndex] != record.Sequence {
					return fmt.Errorf("registered query %q step %q accepted-frame evidence differs from collector replay", evidence.ID, step.ID())
				}
				acceptedIndex++
			}
			if complete {
				computedComplete = true
				break
			}
		}
		if acceptedIndex != len(stepEvidence.AcceptedResponseSequences) || computedComplete != stepEvidence.Complete ||
			computedRejected != stepEvidence.RejectedResponseSequence {
			return fmt.Errorf("registered query %q step %q completion evidence differs from collector replay", evidence.ID, step.ID())
		}
		if computedRejected != 0 {
			rejectedObserved = true
			allComplete = false
		}
		if !stepEvidence.Complete {
			allComplete = false
		}
	}
	if requested != len(outbound) {
		return fmt.Errorf("registered query %q trace contains an unbound outbound frame", evidence.ID)
	}
	if evidence.Matched != allComplete {
		return fmt.Errorf("registered query %q matched flag does not equal compound completion", evidence.ID)
	}
	if outcome == "complete" && !evidence.Matched {
		return fmt.Errorf("completed registered query %q has incomplete steps", evidence.ID)
	}
	if (outcome == probe.ErrResponse) != rejectedObserved {
		return fmt.Errorf("registered query %q response outcome does not match rejected-frame evidence", evidence.ID)
	}
	if evidence.Matched {
		lastAccepted := evidence.Steps[len(evidence.Steps)-1].AcceptedResponseSequences
		if len(lastAccepted) == 0 || evidence.ResponseSequence != lastAccepted[len(lastAccepted)-1] {
			return fmt.Errorf("registered query %q terminal response does not match its final step", evidence.ID)
		}
	}
	for _, stepEvidence := range evidence.Steps {
		for _, sequence := range stepEvidence.AcceptedResponseSequences {
			if _, exists := inbound[sequence]; !exists {
				return fmt.Errorf("registered query %q references missing inbound sequence %d", evidence.ID, sequence)
			}
		}
		if stepEvidence.RejectedResponseSequence != 0 {
			if _, exists := inbound[stepEvidence.RejectedResponseSequence]; !exists {
				return fmt.Errorf("registered query %q references missing rejected inbound sequence %d", evidence.ID, stepEvidence.RejectedResponseSequence)
			}
		}
	}
	return nil
}

func validateStepWindowEnd(records []trace.Record, queryID, stepID string, stepIndex int, outcome string, requestSequence, boundarySequence uint64) error {
	if boundarySequence <= requestSequence {
		return fmt.Errorf("registered query %q incomplete step %q has no valid response-window boundary", queryID, stepID)
	}
	var boundary *trace.Record
	for index := range records {
		if records[index].Sequence == boundarySequence {
			boundary = &records[index]
			break
		}
	}
	if boundary == nil || boundary.Semantic == nil || boundary.Raw != nil ||
		boundary.Semantic.Kind != "probe.query-step-ended" {
		return fmt.Errorf("registered query %q incomplete step %q response-window boundary is missing", queryID, stepID)
	}
	decoder := json.NewDecoder(bytes.NewReader(boundary.Semantic.Data))
	decoder.DisallowUnknownFields()
	var value stepWindowEnd
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("registered query %q step %q response-window boundary: %w", queryID, stepID, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("registered query %q step %q response-window boundary has trailing data", queryID, stepID)
	}
	if value.QueryID != queryID || value.StepID != stepID || value.StepIndex != stepIndex || value.Outcome != outcome {
		return fmt.Errorf("registered query %q step %q response-window boundary does not match terminal evidence", queryID, stepID)
	}
	return nil
}

func parseTransportSequence(record trace.Record) (uint64, error) {
	value, exists := record.Metadata["transportSequence"]
	if !exists || value == "" {
		return 0, fmt.Errorf("inbound trace record %d is missing transport sequence metadata", record.Sequence)
	}
	sequence, err := strconv.ParseUint(value, 10, 64)
	if err != nil || sequence == 0 {
		return 0, fmt.Errorf("inbound trace record %d has invalid transport sequence metadata", record.Sequence)
	}
	return sequence, nil
}

func validProbeOutcome(outcome string) bool {
	switch outcome {
	case "complete", "cancelled", "failed",
		probe.ErrInvalidRequest, probe.ErrUnknownEndpoint, probe.ErrUnknownQuery,
		probe.ErrQueueOverflow, probe.ErrFrameTooLarge, probe.ErrWrongEndpoint,
		probe.ErrFrameLimit, probe.ErrTimeout, probe.ErrListen, probe.ErrQuery,
		probe.ErrResponse, probe.ErrClose, probe.ErrBusy:
		return true
	default:
		return false
	}
}

func validateCaseClaims(cases []Case, tracePath, reportPath string, evidence probe.Evidence) error {
	for index, testCase := range cases {
		if testCase.Outcome == "skipped" {
			continue
		}
		referencesTrace, referencesReport := false, false
		for _, path := range testCase.Evidence {
			referencesTrace = referencesTrace || path == tracePath
			referencesReport = referencesReport || path == reportPath
		}
		if !referencesTrace || !referencesReport {
			return fmt.Errorf("case %d %q must reference the bound trace and evidence report", index, testCase.ID)
		}
		supported := false
		sessionPassed := evidence.Outcome == "complete" && evidence.DroppedFrames == 0
		switch testCase.Operation {
		case "query":
			for _, query := range evidence.Queries {
				passed := query.Matched && sessionPassed
				if query.ID == testCase.ID && ((testCase.Outcome == "passed" && passed) || (testCase.Outcome == "failed" && !passed)) {
					supported = true
				}
			}
		case "observe":
			if testCase.ID == "passive-observation" && len(evidence.Queries) == 0 && ((testCase.Outcome == "passed" && sessionPassed) || (testCase.Outcome == "failed" && !sessionPassed)) {
				supported = true
			}
		}
		if !supported {
			return fmt.Errorf("case %d %q claim is not supported by its declared trace evidence", index, testCase.ID)
		}
	}
	return nil
}

func rejectSymlinkComponents(dir, relative string) error {
	current := dir
	parts := strings.Split(relative, "/")
	for _, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("path contains a symlink")
		}
	}
	return nil
}
