# 🐹 Go Microservice Boilerplate

Production-minded starter for **Go + Fiber v3** microservices: an API gateway,
two example services with their own databases, and reliable async events.

## ✨ What's inside

- 🚪 **Gateway**: one public entry point with reverse proxy, per-client rate limits, CORS and request IDs
- 🔐 **Auth service**: register, login and `me`, with bcrypt passwords and HS256 JWT access tokens
- 📝 **Notes service**: example CRUD, scoped per user and JWT-protected
- 🗄️ **Database per service**: PostgreSQL via `pgx`, with embedded, checksummed migrations
- 📬 **Reliable events**: transactional outbox → Redis Streams → idempotent inbox
- 🧯 **One error format** for every service: `{"error":{"code","message","request_id","retryable"}}`
- 🩺 `/healthz` and `/readyz` probes, JSON logs (`slog`) and graceful shutdown
- 🐳 Distroless, non-root Docker image and Docker Compose
- ✅ Unit, integration and end-to-end tests against real Postgres and Redis

## 🚀 Quick start

```bash
cp .env.example .env
sed -i.bak "s/^JWT_SECRET=.*/JWT_SECRET=$(openssl rand -hex 32)/" .env
docker compose up --build   # gateway → http://localhost:8080
```

```bash
# register → login → create a note
curl -s localhost:8080/api/v1/auth/register -H 'Content-Type: application/json' \
  -d '{"email":"ada@example.com","password":"password-123"}'

TOKEN=$(curl -s localhost:8080/api/v1/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"ada@example.com","password":"password-123"}' | jq -r .access_token)

curl -s localhost:8080/api/v1/notes -H "Authorization: Bearer $TOKEN"   # 👋 welcome note from the event
curl -s localhost:8080/api/v1/notes -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"title":"Hello","body":"from Go"}'
```

## 🧭 Architecture

```txt
            ┌──────────── gateway :8080 (public) ────────────┐
client ───▶ │ request-id · rate limit · CORS · reverse proxy │
            └───────┬─────────────────────────────┬──────────┘
          /api/v1/auth                       /api/v1/notes
                    ▼                             ▼
              auth :8081                    notes :8082
            Postgres "auth"               Postgres "notes"
                    │  outbox relay               ▲  consumer group
                    └──▶ Redis Stream "events" ───┘
                         (user.registered)
```

Registering a user writes the account **and** a `user.registered` event in one
transaction. The relay publishes it to Redis, and `notes` creates a welcome note
exactly once (the inbox table deduplicates redeliveries).

## 📁 Layout

```txt
cmd/                 one main per binary (gateway, auth, notes, healthcheck)
internal/
  gateway/           routing table + proxy
  auth/              service, Postgres store, HTTP routes, migrations/
  notes/             service, Postgres store, HTTP routes, event handler, migrations/
  e2e/               full-stack test through the gateway
  platform/          shared building blocks
    apierr/  authjwt/  config/  database/  events/  httpx/  lifecycle/  outbox/  redisx/
deploy/              Postgres init (database + role per service)
```

## 🔌 API

| Method | Path | Auth |
| --- | --- | --- |
| `POST` | `/api/v1/auth/register` | ❌ |
| `POST` | `/api/v1/auth/login` | ❌ |
| `GET` | `/api/v1/auth/me` | ✅ |
| `GET` / `POST` | `/api/v1/notes` | ✅ |
| `GET` / `PATCH` / `DELETE` | `/api/v1/notes/:id` | ✅ |

## ⚙️ Configuration

Every service reads environment variables and **fails fast** on a bad value.

| Variable | Used by | Default |
| --- | --- | --- |
| `HTTP_ADDR` | all | `:8080` / `:8081` / `:8082` |
| `DATABASE_URL` | auth, notes | required |
| `REDIS_URL` | auth, notes | `redis://localhost:6379/0` |
| `JWT_SECRET` | auth, notes | required, ≥ 32 bytes |
| `JWT_TTL` | auth | `15m` |
| `AUTH_URL` / `NOTES_URL` | gateway | `http://localhost:8081` / `:8082` |
| `RATE_LIMIT_PER_MINUTE` / `AUTH_RATE_LIMIT_PER_MINUTE` | gateway | `120` / `20` |
| `CORS_ORIGINS`, `TRUSTED_PROXIES` | gateway | empty |
| `MIGRATE_ON_START` | auth, notes | `false` (use `<svc> migrate`) |

## 🧪 Development

```bash
gofmt -l .              # should print no files
go vet ./...
make test               # fast unit tests
make deps-up            # throwaway Postgres + Redis
make test-integration   # unit + integration + e2e
make deps-down
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
docker build -t go-boilerplate:local .
```

## ➕ Add a service

1. Copy `internal/notes` to `internal/<name>` and `cmd/notes` to `cmd/<name>`.
2. Give it its own database in `deploy/postgres-init.sh` and its own `migrations/`.
3. Add a route to `cmd/gateway/main.go` and a service to `docker-compose.yml`.
4. Publish events through its outbox; consume them with `events.Bus.Consume`.

## 📄 License

MIT
