# Quickstart

The fastest way to run **Authara** locally is with Docker.

This quickstart uses:

- **Authara migrations** – applies the required database schema
- **Authara** – the authentication service
- **Authara Gateway** – the reverse proxy
- your application running locally on port `8081`

---

## 1. Create configuration file

Create a file called `.env`:

```bash
touch .env
```

Example minimal configuration:

```env
APP_ENV=dev

POSTGRESQL_HOST=host.docker.internal
POSTGRESQL_PORT=5432
POSTGRESQL_DATABASE=authara
POSTGRESQL_USERNAME=authara
POSTGRESQL_PASSWORD=authara
POSTGRESQL_SSL_MODE=disable

PUBLIC_URL=http://localhost:3000

AUTHARA_JWT_ISSUER=authara
AUTHARA_JWT_ACTIVE_KEY_ID=key-1
AUTHARA_JWT_PRIVATE_KEYS=key-1:MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=

AUTHARA_CHALLENGE_VERIFICATION_CODE_ACTIVE_KEY_ID=challenge-1
AUTHARA_CHALLENGE_VERIFICATION_CODE_KEYS=challenge-1:YWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXpBQkNERUY=
```

The example keys are development-only. Generate independent production values
with `openssl rand -base64 32`.

Generate a temporary key for first-operator setup and add the output to `.env`:

```bash
printf 'AUTHARA_SETUP_KEY=%s\n' "$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=')" >> .env
```

Keep this file private. See the [instance setup guide](operations/instance-setup.md)
for the owner claim and email verification.

---

## 2. Run database migrations

Authara requires a PostgreSQL database with the correct schema.

Set `AUTHARA_CORE_VERSION` and `AUTHARA_MIGRATIONS_VERSION` in your shell to the
compatible tags listed in the [Core release notes](https://github.com/authara-org/authara/releases).
Then run the migrations container:

```bash
docker run --rm \
  --env-file .env \
  ghcr.io/authara-org/authara-migrations:$AUTHARA_MIGRATIONS_VERSION \
  up -env=default -config=/migrations/dbconfig.yaml
```

This applies the required database schema.

---

## 3. Start Authara

```bash
docker run -d \
  --name authara \
  --env-file .env \
  -p 8080:8080 \
  ghcr.io/authara-org/authara-core:$AUTHARA_CORE_VERSION
```

---

## 4. Start the gateway

```bash
docker run -d \
  -p 3000:3000 \
  -e GATEWAY_BIND=:3000 \
  -e AUTHARA_UPSTREAM=host.docker.internal:8080 \
  -e APP_UPSTREAM=host.docker.internal:8081 \
  ghcr.io/authara-org/authara-gateway:latest
```

This setup assumes:

- a PostgreSQL instance is running on `localhost:5432`
- your application is reachable on `localhost:8081`

The gateway connects to services running on the host via `host.docker.internal`.

`host.docker.internal` is supported by Docker Desktop and allows containers
to reach services running on the host machine.

---

## 5. Create the first operator

Open <http://localhost:3000/auth/setup>. Enter the deployment setup key and
choose the first operator’s email and password. Sign in to Authara Operator
from the confirmation page, then remove the setup key from `.env` and
recreate the Core container using the updated file.

---

## Docker Compose

Authara can be added to an existing Docker Compose stack.

Below is a minimal example including:

- a PostgreSQL database
- a simple example application
- the Authara migrations container
- Authara
- the Authara Gateway

```yaml
services:

  postgres:
    image: postgres:16
    environment:
      POSTGRES_DB: authara
      POSTGRES_USER: authara
      POSTGRES_PASSWORD: authara
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U authara -d authara"]
      interval: 2s
      timeout: 5s
      retries: 15

  app:
    image: nginx:alpine

  authara-migrations:
    image: ghcr.io/authara-org/authara-migrations:${AUTHARA_MIGRATIONS_VERSION:?set the migrations image version}
    env_file:
      - .env
    environment:
      POSTGRESQL_HOST: postgres
    command: ["up", "-env=default", "-config=/migrations/dbconfig.yaml"]
    depends_on:
      postgres:
        condition: service_healthy

  authara:
    image: ghcr.io/authara-org/authara-core:${AUTHARA_CORE_VERSION:?set the Core image version}
    env_file:
      - .env
    environment:
      POSTGRESQL_HOST: postgres
    depends_on:
      authara-migrations:
        condition: service_completed_successfully

  gateway:
    image: ghcr.io/authara-org/authara-gateway:latest
    ports:
      - "3000:3000"
    environment:
      GATEWAY_BIND: :3000
      AUTHARA_UPSTREAM: authara:8080
      APP_UPSTREAM: app:80
    depends_on:
      authara:
        condition: service_healthy
      app:
        condition: service_started
```

Use the compatible Core and migrations images in the Core release notes when
upgrading. The attached `authara-images.env` provides the same pairing for
deployment tooling.

Create a `.env` file containing the Authara configuration.

Start the stack:

```bash
docker compose up
```

Then complete the [first-operator setup](#5-create-the-first-operator).

---

## Next steps

- [Configuration overview](configuration/overview.md)
- [Architecture overview](architecture/overview.md)
- [Production deployment](deployment/production.md)
