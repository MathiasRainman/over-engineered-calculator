// Package deadletterapi is the deadletter service's contract, its generated server and client.
package deadletterapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/MathiasRainman/over-engineered-calculator/api"
)

//go:generate go tool -modfile=../../tools/go.mod oapi-codegen -config oapi-codegen.yaml openapi.yaml

// Register adds the contract's operations to mux, with api's problems.
func Register(mux *http.ServeMux, server StrictServerInterface, logger *slog.Logger) {
	strict := NewStrictHandlerWithOptions(server, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  api.RequestError,
		ResponseErrorHandlerFunc: api.ResponseError(logger),
	})
	HandlerWithOptions(strict, StdHTTPServerOptions{
		BaseRouter:       mux,
		Middlewares:      []MiddlewareFunc{api.RequestPath},
		ErrorHandlerFunc: paramError,
	})
}

func paramError(res http.ResponseWriter, req *http.Request, err error) {
	var invalid *InvalidParamFormatError
	if errors.As(err, &invalid) {
		api.WriteParamError(res, req, invalid.ParamName)
		return
	}
	api.WriteParamError(res, req, "")
}
