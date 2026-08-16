// Package capture writes self-contained, read-only conformance bundles.
// It does not open hardware and cannot issue a MIDI request.
package capture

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

	"github.com/misofm/dave/conformance"
	"github.com/misofm/dave/probe"
	"github.com/misofm/dave/profile"
	"github.com/misofm/dave/trace"
)

const (
	ProfileFilename  = "device-profile.json"
	TraceFilename    = "probe.ndjson"
	EvidenceFilename = "evidence.json"
)

// Input contains an already completed probe and the contributor declarations
// needed to make its evidence reviewable. ProfileDocument is copied into the
// bundle so its declared digest can be independently verified.
type Input struct {
	ProfileDocument []byte
	ProfileID       string
	Device          conformance.Device
	DaveVersion     string
	Provenance      conformance.Provenance
	Records         []trace.Record
	Evidence        probe.Evidence
	Redactions      []string
}

// WriteBundle creates directory with private permissions and refuses to use an
// existing path. Artifacts are written before the manifest, so the presence of
// dave-conformance.json means every intended file was durably closed. On an
// error it removes only files inside the directory it created for this call.
func WriteBundle(directory string, input Input) (manifest conformance.Manifest, err error) {
	if directory == "" || filepath.Clean(directory) == "." {
		return manifest, errors.New("explicit output directory is required")
	}
	parsed, err := profile.Decode(bytes.NewReader(input.ProfileDocument))
	if err != nil {
		return manifest, fmt.Errorf("profile document: %w", err)
	}
	if input.ProfileID == "" || input.ProfileID != parsed.ID {
		return manifest, fmt.Errorf("profile id %q does not match document id %q", input.ProfileID, parsed.ID)
	}
	if input.Device.Manufacturer != parsed.Manufacturer || input.Device.Model != parsed.Model {
		return manifest, fmt.Errorf("device %q / %q does not match profile %q / %q", input.Device.Manufacturer, input.Device.Model, parsed.Manufacturer, parsed.Model)
	}
	if err := trace.Validate(input.Records); err != nil {
		return manifest, fmt.Errorf("trace: %w", err)
	}
	if len(input.Records) == 0 || input.Records[len(input.Records)-1].Semantic == nil || input.Records[len(input.Records)-1].Semantic.Kind != "probe.evidence" {
		return manifest, errors.New("trace must end with probe.evidence")
	}
	var recordedEvidence probe.Evidence
	decoder := json.NewDecoder(bytes.NewReader(input.Records[len(input.Records)-1].Semantic.Data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&recordedEvidence); err != nil {
		return manifest, fmt.Errorf("decode trace probe.evidence: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return manifest, errors.New("trace probe.evidence contains more than one JSON value")
		}
		return manifest, err
	}
	if !reflect.DeepEqual(recordedEvidence, input.Evidence) {
		return manifest, errors.New("evidence report does not match terminal trace evidence")
	}

	var traceDocument bytes.Buffer
	if err := trace.EncodeNDJSON(&traceDocument, input.Records); err != nil {
		return manifest, fmt.Errorf("encode trace: %w", err)
	}
	evidenceDocument, err := json.MarshalIndent(input.Evidence, "", "  ")
	if err != nil {
		return manifest, fmt.Errorf("encode evidence: %w", err)
	}
	evidenceDocument = append(evidenceDocument, '\n')

	artifacts := []artifactDocument{
		{path: ProfileFilename, role: "profile", mediaType: conformance.ProfileMediaType, data: append([]byte(nil), input.ProfileDocument...)},
		{path: TraceFilename, role: "trace", mediaType: conformance.TraceMediaType, data: traceDocument.Bytes()},
		{path: EvidenceFilename, role: "report", mediaType: conformance.ReportMediaType, data: evidenceDocument},
	}
	manifest = conformance.Manifest{
		Schema:     conformance.SchemaV0Alpha1,
		Profile:    conformance.Profile{ID: input.ProfileID, SHA256: digest(input.ProfileDocument)},
		Device:     input.Device,
		Run:        conformance.Run{DaveVersion: input.DaveVersion, Mode: "read-only"},
		Provenance: input.Provenance,
		Artifacts:  make([]conformance.Artifact, 0, len(artifacts)),
		Cases:      evidenceCases(input.Evidence),
		Redactions: append([]string(nil), input.Redactions...),
	}
	for _, artifact := range artifacts {
		manifest.Artifacts = append(manifest.Artifacts, conformance.Artifact{
			Path: artifact.path, Role: artifact.role, MediaType: artifact.mediaType,
			SHA256: digest(artifact.data), Bytes: int64(len(artifact.data)),
		})
	}
	if err := manifest.Validate(); err != nil {
		return conformance.Manifest{}, fmt.Errorf("manifest: %w", err)
	}
	manifestDocument, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return conformance.Manifest{}, fmt.Errorf("encode manifest: %w", err)
	}
	manifestDocument = append(manifestDocument, '\n')

	if err := os.Mkdir(directory, 0o700); err != nil {
		return conformance.Manifest{}, fmt.Errorf("create output directory: %w", err)
	}
	written := make([]string, 0, len(artifacts)+1)
	defer func() {
		if err == nil {
			return
		}
		for index := len(written) - 1; index >= 0; index-- {
			_ = os.Remove(written[index])
		}
		_ = os.Remove(directory)
	}()
	for _, artifact := range artifacts {
		path := filepath.Join(directory, artifact.path)
		if err = writeExclusive(path, artifact.data); err != nil {
			return conformance.Manifest{}, fmt.Errorf("write artifact %q: %w", artifact.path, err)
		}
		written = append(written, path)
	}
	manifestPath := filepath.Join(directory, conformance.ManifestFilename)
	if err = writeExclusive(manifestPath, manifestDocument); err != nil {
		return conformance.Manifest{}, fmt.Errorf("write manifest: %w", err)
	}
	written = append(written, manifestPath)
	verified, verifyErr := conformance.VerifyDir(directory)
	if verifyErr != nil {
		err = fmt.Errorf("verify written bundle: %w", verifyErr)
		return conformance.Manifest{}, err
	}
	return verified, nil
}

type artifactDocument struct {
	path      string
	role      string
	mediaType string
	data      []byte
}

func evidenceCases(evidence probe.Evidence) []conformance.Case {
	paths := []string{TraceFilename, EvidenceFilename}
	if len(evidence.Queries) == 0 {
		outcome := "failed"
		if evidence.Outcome == "complete" && evidence.DroppedFrames == 0 {
			outcome = "passed"
		}
		return []conformance.Case{{ID: "passive-observation", Operation: "observe", Outcome: outcome, Evidence: paths}}
	}
	cases := make([]conformance.Case, 0, len(evidence.Queries))
	for _, query := range evidence.Queries {
		outcome := "failed"
		if query.Matched && evidence.Outcome == "complete" && evidence.DroppedFrames == 0 {
			outcome = "passed"
		}
		cases = append(cases, conformance.Case{ID: query.ID, Operation: "query", Outcome: outcome, Evidence: append([]string(nil), paths...)})
	}
	return cases
}

func digest(document []byte) string {
	sum := sha256.Sum256(document)
	return hex.EncodeToString(sum[:])
}

func writeExclusive(path string, document []byte) (err error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	if _, err = file.Write(document); err != nil {
		return err
	}
	return file.Sync()
}
