# Instance setup and staff accounts

Apply the migrations image listed in the Core release's `authara-images.env`
before starting the corresponding Core image. With `AUTHARA_SETUP_KEY`
configured, Core checks whether the installation has any users, organizations,
staff invitations, or a previous owner claim. An empty installation can enter
setup even if the deployment provisioned its schema ahead of time. A previous
owner claim remains recorded after audit cleanup and user deletion.

## Set up a fresh instance

1. Set `PUBLIC_URL` to the canonical HTTPS origin. Apply the migrations image to
   the empty Authara database.
2. Generate 32 random bytes and encode them as unpadded base64url. Store the
   result as `AUTHARA_SETUP_KEY` in the deployment secret store and provide
   the same key to every Core replica. An example generator is
   `openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n'`.
3. If the access allowlist is enabled, include the owner's work email in the
   deployment's normal bootstrap allowlist. Open `/auth/setup` and enter the
   deployment key, work email and password.
4. Sign in to **Authara Admin** or **Authara Operator** using the links on the
   ready page. Setup created a staff identity and assigned it the two platform
   roles. If the deployment requires verification, send the verification code
   and complete the mailbox proof before entering the console.
5. Remove `AUTHARA_SETUP_KEY` from the deployment and restart the replicas.
   The database has sealed setup. Visit `/auth/setup` to verify it links to
   management sign-in.

Fresh installations redirect application requests under `/auth` to
`/auth/setup` until the owner claim commits. Setup, static assets, service
probes, version and JWKS stay available. If no key is configured, the setup
page explains how the deployment operator can enable the claim. During setup,
replicas read the state live. After a replica sees setup sealed, it keeps that
state in memory until restart.

The key is a temporary deployment credential. It proves that the person
creating the first privileged account controls the installation. Keep it
outside the repository and remove it after the claim.

The owner commit is independent of SMTP. With email verification required,
restore delivery and request a new code before proceeding to a protected page.
The [email operations guide](operator-email-templates.md) covers SMTP diagnostics and delivery
states. A used instance retains its existing access and the
[deployment-admin recovery workflow](admin-dashboard.md).

## Recover a sealed installation with no accounts

For an installation that was sealed before its first account was created,
confirm that the selected database is the intended empty Authara database and
retain a backup. Configure a new `AUTHARA_SETUP_KEY` and restart all Core
replicas. Core automatically enables the claim if the installation is eligible.
To arm it explicitly before restarting, use a trusted deployment shell with
the same deployment environment:

```sh
authara setup recover-empty
```

This enables the normal browser claim only if the installation is sealed
and has no users, organizations, staff invitations, or recorded owner claim.
It preserves the installed schemas and data. Restart all Core replicas after
running the command to clear any cached sealed state. Open `/auth/setup`,
complete the first owner claim, then remove the setup key from all replicas.

## Invite and offboard staff

Open **Staff** in Authara Admin and enter the exact allowed work address. The
recipient has 72 hours to open the invitation and explicitly set a password.
A link preview leaves enrollment pending. Reissue replaces the old link and
starts a new validity window. Revoke cancels enrollment. If the address already
belongs to any Authara account, request another work address.

Delivery goes through the fixed Staff invitation template and the shared email worker. The operator can enable or disable delivery from the templates list.
Queued jobs can retry. **Accepted by mail server** reflects SMTP acceptance.
Check the delivery state and SMTP configuration before reissuing a failed
message. A previous email can still arrive after reissue or revoke. Its proof
can no longer be redeemed.

Invitees verify the bound mailbox during enrollment. They can reset their
password through the recovery link on the ready page or the existing API.
The staff account has a stable user ID, which the Admin user detail page shows.
Use that page to disable the account or revoke sessions. Application role
assignments remain the responsibility of the consuming application. Review
[access-token revocation](https://github.com/authara-org/authara/blob/main/CONTRACT.md#82-access-token-revocation-contract)
for the difference between immediate and expiry-only deployments.

The setup and staff enrollment pages, native management sign-in, and management
mailbox proof remain available with `AUTHARA_USER_UI_ENABLED=false`. A deployment
can set `AUTHARA_STAFF_SIGN_IN_RETURN_TO` to a same-origin application path.
Applications can use their existing custom sign-in API. Management sign-in uses
an explicit Authara console return, such as
`/auth/login?return_to=%2Fauth%2Fadmin`.

## Contract compatibility

| Surface | Staff | Standard and older clients |
| --- | --- | --- |
| Signed access token | `account_kind=staff`, `orgless=true`, zero organization UUID and empty organization role | Existing org claims apply. Missing kind in previously issued tokens has standard semantics. |
| Login response | `account_kind=staff` and organization status `not_applicable`, with both organization actions disabled | Standard uses `active` or `organization_required`. Older enum consumers need an updated client before enrolling staff. |
| Current user and trusted internal user lookup | Both expose the stored `account_kind`. The current-user response omits customer organization. | Standard current-user responses retain their active organization. Internal calls remain server-to-server. |
| Verified Go context | Validate the expected audience, then read the account kind from verified context. Check mailbox verification separately. | Older Go SDKs that require organization authority cannot verify org-less credentials. |
| Cookies and redirects | Existing cookie and CSRF behavior. Staff skip customer organization setup. Request the `app` audience explicitly for consuming apps. | Hosted sign-in derives management audience from the return path, including `/operator`. Use the explicit app API for a consuming app with that path. |

## Disposable verification

Use an isolated PostgreSQL database and Mailpit instance. With the setup key
configured on a fresh instance, run the browser suite with Node and Playwright.

```sh
runner="$(mktemp -d)"
npm install --prefix "$runner" playwright@1.58.2
"$runner/node_modules/.bin/playwright" install chromium
NODE_PATH="$runner/node_modules" \
  AUTHARA_VERIFY_URL=http://localhost:18080 \
  AUTHARA_VERIFY_MAILPIT_URL=http://localhost:8025 \
  AUTHARA_VERIFY_EMAIL=true \
  node scripts/verify-staff-onboarding.cjs
```

Set `AUTHARA_SETUP_KEY` in the shell from the disposable fixture, and set
`AUTHARA_VERIFY_HOSTED_UI=false` for the disabled variant. Optionally point
`AUTHARA_VERIFY_REPLICA_URL` at a second Core process sharing the same database
for the concurrent claim. Use a fresh database for each run. Run
`make check-generated` and `make test` for the server contract and regression
suite.
