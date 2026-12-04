// Package configapi is the config service's contract, its generated server and client.
package configapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

//go:generate go tool -modfile=../../tools/go.mod oapi-codegen -config oapi-codegen.yaml openapi.yaml

// Register adds the contract's operations to mux, with api's problems and a strict body check.
func Register(mux *http.ServeMux, si StrictServerInterface, logger *slog.Logger) {
	strict := NewStrictHandlerWithOptions(si, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  api.RequestError,
		ResponseErrorHandlerFunc: api.ResponseError(logger),
	})
	HandlerWithOptions(strict, StdHTTPServerOptions{
		BaseRouter:  mux,
		Middlewares: []MiddlewareFunc{strictBody, api.RequestPath},
	})
}

var errTrailingData = errors.New("data follows the JSON object")

// strictBody holds the body of updateSettings, the only operation with one,
// to the contract where the generated decoder is lenient: the media type must
// be application/json, the object may hold only the members the contract
// lists and nothing may follow it. The generated decoder then reads the same
// bytes again.
func strictBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPatch {
			next.ServeHTTP(res, req)
			return
		}
		if mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			problem.Write(res, req, http.StatusUnsupportedMediaType, "the request body must be application/json")
			return
		}
		body, err := io.ReadAll(req.Body)
		if err == nil {
			err = checkChange(body)
		}
		if err != nil {
			api.RequestError(res, req, err)
			return
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(res, req)
	})
}

func checkChange(body []byte) error {
	var change SettingsChange
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&change); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errTrailingData
	}
	return nil
}
