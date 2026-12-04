package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

var (
	errMissingExpression = errors.New("the expression member is missing")
	errTrailingData      = errors.New("data follows the JSON object")
)

// bodyChecks are the operations with a request body, by path.
var bodyChecks = map[string]func([]byte) error{
	"/v1/calculations":   checkCalculationRequest,
	"/v1/game/presses":   checkGameRequest[PressRequest]("count"),
	"/v1/game/purchases": checkGameRequest[PurchaseRequest]("kind", "id"),
}

// StrictBody holds the body of the operations that have one
// (createCalculation and the game's presses and purchases) to the contract
// where the generated decoder is lenient: the media type must be
// application/json, the object may hold only the members the contract
// lists, nothing may follow it, and the required members must be present.
// The generated decoder then reads the same bytes again. A POST without a
// body in the contract, such as /v1/game/refactor, passes unchecked.
func StrictBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		check, ok := bodyChecks[r.URL.Path]
		if r.Method != http.MethodPost || !ok {
			next.ServeHTTP(w, r)
			return
		}
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			problem.Write(w, r, http.StatusUnsupportedMediaType, "the request body must be application/json")
			return
		}
		body, err := io.ReadAll(r.Body)
		if err == nil {
			err = check(body)
		}
		if err != nil {
			RequestError(w, r, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

func checkCalculationRequest(body []byte) error {
	// The generated Expression is a plain string, so a missing member and
	// "" look the same there. The pointer here shadows it: Go's JSON
	// decoder fills the shallower of two fields with the same name.
	var req struct {
		CalculationRequest
		Expression *string `json:"expression"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errTrailingData
	}
	if req.Expression == nil {
		return errMissingExpression
	}
	return nil
}

// missingMemberError is a required member that is absent or null.
type missingMemberError struct{ name string }

func (e *missingMemberError) Error() string { return "the " + e.name + " member is missing" }

// checkGameRequest decodes the body strictly into T, then checks that each
// required member is present and not null.
func checkGameRequest[T any](required ...string) func([]byte) error {
	return func(body []byte) error {
		var req T
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			return err
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return errTrailingData
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(body, &members); err != nil {
			return err
		}
		for _, name := range required {
			if v, ok := members[name]; !ok || string(v) == "null" {
				return &missingMemberError{name}
			}
		}
		return nil
	}
}
