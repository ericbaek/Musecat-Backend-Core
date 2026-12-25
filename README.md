# Musecat Backend Core

[Musecat](https://musecat.app) is a community service for finding nearby arcades and keeping their information current. It helps players browse arcade locations and game lineups, then contribute corrections, arcade edits, and fault reports. Arcade pages can include practical information such as machine counts and condition, pricing, opening hours, facilities, location notes, and update history.

Eric Baek leads the Musecat project and its operations. He developed both Backend Core and Backend Full in their entirety and co-developed the web frontend with a web designer.

## How Musecat handles a conflicting edit

Two players open the same cabinet listing. One corrects the floor from 1F to 2F. When the other saves from the older version, the API detects the conflict. Each accepted edit creates a revision, advances the current state, and records who changed which fields. [See the edit and conflict test](https://github.com/ericbaek/Musecat-Backend-Core/commit/624a8b244164e358b383b48d78417488eec857b3).

<img src="https://musecat.app/developer/blog/history/structuredHistoryArchive.png" width="520" alt="Musecat arcade edit history showing additions, modifications, and removals">

## Core and deployment ownership

Musecat Backend Core is a PocketBase-based API server for arcade, user, and contribution workflows. It is the reusable server core only: production data, data-ingestion pipelines, bulk backfills, deployment configuration, and operational notifications are intentionally maintained outside this repository.

The reusable backend code is published here; Musecat's production database, ingestion workflow, operational configuration, credentials, and provider-source exports are not included.

Core is the reusable backend product, not a reduced edition of Full. It owns
custom APIs, authorization, aggregate transactions, immutable history, XP,
worker state transitions, the canonical OpenAPI contract, and fresh-bootstrap
schema. Its `main.go` / `runtime.go` are a standalone reference runner.

Backend Full is the private deployment application. It consumes a pinned Core
module and owns existing-database migrations, runtime configuration, provider
selection, scheduled-job registration, imports/backfills, notifications, and
release decisions. It does not maintain a second API or OpenAPI specification.

`coreapp.Configure(app, coreapp.Config{...})` installs API routes and domain hooks
with explicit geo/documentation dependencies. Executables register their own
migration runner and cron jobs; translation jobs receive a `community.Translator`.
Core's CI tests Core only. Updating the deployed Core version belongs to Full.
See [the architecture contract](docs/architecture-contract.md) for the boundary.

## Status

This repository is prepared for public release. The included license is source-available, not an OSI-approved open-source license: commercial use is not permitted and redistributed modifications must be published under the same terms.

## Project Goal

Musecat exists to make the world of arcades more connected and accessible.

Our 2026 founding goal is to build a unified platform where arcade information can be discovered, understood, and shared beyond the boundaries of language, location, region, and country. From game availability and machine conditions to pricing, venue facilities, and community updates, Musecat brings together the details that help every visit feel more informed.

We aim to support rhythm-game players throughout their journey: discovering new places to play, planning a trip with confidence, sharing first-hand knowledge, and helping the community keep arcade information alive and current.

## Musecat Data

The service data is not licensed under this repository's source-code license. In particular, do not use the public service or API to bulk extract, reconstruct, redistribute, or commercially reuse Musecat's database without permission.

See [DATA_LICENSE.md](DATA_LICENSE.md) for the permitted uses, contribution licence, automated-access restrictions, and commercial or research permission process.

## Run locally

1. Copy `.env.example` to `.env` and fill only the provider keys you intend to use.
2. Run `go test ./...`.
3. Run `go run . serve --http=0.0.0.0:8090`.

PocketBase data is stored in `./pb_data` by default and is ignored by Git. A fresh instance starts with the versioned schema migrations in this repository. Tests bootstrap a fresh Core schema and clone that database per test; the committed `testdata/pb_data` fixture is not used by the test runner.

Deployment-injected environment variables take precedence over `.env`, including intentionally empty values. Docker build context excludes `.env`, `pb_data`, caches, and `.git` via `.dockerignore`.

The community translation prototype publishes Korean originals immediately and
can queue English/Japanese translations five minutes later when explicitly
enabled. Launch leaves translation disabled even if a shared `OPENAI_API_KEY`
is configured. Prototype testing requires both the key and
`MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED=true`. Translation uses OpenAI
`gpt-6-luna` with `MUSECAT_TRANSLATION_REASONING_EFFORT=none` by default. Leave
`MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED=false` and
`MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC=false` for launch. Explicitly enable the
runtime to review stored prototype results, then separately set publication
to `true` when `locale=en-US|ja-JP` should serve them. The optional
`MUSECAT_TRANSLATION_GLOSSARY` adds deployment-specific arcade terminology to
the built-in preservation rules.

## Docker

```sh
docker build -t musecat-backend-core .
docker run --rm -p 8090:8090 -v "$(pwd)/pb_data:/pb_data" musecat-backend-core
```

The health endpoint is available at `/hello`. API v2 uses documented custom routes only; direct PocketBase arcade collection REST is intentionally unsupported. The wire contract is maintained in `docs/openapi.yaml` and served at `/openapi.yaml`; authorization and architecture policy live in `docs/architecture-contract.md`.

## Contribution model

Submit reusable API, schema, documentation, and test changes here. Production-only integrations belong in a separate private operations repository. Core exposes committed record events through PocketBase. The deployment application formats operational messages and owns delivery. Keep secrets, user data, venue-source exports, caches, and notification destinations out of issues, pull requests, commits, and test fixtures.

See `CONTRIBUTING.md` for the pull-request requirements and `SECURITY.md` for private vulnerability reporting.
