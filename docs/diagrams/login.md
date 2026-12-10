# Login and tokens

Status: **built**. Prose: [web page](../architecture.md#web-page),
[ADR 0007](../adr/0007-login-with-keycloak-checked-by-every-service.md).

```mermaid
sequenceDiagram
  title The page: sign-in through the login service, session kept by the gateway
  participant B as browser
  participant G as gateway
  participant L as login (Keycloak)
  participant DB as Postgres (schema gateway)

  B->>G: GET /auth/login
  G->>DB: logins row: hash of the state,<br/>nonce and PKCE verifier
  G-->>B: 302 to the login service,<br/>short-lived cookie with the state
  B->>L: sign in
  L-->>B: 302 to /auth/callback with a code
  B->>G: GET /auth/callback
  G->>L: exchange code and verifier for tokens
  break state, nonce or code refused
    G-->>B: 400 page, no session
  end
  G->>DB: session row: hash of the id,<br/>tokens encrypted with SESSION_KEY
  G-->>B: 303 to the page, cookie with a random id
  Note over B,G: later requests carry only the cookie
  opt access token near expiry
    G->>L: refresh, under a row lock
    alt refused
      G->>DB: delete the row, go on anonymous
    else accepted
      G->>DB: store the new tokens
    end
  end
```

```mermaid
sequenceDiagram
  title The API: every service checks the same token itself
  participant C as client
  participant G as gateway
  participant S as calculate, history, game or config
  participant L as login (Keycloak)

  Note over G,L: at start each service reads the issuer's<br/>description, retries for 2 min, then exits
  C->>G: request with a bearer token
  G->>G: check signature, issuer,<br/>audience calculator-api, expiry
  break bad token
    G-->>C: 401 problem, on every route
  end
  break no token where login is needed
    G-->>C: 401 problem
  end
  G->>S: the same request, token unchanged
  S->>S: the same four checks
  break bad token, or a role is missing
    S-->>G: 401 or 403 problem
    G-->>C: the same problem
  end
  S-->>G: answer for the user in the token's sub
  G-->>C: the same answer
  opt first token, or one signed with a key not seen before
    S->>L: fetch the signing keys
  end
```

For a request from the page the gateway takes the access token from the
session row and sends it on as the bearer token. `deadletter` is not behind
the gateway; it checks the token of its operator in the same way.
