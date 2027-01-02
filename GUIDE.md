# ssd - SSH Deploy Tool

**ssd** is a CLI tool that deploys Docker applications to remote servers over SSH. No agents, no registry, no complex setup — just SSH + Docker Compose.

---

## Prerequisites

- SSH access to your server (configured in `~/.ssh/config`)
- Docker and Docker Compose installed on the server
- `rsync` installed locally

---

## Quick Start

### 1. Install

```bash
curl -fsSL https://raw.githubusercontent.com/byteink/ssd/main/install.sh | bash
```

Or build from source:

```bash
git clone <repo> && cd ssd && make build
```

### 2. Initialize a project

Run this in your project directory (where your `Dockerfile` lives):

```bash
ssd init -s myserver -d myapp.example.com -p 3000
```

This creates an `ssd.yaml` file. You can also run `ssd init` interactively (no flags) and it will prompt you for each value.

### 3. Deploy

```bash
ssd deploy app
```

That's it. ssd will:
1. SSH into your server
2. Rsync your code over
3. Build the Docker image on the server
4. Auto-increment the version in `compose.yaml`
5. Run `docker compose up -d`
6. Clean up temp files

---

## Commands

| Command | Description |
|---|---|
| `ssd init` | Create `ssd.yaml` (interactive or with flags) |
| `ssd deploy\|up [service]` | Build and deploy a service (or all if omitted) |
| `ssd down [service]` | Stop services (or all if omitted) |
| `ssd rm [service]` | Permanently remove services (or entire stack) |
| `ssd restart <service>` | Restart without rebuilding |
| `ssd rollback <service>` | Roll back to the previous version |
| `ssd status <service>` | Check container status |
| `ssd logs <service> [-f]` | View logs (`-f` to follow/stream) |
| `ssd config [service]` | Show resolved configuration |
| `ssd env <service> set K=V` | Set an environment variable |
| `ssd env <service> list` | List environment variables |
| `ssd env <service> rm KEY` | Remove an environment variable |
| `ssd prune` | Remove orphaned services (default); add `--images`, `--build-cache`, `--dangling`, `--all` to reclaim more |
| `ssd scale <service> <n>` | Live-scale without editing `ssd.yaml` |
| `ssd skill` | Install ssd skill for your coding agent |
| `ssd version` | Print version |

---

## Configuration (`ssd.yaml`)

### Minimal — single service

```yaml
server: myserver

services:
  app: {}
```

Defaults: name=`app`, stack=`/stacks/app`, context=`.`, dockerfile=`./Dockerfile`, port=`80`.

### With a domain and custom port

```yaml
server: myserver

services:
  app:
    domain: myapp.example.com
    port: 3000
```

