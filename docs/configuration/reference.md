# Configuration Reference

Authara bootstrap and infrastructure configuration is supplied through
**environment variables**. An explicitly registered subset of product and
operational policy is hybrid and can be overridden by an operator when its
environment variable is absent.

Configuration is typically provided via:

- `.env` files
- container environments
- orchestration platforms (Kubernetes, ECS, etc.)

Authara does **not load configuration files directly**.

See [Operator runtime settings](../operations/runtime-settings.md) for
precedence, environment locks, reset behavior, and propagation timing.

---

## Configuration categories

Authara configuration is organized into the following areas:

### Runtime

Controls environment and logging behavior.

Examples:

```
APP_ENV
LOG_LEVEL
AUTHARA_LOG_ENVIRONMENT
AUTHARA_APP_NAME
AUTHARA_DEFAULT_RETURN_TO
AUTHARA_USER_UI_ENABLED
AUTHARA_ERROR_PAGE_NOT_FOUND_URL
```

---

### Database

Defines the PostgreSQL connection.

Examples:

```
POSTGRESQL_HOST
POSTGRESQL_DATABASE
POSTGRESQL_USERNAME
POSTGRESQL_PASSWORD
POSTGRESQL_TIMEZONE
POSTGRESQL_LOG_SQL
POSTGRESQL_SSL_MODE
POSTGRESQL_SSL_ROOT_CERT
```

Core and the migrations image share these TLS settings. See
[Database Connection](database-connection.md) for the supported modes and CA
mounting.

---

### Cache

Configures the optional cache backend.

See [Cache](cache.md).

Examples:

```
AUTHARA_CACHE_PROVIDER
AUTHARA_ACCESS_TOKEN_REVOCATION_MODE
AUTHARA_REDIS_HOST
```

---

### Public URL

Defines the externally accessible base URL.

Used for:

- redirects
- OAuth callbacks

Example:

```
PUBLIC_URL
AUTHARA_COOKIE_DOMAIN
```

`AUTHARA_COOKIE_DOMAIN` optionally sets the `Domain` attribute on
`authara_access`, `authara_refresh`, and `authara_csrf`. It must match the
`PUBLIC_URL` host or be its registrable parent domain. Leave it unset for
host-only cookies. For example, a `PUBLIC_URL` of `https://auth.example.com`
may use `AUTHARA_COOKIE_DOMAIN=example.com` to send those cookies to the apex
domain and all `*.example.com` hosts.

Cookie domains cannot express a host allowlist or exclude a subdomain. Every
host covered by the configured domain must therefore be trusted with the
session. Changing this setting can leave existing cookies under the previous
scope; deployments should sign users out or clear the old cookies during the
transition.

### Branding

`AUTHARA_APP_NAME` controls the application name shown on the hosted sign-in
and account-creation pages. It defaults to `Authara`. When the environment
variable is absent, operators can change it dynamically from the runtime
settings page.

### User-facing UI

`AUTHARA_USER_UI_ENABLED` controls Authara's end-user hosted authentication and
account routes. It defaults to `true`. Set it to `false` to return `404` from
those routes. When the environment variable is absent, operators can change
it immediately from the runtime settings page. Admin and
operator pages, development showcase routes, `/auth/static/*` assets, public
and internal JSON APIs, required provider redirect bridges, JWKS, health,
readiness, version, and metrics remain available.

To roll back an environment-enforced disable, set the variable to `true` (or
remove it to restore operator control) and restart Core. When the variable is
absent, an operator can restore the UI immediately by setting this runtime
value to `true`.

### Instance setup and staff sign-in

