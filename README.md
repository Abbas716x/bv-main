# TX71 Lounge OS

TX71 Lounge OS is a multi-tenant management system for gaming lounges. It brings
table sessions, timed and direct-sale items, products, debts, invoices, and
branch administration into one Arabic-first web application.

## Features

- **Branch operations:** manage gaming tables and facilities, open sessions,
  add products or timed services, track elapsed/countdown time, and settle bills.
- **Sales and accounting:** dashboard summaries, invoices, customer debts,
  discounts, and session history.
- **Multi-tenant administration:** centrally manage branch access and operational
  status while keeping branch data scoped to its tenant.
- **Secure authentication:** server-side password verification, PBKDF2-hashed
  administrator credentials, expiring sessions, and login throttling.
- **Installable interface:** responsive Arabic RTL layout, glass-style UI, and
  service-worker support for the application shell.

## Technology

- Browser UI: HTML, CSS, and JavaScript.
- Build tooling: Node.js, npm, Vite, esbuild, and TypeScript checks.
- Production hosting and API: Cloudflare Workers with static assets.
- Persistent production storage: Cloudflare D1.
- Local/alternative backend code: Express in `bv-main/server.ts` and an
  experimental Go API in `bv-main/go-backend/`.

The Cloudflare Worker in `bv-main/worker.js` is the production API entry point.
The Go service is not the active production API; follow its README and verify
data migration before routing production traffic to it.

## Requirements

- Node.js `>=22.12.0` and npm.
- A Cloudflare account with Wrangler access for deployment.
- Go `1.23+` only when working on the optional Go service.

## Local development

From the application directory:

```sh
cd bv-main
npm ci
npm run dev
```

The Express/Vite development server starts on port `3000` by default. Set
`PORT` to change it. Local application data is stored in
`bv-main/data/nexus-store.json` unless `NEXUS_DATA_FILE` is set.

To run the Cloudflare Worker locally instead, configure the required local
bindings and secrets in the ignored `bv-main/.dev.vars` file, then run:

```sh
npx wrangler dev
```

Do not copy production data into a local environment unless it is intentionally
exported and protected.

## Administrator credentials

Never put raw credentials or secret values in source files, commits, or browser
code. The application expects PBKDF2 hashes for administrator credentials.

To create local hashes interactively without echoing credentials:

```sh
node scripts/configure-admin-secrets.mjs --local
```

This writes hashes to the ignored `.dev.vars` file. To configure Cloudflare
Worker Secrets interactively instead, authenticate Wrangler first and run:

```sh
node scripts/configure-admin-secrets.mjs
```

Alternatively, `npm run admin:configure` reads the three pre-generated hash
values from `.dev.vars` and uploads them to Cloudflare. Keep `.env`,
`.dev.vars`, and all credential backups private.

## Validation and build

```sh
npm run lint
npm run build
npm run preview
```

`npm run build` creates the static production bundle in `bv-main/dist`, copies
the Cloudflare assets, and bundles/minifies the browser runtime.

## Cloudflare deployment

The existing production Worker and D1 binding are defined in
`bv-main/wrangler.toml`. Before deploying, ensure Wrangler is authenticated and
the required Worker Secrets are configured:

```sh
npx wrangler login
npm run deploy
```

`npm run deploy` builds the application and publishes the Worker and assets.
Use the existing production D1 database for an established installation.
Creating a replacement database or applying remote migrations can affect
production data; take and verify a protected backup and review migrations
before doing so. See [Cloudflare deployment notes](bv-main/CLOUDFLARE.md) for
the detailed setup.

## Data and security notes

- Production branch records and application data are stored in D1.
- Files under `bv-main/data/`, build output, `.env`, and `.dev.vars` are ignored
  by Git and must not be committed.
- Database exports can contain tenant data and password hashes; protect them
  like credentials.
- Do not enable a new backend or change production routing until existing data
  has been migrated and verified.
