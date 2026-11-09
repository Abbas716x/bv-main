# TX71 Go API

This service is a Go implementation of the existing TX71 `/api/*` contract. It
uses SQLite with WAL mode, PBKDF2 password hashes, hashed opaque sessions,
login throttling, a PBKDF2-hashed admin master key from `ADMIN_MASTER_KEY_HASH`,
and tenant-scoped data access.

The Cloudflare Worker remains the live API until this service has been deployed,
the existing D1 data has been exported/imported and verified, and the proxy has
been configured. Do not point production traffic at an empty Go database.

## Local development

Install Go 1.23 or newer, then run from this directory:

```powershell
go mod download
$env:PORT = "8081"
$env:TX71_DB_PATH = "..\data\tx71-go.db"
go run .
```

The service is ready when `GET /healthz` returns `200`. Set
`TX71_PROXY_SECRET` to a non-empty random value in production. The Cloudflare
Worker must send the same value in the `X-TX71-Proxy-Secret` header; this keeps
the public Go origin from becoming an alternate, unprotected API entry point.
Keep the secret in deployment secret stores, never in frontend code or Git.

## Preserving current D1 data

Make and protect a D1 export before changing any production routing:

```powershell
npx wrangler d1 export thunder-lounge-data --remote --output .\d1-export.sql
go run .\cmd\import-d1 -dump .\d1-export.sql -db ..\data\tx71-go.db
```

The importer refuses to write into a non-empty database. Keep the export
private: it contains tenant data and password hashes. Verify the number of
branches and sample tenant data in the new database before enabling the proxy.
The existing Cloudflare D1 database is not modified by the export/import.

## Hosting

Build the included Dockerfile and mount a persistent volume at `/data`. Run one
service instance while using SQLite; do not use ephemeral container storage or
scale multiple replicas against a local SQLite file. The host must provide
HTTPS, a persistent volume, and secret environment variables:

- `PORT` (defaults to `8080`)
- `TX71_DB_PATH` (defaults to `/data/tx71.db`)
- `TX71_PROXY_SECRET` (required once Cloudflare proxying is enabled)
- `ADMIN_MASTER_KEY_HASH` (required; generate it with `npm run admin:hash`)

Only after the Go service, data import, master-key admin login, and API
smoke tests pass should Cloudflare be configured to proxy `/api/*` to this
service. Keep the existing Worker/D1 route available for rollback.

The admin endpoint accepts the raw key only over HTTPS and verifies it against
the PBKDF2 hash. Never store the raw key in environment variables, logs, or
client-side storage.
