// Package session defines versioned, transport-neutral envelopes around the
// canonical runtime request and plan results.
package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/misofm/dave/internal/strictjson"
	"github.com/misofm/dave/runtime"
)

const SchemaV0Alpha1 = "urn:dave:session:v0alpha1"

const (
	RequestType  = "request"
	ResponseType = "response"
	EventType    = "event"
	maxBytes     = 1 << 20
)

// Request is the versioned wire envelope for a canonical runtime.Request.
// The embedded request stays transport-neutral; the envelope identifies the
// contract used to serialize it.
type Request struct {
	Schema  string          `json:"schema"`
	Type    string          `json:"type"`
	Request runtime.Request `json:"request"`
}

func NewRequest(request runtime.Request) Request {
	return Request{Schema: SchemaV0Alpha1, Type: RequestType, Request: request}
}

func DecodeRequest(r io.Reader) (Request, error) {
	var request Request
	if err := decode(r, &request); err != nil {
		return Request{}, err
	}
	if err := request.Validate(); err != nil {
		return Request{}, err
	}
	return request, nil
}

func (r Request) Validate() error {
	if r.Schema != SchemaV0Alpha1 {
		return fmt.Errorf("request schema must be %q", SchemaV0Alpha1)
	}
	if r.Type != RequestType {
		return fmt.Errorf("request type must be %q", RequestType)
	}
	if r.Request.Device == "" || r.Request.Target == "" || r.Request.Operation == "" {
		return errors.New("request device, target, and operation are required")
	}
	if len(r.Request.Payload) > 0 && !json.Valid(r.Request.Payload) {
		return errors.New("request payload must be valid JSON")
	}
	return nil
}

type Response struct {
	Schema       string          `json:"schema"`
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	Device       string          `json:"device"`
	Phase        string          `json:"phase"`
	Verification Verification    `json:"verification"`
	Result       json.RawMessage `json:"result,omitempty"`
	Error        *Error          `json:"error,omitempty"`
}

func DecodeResponse(r io.Reader) (Response, error) {
	var response Response
	if err := decode(r, &response); err != nil {
		return Response{}, err
	}
	if err := response.Validate(); err != nil {
		return Response{}, err
	}
	return response, nil
}

func (r Response) Validate() error {
	if r.Schema != SchemaV0Alpha1 {
		return fmt.Errorf("response schema must be %q", SchemaV0Alpha1)
	}
	if r.Type != ResponseType {
		return fmt.Errorf("response type must be %q", ResponseType)
	}
	if r.ID == "" || r.Device == "" || r.Phase == "" {
		return errors.New("response id, device, and phase are required")
	}
	if err := r.Verification.Validate(); err != nil {
		return fmt.Errorf("response verification: %w", err)
	}
	if len(r.Result) > 0 && !json.Valid(r.Result) {
		return errors.New("response result must be valid JSON")
	}
	if (len(r.Result) > 0) == (r.Error != nil) {
		return errors.New("response must contain exactly one of result or error")
	}
	if r.Error != nil {
		if err := r.Error.Validate(); err != nil {
			return fmt.Errorf("response error: %w", err)
		}
	}
	return nil
}

type Verification struct {
	Method     string `json:"method"`
	Confidence string `json:"confidence"`
	Detail     string `json:"detail,omitempty"`
}

func (v Verification) Validate() error {
	if v.Method == "" || v.Confidence == "" {
		return errors.New("verification method and confidence are required")
	}
	return nil
}

type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func (e Error) Validate() error {
	if e.Code == "" || e.Message == "" {
		return errors.New("error code and message are required")
	}
	return nil
}

type Event struct {
	Schema string          `json:"schema"`
	Type   string          `json:"type"`
	Seq    uint64          `json:"seq"`
	Device string          `json:"device"`
	Kind   string          `json:"kind"`
	Data   json.RawMessage `json:"data,omitempty"`
	Raw    []byte          `json:"raw,omitempty"`
}

func (e Event) Validate() error {
	if e.Schema != SchemaV0Alpha1 {
		return fmt.Errorf("event schema must be %q", SchemaV0Alpha1)
	}
	if e.Type != EventType {
		return fmt.Errorf("event type must be %q", EventType)
	}
	if e.Device == "" || e.Kind == "" {
		return errors.New("event device and kind are required")
	}
	if len(e.Data) > 0 && !json.Valid(e.Data) {
		return errors.New("event data must be valid JSON")
	}
	return nil
}

func decode(r io.Reader, destination any) error {
	document, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return err
	}
	if len(document) > maxBytes {
		return fmt.Errorf("session envelope exceeds maximum size of %d bytes", maxBytes)
	}
	if err := strictjson.Validate(document); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("session envelope contains more than one JSON value")
		}
		return err
	}
	return nil
}
