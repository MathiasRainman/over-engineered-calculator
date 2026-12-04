// Package api is the REST contract: openapi.yaml, the server code oapi-codegen
// generates from it (api.gen.go), and the hand-written glue that registers
// the operations on a ServeMux, turns decoding failures into problem details
// and serves the contract and Swagger UI.
package api

//go:generate go tool -modfile=../tools/go.mod oapi-codegen -config oapi-codegen.yaml openapi.yaml
