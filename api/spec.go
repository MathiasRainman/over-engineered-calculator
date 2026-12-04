package api

import (
	_ "embed"
	"net/http"

	"github.com/swaggest/swgui/v5emb"
)

//go:embed openapi.yaml
var spec []byte

// SpecPath and DocsPath are where Register serves the contract and the
// Swagger UI.
const (
	SpecPath = "/openapi.yaml"
	DocsPath = "/docs/"
)

func serveSpec(res http.ResponseWriter, _ *http.Request) {
	res.Header().Set("Content-Type", "application/yaml")
	_, _ = res.Write(spec)
}

// docsHandler serves Swagger UI from assets compiled into the binary, so the
// page needs no CDN.
func docsHandler() http.Handler {
	return v5emb.New("over-engineered-calculator API", SpecPath, DocsPath)
}