This auto-configures Traefik routing with HTTPS (Let's Encrypt).

### Monorepo — multiple services sharing a stack

```yaml
server: myserver
stack: /stacks/myproject

services:
  web:
    context: ./apps/web
    dockerfile: ./Dockerfile      # relative to context, not to the repo root
    domain: example.com
    port: 3000

  api:
    context: ./apps/api
    dockerfile: ./Dockerfile
    domain: api.example.com
    port: 8080
    depends_on:
      - db

  db:
    image: postgres:16-alpine
    volumes:
      postgres-data: /var/lib/postgresql/data
```

### Path-based routing (multiple services on one domain)

```yaml
server: myserver
stack: /stacks/myapp

services:
  api:
    context: ./apps/api
    domain: example.com
    path: /api
    port: 8080

  dashboard:
    context: ./apps/dashboard
    domain: example.com
    path: /dashboard
    port: 3000
```

Requests to `example.com/api/*` route to the api service, `example.com/dashboard/*` to the dashboard service. The path prefix is stripped before reaching the container.

### Pre-built image (no build step)

```yaml
server: myserver

services:
  nginx:
    image: nginx:latest
    domain: example.com
```

When `image` is set, ssd pulls it instead of building.

---

## Config Reference

### Root-level (inherited by all services)

| Field | Description |
|---|---|
| `server` | SSH host name (from `~/.ssh/config`) |
| `stack` | Default stack directory on server |
| `runtime` | `compose` (default) or `k3s` |
| `deploy.strategy` | `rollout` (default) or `recreate` |
| `cleanup.retention` | Default image tag retention (default: `2`; `0` disables) |
| `require_clean` | Default clean-tree enforcement for all services |
| `pre_deploy` | Default pre-deploy hooks for all services |
| `post_deploy` | Default post-deploy hooks for all services |

### Service-level

| Field | Default | Description |
|---|---|---|
| `name` | service key | Service name |
| `stack` | `/stacks/{name}` | Stack directory on server |
| `context` | `.` | Docker build context |
| `dockerfile` | `./Dockerfile` | Path to Dockerfile, **relative to `context`** (ssd syncs the contents of `context` and builds there) |
| `image` | — | Pre-built image (skips build) |
| `build_args` | — | `--build-arg KEY=VALUE` at build time. Values are literals or references to values stored on the server: `${secret:KEY}` (k3s Secret; compose reads `{svc}.env`) and `${env:KEY}` (`{svc}.env`). A missing or empty reference aborts before the build; resolved values are never printed. Recorded in image history |
| `build_secrets` | — | Same shape as `build_args`, delivered as BuildKit `--secret` mounts. The Dockerfile reads them via `RUN --mount=type=secret,id=KEY`. Never enters an image layer or the image history — use this for credentials |
| `domain` | — | Domain for Traefik routing |
| `path` | — | Path prefix for routing (e.g., `/api`). Requires `domain` |
| `https` | `true` | Enable HTTPS via Let's Encrypt |
| `port` | `80` | Container port |
| `depends_on` | — | Service dependencies (list or map with conditions) |
| `volumes` | — | Named volumes (`name: mount_path`) |
| `healthcheck` | — | Health check (one of `cmd`/`exec`, plus interval, timeout, retries) |
| `cleanup.retention` | inherited | Per-service override for image tag retention |
| `require_clean` | `false` | Abort when the build context has uncommitted **tracked** changes (untracked files are fine). `false` warns instead |
| `pre_deploy` | — | Shell commands run locally in the build context before the sync, in order. Non-zero exit aborts. Runs **before** `require_clean` |
| `post_deploy` | — | Shell commands run locally in the build context **after** the service has started/rolled out, in order (CDN purge, smoke test, notification). Runs for pre-built services too. Non-zero exit fails the command (exit 1) although the service is live |

---

## How Deploy Works

```
Local machine                        Remote server
─────────────                        ─────────────
ssd deploy app
  │
  ├─ Read ssd.yaml
  ├─ pre_deploy hooks (local)
  ├─ require_clean check (local)
  ├─ SSH connect ──────────────────► Create temp dir
  ├─ resolve build_args/secrets ───► read {svc}.env / {svc}-secret
  ├─ rsync code ───────────────────► /tmp/ssd-xxxxx/
  │                                  docker build → ssd-project-app:4
  │                                  Update compose.yaml (v3 → v4)
  │                                  docker compose up -d
  ├─ post_deploy hooks (local)
  │                                  Remove temp dir
  └─ Done ✓
```

- Versions auto-increment (parsed from `compose.yaml`)
- A targeted deploy checks unselected direct and transitive dependencies before
  builds. Compose rechecks explicit healthy and completed conditions at start
  for both strategies. It checks running state,
  `service_healthy` health and `service_completed_successfully` exit codes as
  configured. Starting health checks can take up to two minutes. K3s checks the
  Running phase. Select dependencies explicitly or deploy all to bring them up
- A lock file prevents concurrent deploys to the same stack
- Only committed code ships: the sync is `git archive HEAD`. Uncommitted tracked
  changes are left behind — `require_clean: true` turns that into an abort
  instead of a warning

---

## Common Workflows

**First deploy:**
```bash
ssd init -s myserver -d myapp.com -p 3000
ssd deploy app
```

**Update after code changes:**
```bash
ssd deploy app
```

**Something broke — roll back:**
```bash
ssd rollback app
```

**Check what's running:**
```bash
ssd status app
ssd logs app -f
```

**Set an env var:**
```bash
ssd env app set DATABASE_URL=postgres://...
ssd deploy app   # redeploy to pick it up
```

**Reclaim disk space:**
```bash
ssd prune --dry-run --all   # preview everything that would be removed
ssd prune --images          # drop old tags per service (keep current + rollback)
ssd prune --build-cache     # reclaim buildkit/docker cache older than 7 days
ssd prune --all             # orphans + images + build cache + dangling
```

Per-service retention is configurable in `ssd.yaml` under `cleanup.retention`
(default: `2`). ssd auto-prunes old tags after each successful deploy; it
never fails a deploy on cleanup failure.
