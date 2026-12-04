# CI/CD Pipeline for a Go URL Shortener

A multi-environment CI/CD pipeline (dev / staging / prod) for a Go service, built as a team project during a DevOps bootcamp. The application is a URL shortener (Gin, PostgreSQL, Redis, RabbitMQ, S3). The focus of this repository is the delivery pipeline around it.

## Pipeline

```
lint → unit test → sonar (quality gate) → build → deploy → (mark stable)
                                                    └── rollback to a previous version
```

- **Lint and commit rules**: `golangci-lint`, `commitlint`, and branch-name / PR-title validation.
- **Test and coverage**: unit tests with a minimum coverage gate (`scripts/ci/coverage-gate.sh`), plus smoke and integration tests.
- **Code quality**: self-hosted SonarQube with a quality gate.
- **Build and release**: versioned, checksummed binary artifacts stored in S3.
- **Deploy and rollback**: scripted deploys to each environment and rollback to a chosen version (`scripts/ci/`).
- **Operations**: SLO, runbook, incident response and a postmortem in `docs/sre/`.

The pipeline was originally written for Bitbucket Pipelines (`bitbucket-pipelines.yml`).

## Where to look

| Topic | Path |
| --- | --- |
| Pipeline stages and variables | [docs/PIPELINE.md](docs/PIPELINE.md) |
| Branch protection | [docs/BRANCH-PROTECTION.md](docs/BRANCH-PROTECTION.md) |
| Environments and contracts | [docs/CONTRACTS.md](docs/CONTRACTS.md) |
| Observability | [docs/GRAFANA-DASHBOARD.md](docs/GRAFANA-DASHBOARD.md), [docs/sre/](docs/sre/) |
| CI scripts | [scripts/ci/](scripts/ci/) |
| Server provisioning | [scripts/](scripts/) |

## Credits

Team project. Environment names, hosts, IPs and bucket names in this copy are placeholders.

---

# URL Shortener

A production-ready URL shortener **website** written in Go that uses:

- **PostgreSQL** – persistent storage for URLs and analytics
- **Redis** – caching layer for fast redirects
- **RabbitMQ** – asynchronous analytics pipeline (every redirect publishes a click event)
- **AWS S3** – stores QR code PNG images, served via presigned URLs
- **Nginx** – reverse proxy in front of the Go app
- **Gin** – HTTP framework
- **HTML + CSS** – server-rendered frontend, templates embedded into the binary

---

## Table of Contents

