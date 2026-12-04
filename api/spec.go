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

func serveSpec(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(spec)
}

// docsHandler serves Swagger UI from assets compiled into the binary, so the
// page needs no CDN.
func docsHandler() http.Handler {
	return v5emb.New("over-engineered-calculator API", SpecPath, DocsPath)
}
