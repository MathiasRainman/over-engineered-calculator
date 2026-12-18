# Architecture decision records

One record per decision. Records are not edited after acceptance, apart from
the status line. A later decision on the same subject is appended as a dated
"Addition" section; the earlier text stays. A decision that replaces an
earlier one gets a new record that supersedes it.
To add one, copy [0000-template.md](0000-template.md) to the next number and
add a row here, in the same change as the code.

| Number | Decision | Status |
| --- | --- | --- |
| [0001](0001-exact-decimals-with-a-hand-written-parser.md) | Exact decimals with a hand-written parser | Accepted |
| [0002](0002-contract-first-http-apis-with-generated-code.md) | Contract-first HTTP APIs with generated code | Accepted |
| [0003](0003-three-services-and-events-through-an-outbox.md) | Three services, events through Pub/Sub with a transactional outbox | Accepted |
| [0004](0004-one-postgres-with-a-schema-per-service.md) | One Postgres, a schema per service | Accepted |
| [0005](0005-server-rendered-web-page-with-vendored-htmx.md) | Server-rendered web page with vendored htmx in the gateway | Accepted; addition of 2026-12-16 proposed |
| [0006](0006-tests-against-a-real-postgres.md) | Tests against a real Postgres | Accepted |
| [0007](0007-login-with-keycloak-checked-by-every-service.md) | Login with Keycloak, the token checked by every service | Accepted |
| [0008](0008-a-game-service-that-keeps-the-score.md) | A `game` service that keeps the score | Accepted |
| [0009](0009-deploy-to-gke-autopilot-with-opentofu.md) | Deploy to GKE Autopilot, infrastructure in OpenTofu | Accepted |
| [0010](0010-a-config-service-and-one-way-for-settings-to-reach-services.md) | A config service and one way for settings to reach services | Accepted |
| [0011](0011-a-dead-letter-service-for-messages-that-cannot-be-consumed.md) | A dead-letter service for messages that cannot be consumed | Accepted |
| [0012](0012-opentelemetry-in-every-service-with-dashboards-from-the-repo.md) | OpenTelemetry in every service, dashboards from the repo | Accepted |