1. [Architecture](#architecture)
2. [Project Structure](#project-structure)
3. [Pages](#pages)
4. [API](#api)
5. [Operating System](#os)
6. [Environment Variables](#environment-variables)
7. [Running the Service](#running-the-service)

---

## Architecture

```
Browser
  │
  ├─ GET  /                  → index.html  (landing page)
  ├─ POST /shorten           → JSON API    (called by JS fetch)
  ├─ GET  /:code             → 301 redirect
  ├─ GET  /qr/:code          → 302 redirect to presigned S3 URL (QR code PNG)
  ├─ GET  /stats/:code       → stats.html  (analytics page)
  ├─ GET  /api/stats/:code   → JSON API    (programmatic access)
  └─ GET  /static/*          → CSS / assets (embedded in binary)
  │
  ▼
┌──────────┐  POST /shorten   ┌───────────┐  INSERT  ┌──────────────┐
│  Gin HTTP │ ──────────────► │ URLService │ ───────► │  PostgreSQL  │
│  Handler  │                 │           │           └──────────────┘
│           │  GET /:code     │           │  GET/SET  ┌──────────────┐
│           │ ──────────────► │           │ ◄────────►│    Redis     │
│           │                 │           │           └──────────────┘
│           │  GET /qr/:code  │           │  Upload   ┌──────────────┐
│           │ ──────────────► │           │ ─────────►│    AWS S3    │
└──────────┘                 │           │  Presign  │  (QR PNGs)   │
                              │           │ ◄─────────└──────────────┘
                              │           │  Publish  ┌──────────────┐
                              │           │ ─────────►│  RabbitMQ    │
                              └───────────┘           │  (queue)     │
                                                       └──────┬───────┘
                                                              │ Consume
                                                       ┌──────▼───────┐
                                                       │  Analytics   │
                                                       │  Consumer    │
                                                       │  (goroutine) │
                                                       └──────┬───────┘
                                                              │ INSERT
                                                       ┌──────▼───────┐
                                                       │  PostgreSQL  │
                                                       │ url_analytics│
                                                       └──────────────┘
```

**Request flow for a redirect:**

1. `GET /:code` hits the handler.
2. The service checks Redis first (cache hit → O(1) redirect).
3. On cache miss the service queries PostgreSQL and repopulates Redis.
4. A click event (`short_code`, `ip_address`, `user_agent`, `clicked_at`) is published to RabbitMQ asynchronously so the redirect is never slowed down by analytics I/O.
5. A background goroutine consumes from RabbitMQ and writes to `url_analytics` while incrementing `click_count` atomically in a transaction.

**QR code flow:**

1. On `POST /shorten`, after the short code is created, a QR code PNG is generated in memory encoding the full short URL.
2. The PNG is uploaded to S3 under `qr/{shortCode}.png` and the object key is stored in the `urls` table.
3. `GET /qr/:code` looks up the S3 key, generates a 15-minute presigned GET URL, and returns a `302` redirect to it.

**Frontend note:** HTML templates and the CSS stylesheet are compiled directly into the Go binary via `//go:embed`. There are no external static-file dependencies at runtime.

---

## Project Structure

```
url_shortener/
├── cmd/
│   └── server/
│       └── main.go                  # Entrypoint: wires all dependencies
├── internal/
│   ├── analytics/
│   │   ├── consumer.go              # RabbitMQ consumer → writes to PostgreSQL
│   │   └── publisher.go             # RabbitMQ publisher → sends click events
│   ├── cache/
│   │   └── redis.go                 # Redis client wrapper
│   ├── config/
│   │   └── config.go                # Reads all config from environment variables
│   ├── database/
│   │   └── postgres.go              # PostgreSQL connection + auto-migrations
│   ├── handler/
│   │   └── handler.go               # HTTP handlers: pages + JSON API
│   ├── model/
│   │   └── url.go                   # Shared data types
│   ├── repository/
│   │   └── url_repository.go        # SQL queries
│   ├── service/
│   │   └── url_service.go           # Business logic
│   └── storage/
│       └── s3.go                    # S3 client wrapper (EnsureBucket, UploadQR, PresignQR)
├── web/
│   ├── web.go                       # //go:embed directive — bakes assets into binary
│   ├── static/
│   │   └── css/
│   │       └── style.css            # Full stylesheet (layout, hero, cards, table)
│   └── templates/
│       ├── index.html               # Landing page with URL shortener form
│       └── stats.html               # Analytics page (click count, recent redirects)
├── .env.example                     # Template for environment variables
├── setup.sh                         # Automated server setup script
├── go.mod
└── README.md
```

---

## Pages

### Home — `GET /`

The main landing page. Paste a long URL into the input field and click **Shorten**. The form submits via a JavaScript `fetch` call (no page reload) and displays:

- The generated short URL
- A **Copy** button (uses the Clipboard API)
- A **Stats** link that opens the analytics page for that code
- A **QR** button that opens the QR code image for the short link in a new tab

### Stats — `GET /stats/:code`

The analytics page for a shortened URL. Displays:

- Total click count, creation date, and short code (stat cards)
- Original URL and short URL (with a copy button)
- A table of the last 100 redirects showing timestamp, IP address, and user agent

If the short code is unknown the server returns `404`.

---

## API

The JSON API is used by the frontend and is also available for programmatic access.

### `POST /shorten`

Shorten a URL. If the original URL has been seen before, the existing short code is returned. A QR code PNG is also generated and uploaded to S3 automatically.

**Request body**
```json
{ "url": "https://www.example.com/some/very/long/path?with=query" }
```

**Response `201 Created`**
```json
{
  "short_code":   "aB3xY7z",
  "short_url":    "https://your-domain.com/aB3xY7z",
  "original_url": "https://www.example.com/some/very/long/path?with=query"
}
```

---

### `GET /:code`

Redirects (`301 Moved Permanently`) to the original URL.
Returns `404` if the code is unknown.

---

### `GET /qr/:code`

Returns a `302` redirect to a 15-minute presigned S3 URL serving the QR code PNG for the short link.
Returns `404` if the code is unknown or has no QR code.

---

### `GET /stats/:code`

Renders the **HTML analytics page** for a short code (see [Pages](#pages) above).

---

### `GET /api/stats/:code`

Returns click statistics as JSON — useful for programmatic access or integrations.

**Response `200 OK`**
```json
{
  "url": {
    "id": 1,
    "short_code": "aB3xY7z",
    "original_url": "https://www.example.com/...",
    "created_at": "2024-01-15T10:00:00Z",
    "click_count": 42
  },
  "analytics": [
    {
      "id": 100,
      "short_code": "aB3xY7z",
      "ip_address": "203.0.113.5",
      "user_agent": "Mozilla/5.0 ...",
      "clicked_at": "2024-01-15T12:34:56Z"
    }
  ]
}
```

---

### `GET /health`

Returns `{"status":"ok"}` — useful for load-balancer health checks.

---

## Operating System

This application uses Ubuntu 24.04.

## Running the Service

### 1. Clone and configure

```bash
git clone https://github.com/user/url_shortener.git
cd url_shortener
cp .env.example .env
# Edit .env with your actual values
```

### 2. Download dependencies

```bash
go mod tidy
```

### 3. Build and run

```bash
go build -ldflags="-s -w" -o server ./cmd/server
./server
```

Or run directly:

```bash
go run ./cmd/server
```

Then open **http://localhost:8080** in your browser.

---

## Example Usage

### Browser

Open **http://localhost:8080**, paste a URL, and click **Shorten**. The short URL appears instantly with Copy, Stats, and QR buttons. Click **QR** to view the scannable QR code for the short link.

### curl

```bash
# Shorten a URL (JSON API)
curl -s -X POST http://localhost:8080/shorten \
     -H 'Content-Type: application/json' \
     -d '{"url":"https://www.example.com/a/very/long/path"}' | jq .

# Follow the redirect
curl -L http://localhost:8080/<generated_code>

# View QR code (opens presigned S3 URL)
curl -L http://localhost:8080/qr/<generated_code>

# View click stats as JSON (API endpoint)
curl -s http://localhost:8080/api/stats/<generated_code> | jq .

# Health check
curl http://localhost:8080/health
```