`AUTHARA_SETUP_KEY` is required to complete the first-operator claim on a
fresh installation. Generate 32 random bytes as unpadded base64url, provide
the same value to all replicas, and remove it after the claim. Startup can enable
setup on a sealed installation that is still empty and has no owner claim.
Restart all replicas when enabling setup. See the [empty-installation recovery procedure](../operations/instance-setup.md#recover-a-sealed-installation-with-no-accounts).

`AUTHARA_STAFF_SIGN_IN_RETURN_TO` is an optional startup-only same-origin
application path shown after staff enrollment. See the [instance setup
guide](../operations/instance-setup.md).

### Custom error pages

The following optional variables map Authara's full-page browser errors to
custom destinations:

| Status | Environment variable |
| --- | --- |
| `400 Bad Request` | `AUTHARA_ERROR_PAGE_BAD_REQUEST_URL` |
| `401 Unauthorized` | `AUTHARA_ERROR_PAGE_UNAUTHORIZED_URL` |
| `403 Forbidden` | `AUTHARA_ERROR_PAGE_FORBIDDEN_URL` |
| `404 Not Found` | `AUTHARA_ERROR_PAGE_NOT_FOUND_URL` |
| `409 Conflict` | `AUTHARA_ERROR_PAGE_CONFLICT_URL` |
| `410 Gone` | `AUTHARA_ERROR_PAGE_GONE_URL` |
| `422 Unprocessable Entity` | `AUTHARA_ERROR_PAGE_UNPROCESSABLE_ENTITY_URL` |
| `429 Too Many Requests` | `AUTHARA_ERROR_PAGE_TOO_MANY_REQUESTS_URL` |
| `500 Internal Server Error` | `AUTHARA_ERROR_PAGE_INTERNAL_SERVER_ERROR_URL` |

Values must be absolute `http://` or `https://` URLs and must not contain URL
credentials. Authara responds to a matching full-page browser error with a
`303 See Other` redirect. Empty or unset values use the built-in Authara error
page instead. HTMX fragments and public or internal JSON API responses retain
their existing inline or JSON errors.

Every variable is a separate hybrid runtime setting. When a variable is
absent, operators can edit or reset its destination immediately. An explicitly
supplied environment value locks only that destination until it is removed and
Core restarts.

---

### Authentication

`AUTHARA_USERNAME_LOGIN_ENABLED` controls whether password login accepts a
username in addition to an email address. It defaults to `false`.

`AUTHARA_PASSKEY_CLONE_RESPONSE` controls the response to a newly detected
passkey sign-counter anomaly: `alert` records the event and allows the request,
`restrict` also disables that passkey and denies the request, and
`restrict_and_revoke` additionally revokes all sessions. It defaults to
`alert`. `AUTHARA_PASSKEY_CLONE_NOTIFY_USER` defaults to `true` and queues a
generic security email without credential IDs, public keys, authenticator IDs,
or counter values.

`AUTHARA_PASSWORD_MIN_LENGTH` controls the minimum Unicode-character length for
new passwords (8–128, default 8; 15 or more is recommended in production).
Authara does not impose uppercase, lowercase, digit, or symbol composition
rules. This startup setting requires a restart; existing passwords continue to
authenticate when the minimum changes.

After a successful password proof, Authara compares the stored Argon2id costs,
salt length, and derived-key length with the current parameters. An outdated
hash is replaced before authentication completes. The write uses the exact old
hash as a compare-and-swap condition, so a concurrent password change or reset
cannot be overwritten. This maintenance update does not revoke sessions, send
password-change mail, or publish a user-change event. If a required upgrade
cannot be safely stored, the authentication request fails without changing the
credential.

Example:

```
AUTHARA_USERNAME_LOGIN_ENABLED
AUTHARA_EMAIL_VERIFICATION_REQUIRED
AUTHARA_PASSKEY_CLONE_RESPONSE
AUTHARA_PASSKEY_CLONE_NOTIFY_USER
AUTHARA_PASSWORD_MIN_LENGTH
```

`AUTHARA_EMAIL_VERIFICATION_REQUIRED` defaults to `false`. Enabling it requires
challenge delivery and a configured email provider. Existing unverified users
are signed out on their next authenticated request and routed through the email
verification page, where they may replace and verify an obsolete address.

---

### Token lifetimes

Controls expiration of access, refresh, and session tokens.

Examples:

```
AUTHARA_ACCESS_TOKEN_TTL_MINUTES
AUTHARA_SESSION_TTL_DAYS
AUTHARA_REFRESH_TOKEN_TTL_DAYS
AUTHARA_REFRESH_TOKEN_ROTATION_INTERVAL
AUTHARA_RECENT_AUTHENTICATION_ENABLED
AUTHARA_RECENT_AUTHENTICATION_WINDOW
AUTHARA_SESSION_CLEANUP_INTERVAL
```

Access-token lifetime accepts 1 through 1440 minutes. Expiry-only revocation
mode further limits it to 10 minutes.

`AUTHARA_RECENT_AUTHENTICATION_ENABLED` defaults to `true`. Set it to `false`
to let any active session perform sensitive account and administrative
mutations without step-up authentication. This weakens protection against
stolen or unattended sessions and takes effect immediately.

`AUTHARA_RECENT_AUTHENTICATION_WINDOW` defaults to `10m` and controls how long
a password, passkey, or linked-provider proof authorizes sensitive mutations.
It accepts Go durations from `1m` through `1h`.

### Organizations

Controls organization mode and invitation expiry.

`AUTHARA_ORG_MODE` is intended to be chosen before first production use.
Changing it after users or organizations exist is currently unsupported.

Modes:

- `personal`: direct signup creates a hidden personal org; invitations are disabled.
- `single`: direct signup creates one team org; invite signup joins the invited org.
- `multi`: direct signup creates a personal org; invite signup also joins the invited org.

Example:

```
AUTHARA_ORG_MODE
AUTHARA_PUBLIC_ORGANIZATION_MANAGEMENT_ENABLED
AUTHARA_ORGANIZATION_INVITATION_TTL
AUTHARA_INVITATION_DELIVERY_PROFILES_FILE
AUTHARA_INTERNAL_API_TOKEN
```

`AUTHARA_INTERNAL_API_TOKEN` is required for calls to `/auth/internal/v1` and
must be at least 24 characters when `APP_ENV=prod`.
`AUTHARA_PUBLIC_ORGANIZATION_MANAGEMENT_ENABLED` allows authenticated clients
to manage non-capacity organization data through matching `/auth/api/v1`
routes. Organization creation, invitation creation, and invitation resend remain
internal-only for backend billing and seat-limit checks and remain available
through bearer authentication in either mode.

`AUTHARA_INVITATION_DELIVERY_PROFILES_FILE` names a read-only YAML or JSON file
loaded at startup. Redirect destinations cannot be changed through the operator
UI or an HTTP API. A profile target is Authara-hosted, an external page/app
link, or manual code entry. Its email can contain only the link, the link and
visible code, or only the code. External links can carry the invitation code in
the query or fragment. Invitation requests select a predefined profile with
`delivery_profile`; omitted keys use the file's `default` profile. The built-in
`authara-hosted` profile remains available and preserves hosted link-and-code
behavior. External URLs require HTTPS except for loopback development URLs.
Creating or resending an `authara-hosted` invitation requires
`AUTHARA_USER_UI_ENABLED=true`. Before disabling the hosted UI, select an
external default. Existing hosted links then redirect through that external
profile; with a hosted or code-only default they return 404.
Keep keys referenced by pending invitations in the file so those invitations
can still be resent.

---

### JWT

Controls token signing and verification.

See [JWT](jwt.md).

Examples:

```
AUTHARA_JWT_ISSUER
AUTHARA_JWT_PRIVATE_KEYS
AUTHARA_JWT_ACTIVE_KEY_ID
```

---

### OAuth

Configures external identity providers.

See [OAuth](oauth.md).

Examples:

```
AUTHARA_OAUTH_PROVIDERS
AUTHARA_OAUTH_GOOGLE_CLIENT_ID
AUTHARA_OAUTH_GOOGLE_CLIENT_SECRET
AUTHARA_OAUTH_MICROSOFT_CLIENT_ID
AUTHARA_OAUTH_MICROSOFT_TENANT_ID
AUTHARA_OAUTH_APPLE_CLIENT_ID
AUTHARA_OAUTH_APPLE_NATIVE_CLIENT_ID
AUTHARA_OAUTH_APPLE_TEAM_ID
AUTHARA_OAUTH_APPLE_KEY_ID
AUTHARA_OAUTH_APPLE_PRIVATE_KEY_BASE64
AUTHARA_OAUTH_APPLE_TOKEN_ACTIVE_KEY_ID
AUTHARA_OAUTH_APPLE_TOKEN_KEYS
```

---

### Challenge & verification

Controls email-code verification flows. Authentication challenges for
sensitive mutations are governed by the recent-authentication window instead.

See [Challenge](challenge.md).

Examples:

```
AUTHARA_CHALLENGE_ENABLED
AUTHARA_CHALLENGE_TTL
AUTHARA_CHALLENGE_MAX_ATTEMPTS
```

---

### Email

Controls email delivery via SMTP or other providers.

See [Email](email.md).

Examples:

```
AUTHARA_EMAIL_PROVIDER
AUTHARA_EMAIL_FROM
AUTHARA_EMAIL_SMTP_HOST
```

---

### Email worker

Controls background processing of email jobs.

See [Email](email.md).

Examples:

```
AUTHARA_EMAIL_WORKER_COUNT
AUTHARA_EMAIL_WORKER_POLL_INTERVAL
```

---

### Email cleanup

Controls retention of email job records.

See [Email](email.md).

Examples:

```
AUTHARA_EMAIL_CLEANUP_SENT_AFTER
AUTHARA_EMAIL_CLEANUP_FAILED_AFTER
AUTHARA_EMAIL_CLEANUP_INTERVAL
```

---

### Rate limiting

Protects login, signup, and passkey challenge endpoints.

See [Rate Limiting](rate-limiting.md).

Examples:

```
AUTHARA_RATE_LIMIT_LOGIN_IP_LIMIT
AUTHARA_RATE_LIMIT_PASSKEY_LOGIN_IP_LIMIT
AUTHARA_RATE_LIMIT_SIGNUP_EMAIL_LIMIT
```

---

### Webhooks

Configures event delivery to external systems.

Examples:

```
AUTHARA_WEBHOOK_URL
AUTHARA_WEBHOOK_SECRET
AUTHARA_WEBHOOK_WORKER_COUNT
```

---

### Database connection pooling

Controls database performance and concurrency.

See [Database Connection](database-connection.md).

Examples:

```
AUTHARA_DB_MAX_OPEN_CONNS
AUTHARA_DB_MAX_IDLE_CONNS
```

---

### Access policy

Restricts access via email allowlists.

See [Access Policy](access-policy.md).

Examples:

```
AUTHARA_ACCESS_POLICY_ALLOWLIST_ENABLED
AUTHARA_BOOTSTRAP_ALLOWED_EMAIL
```

---

### Audit retention

Controls retention for admin and operator audit events.

Examples:

```
AUTHARA_ADMIN_AUDIT_RETENTION_DAYS
AUTHARA_ADMIN_AUDIT_CLEANUP_INTERVAL
AUTHARA_OPERATOR_AUDIT_RETENTION_DAYS
```

---

### Security events

Controls the persisted event allowlist and independent retention period.

Examples:

```
AUTHARA_SECURITY_EVENT_ENABLED_EVENTS
AUTHARA_SECURITY_EVENT_RETENTION_DAYS
AUTHARA_SECURITY_EVENT_CLEANUP_INTERVAL
```

---

## Complete setting inventory

This page groups the settings operators most often need to discover. The
versioned [`contract/config.yaml`](https://github.com/authara-org/authara/blob/main/contract/config.yaml)
is the exhaustive machine-readable list of supported variables,
including required flags and defaults. The repository's
[`.env.example`](https://github.com/authara-org/authara/blob/main/.env.example)
provides a deployable annotated example, and `/auth/operator/settings`
inventories the settings consumed by the running Core version without exposing
secret values.
