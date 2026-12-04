// Package calculateapi is the calculate service's contract, its generated server and client.
package calculateapi

import (
	"log/slog"
	"net/http"

	"github.com/MathiasRainman/over-engineered-calculator/api"
)

//go:generate go tool -modfile=../../tools/go.mod oapi-codegen -config oapi-codegen.yaml openapi.yaml

// Register adds the contract's operations to mux, with api's body checks and problems.
func Register(mux *http.ServeMux, si StrictServerInterface, logger *slog.Logger) {
	strict := NewStrictHandlerWithOptions(si, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  api.RequestError,
		ResponseErrorHandlerFunc: api.ResponseError(logger),
	})
	HandlerWithOptions(strict, StdHTTPServerOptions{
		BaseRouter:  mux,
		Middlewares: []MiddlewareFunc{api.StrictBody, api.RequestPath},
	})
}
