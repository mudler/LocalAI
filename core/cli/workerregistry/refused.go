package workerregistry

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxRefusalMessage bounds the message of a refusal that a frontend sends.
const maxRefusalMessage = 512

// RegistrationRefused is the answer of a frontend that did not register the
// node: the HTTP status and the message of the frontend.
type RegistrationRefused struct {
	Status  int
	Message string
}

func (e *RegistrationRefused) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("registration failed with status %d", e.Status)
	}
	return fmt.Sprintf("registration failed with status %d: %s", e.Status, e.Message)
}

// Permanent reports whether the frontend would answer the same to the same
// request: a credential that is not valid, a request that is refused or does
// not fit. A frontend that is busy, limits the rate or fails answers otherwise.
func (e *RegistrationRefused) Permanent() bool {
	switch e.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict:
		return true
	}
	return false
}

// newRegistrationRefused reads the message of the frontend from an error
// answer. The frontend answers {"error":{"message":...}} on the node routes;
// other shapes are read when they are there. The message is cut short and kept
// on one line, because it comes from another machine.
func newRegistrationRefused(resp *http.Response) *RegistrationRefused {
	out := &RegistrationRefused{Status: resp.StatusCode}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if err != nil || len(raw) == 0 {
		return out
	}
	var body struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return out
	}
	msg := body.Message
	if len(body.Error) > 0 {
		var nested struct {
			Message string `json:"message"`
		}
		var flat string
		switch {
		case json.Unmarshal(body.Error, &nested) == nil && nested.Message != "":
			msg = nested.Message
		case json.Unmarshal(body.Error, &flat) == nil && flat != "":
			msg = flat
		}
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > maxRefusalMessage {
		msg = msg[:maxRefusalMessage]
	}
	out.Message = msg
	return out
}
