// Package problem writes RFC 9457 problem details.
package problem

import (
	"encoding/json"
	"net/http"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

// ContentType is the media type of every error response.
const ContentType = "application/problem+json"

// Problem types. Plain HTTP errors use Blank, whose title is the status text.
const (
	Blank      = "about:blank"
	Validation = "urn:problem:calculator:validation"
	Expression = "urn:problem:calculator:expression"
)

// Problem is the common part of every problem response. The API contract
// maps its problem schemas to the types here, so a body written by
// middleware before routing and one returned by an operation have the same
// members in the same order.
type Problem struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Detail    string `json:"detail,omitempty"`
	Instance  string `json:"instance,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// FieldError names one request field outside the contract.
type FieldError struct {
	Field  string `json:"field"`
	Detail string `json:"detail"`
}

// ValidationProblem is a Validation problem: status 400 with the fields
// that are wrong.
type ValidationProblem struct {
	Problem
	Errors []FieldError `json:"errors"`
}

// ExpressionProblem is an Expression problem: status 422 with the kind of
// fault and where it is, in Unicode code points.
type ExpressionProblem struct {
	Problem
	Kind     string `json:"kind"`
	Position int32  `json:"position"`
	Length   int32  `json:"length"`
}

// New returns an about:blank problem for status, with the request path as
// instance and the request id from the request's context.
func New(req *http.Request, status int, detail string) Problem {
	return Problem{
		Type:      Blank,
		Title:     http.StatusText(status),
		Status:    status,
		Detail:    detail,
		Instance:  req.URL.Path,
		RequestID: logging.RequestID(req.Context()),
	}
}

// Write writes an about:blank problem for status.
func Write(res http.ResponseWriter, req *http.Request, status int, detail string) {
	WriteJSON(res, status, New(req, status, detail))
}

// WriteJSON writes val, which must be a problem body, with the problem media
// type. Encoding a problem cannot fail for the types this service uses.
func WriteJSON(res http.ResponseWriter, status int, val any) {
	res.Header().Set("Content-Type", ContentType)
	res.Header().Set("X-Content-Type-Options", "nosniff")
	res.WriteHeader(status)
	_ = json.NewEncoder(res).Encode(val)
}
