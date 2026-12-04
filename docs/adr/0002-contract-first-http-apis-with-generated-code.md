# 0002. Contract-first HTTP APIs with generated code

Status: Accepted. Date: 2026-12-02.

## Context

The public API and the calls between services must not drift from their
documentation. Clients need one error shape on every route.

## Decision

- Each API is an OpenAPI 3.0 file: `api/openapi.yaml` (public, served by the
  gateway) and the services' own, `api/calculateapi/openapi.yaml`,
  `api/historyapi/openapi.yaml`, `api/gameapi/openapi.yaml` and
  `api/configapi/openapi.yaml`.
- oapi-codegen generates a strict server for each and a client for the four
  internal ones, so a handler cannot return what its contract does not list.
- Routes sit on `net/http.ServeMux`. Bodies are checked strictly. Every error
  is an RFC 9457 problem.

## Alternatives

- Code first, spec from annotations: the spec becomes a by-product.
- gRPC between services: a second contract format beside OpenAPI.
- A router framework: nothing needed that `ServeMux` lacks.

## Consequences

- A contract change is a YAML edit plus `scripts/generate.sh`; the compiler
  lists what else to change.
- Five contracts to lint and keep in step.
