# ssd - SSH Deploy

Agentless remote deployment tool for Docker Compose and K3s.

## What is ssd?

`ssd` is a lightweight CLI tool that simplifies deploying containerized applications to remote servers via SSH. Supports both Docker Compose and K3s (Kubernetes) runtimes. No agents, no complex setup—just SSH access.

## Features

- **Simple**: Convention-over-configuration approach
- **Flexible**: Works with monorepos and simple projects
- **Agentless**: Only requires SSH access
- **Dual runtime**: Docker Compose or K3s — same ssd.yaml, same commands
- **Smart**: Auto-increments build numbers
- **Fast**: Builds on the server, no image registry needed
- **Reliable**: Zero-downtime deployments with automatic version tracking
- **Secret-safe build inputs**: `build_args` / `build_secrets` values can reference a secret or env var already on the server (`${secret:KEY}`); the resolved value never reaches the terminal, logs, or `ssd config`, and `build_secrets` keeps it out of the image history too
- **Honest about what ships**: deploys send `git archive HEAD`, so `require_clean` refuses to deploy a dirty tree instead of silently shipping the last commit
- **Polished output**: Docker-style live progress in your terminal — spinner + per-step timer, frozen ✓/✗ summary on completion. Falls back to plain text in CI and pipes automatically.

## Installation

**Quick install (Linux/macOS)**
```bash
curl -sSL https://raw.githubusercontent.com/byteink/ssd/main/install.sh | sh
```

**Homebrew (macOS/Linux)**
```bash
brew install byteink/tap/ssd
```

**Go**
```bash
go install github.com/byteink/ssd@latest
```

**Linux packages**

Download from [Releases](https://github.com/byteink/ssd/releases/latest):
- Debian/Ubuntu: `ssd_*_linux_amd64.deb`
- RHEL/Fedora: `ssd_*_linux_amd64.rpm`

**Windows**

Download `ssd_Windows_x86_64.zip` from [Releases](https://github.com/byteink/ssd/releases/latest), extract, and add to PATH.

## Quick Start

1. Initialize your project:
```bash
# Interactive mode
ssd init

# Or with flags
ssd init -s myserver -d myapp.example.com -p 3000
```

2. Deploy:
```bash
ssd deploy app
```

That's it! `ssd` will:
- Sync your code to the server via rsync
- Build the container image on the server
- Auto-increment the version number
- Update compose.yaml (or K8s manifests for k3s) and restart the stack

### K3s Quick Start

```bash
# Initialize with K3s runtime
ssd init -s myserver -r k3s -d myapp.example.com -p 3000

# Provision the server (installs K3s, nerdctl, buildkit, configures Traefik)
ssd provision

# Deploy
ssd deploy app
```

## Configuration

### Layout

ssd looks up its config in this order:

1. `--config <path>` (explicit override)
2. `.ssd/ssd.yaml` (preferred — keeps the repo root clean)
3. `ssd.yaml` (legacy — kept for back-compat with existing projects)

Fresh `ssd init` writes to `.ssd/ssd.yaml` and adds `.ssd/.gitignore`
so generated artifacts under `.ssd/.cache/` stay out of version
control. Existing projects with `./ssd.yaml` are left alone.

If you're still on the legacy layout, `ssd migrate` moves your
`./ssd.yaml` into `.ssd/ssd.yaml` and seeds the `.gitignore`. Until
you migrate, every command prints a one-line warning to stderr.

### Environment overlays

For multiple environments, drop sibling files next to the base config:

```
.ssd/
├── ssd.yaml          # base / shared
├── ssd.dev.yaml      # dev overlay
└── ssd.prod.yaml     # prod overlay
```

Apply with `--env`:

```bash
ssd deploy --env prod
ssd deploy -e dev
```

Overlays are deep-merged onto the base — only the keys you set in the
overlay are overridden, everything else inherits.

### Minimal (single service):
```yaml
# ssd.yaml
server: myserver
services:
  app:
    # name defaults to service key ("app")
    # stack defaults to /stacks/app
```

### Custom configuration:
```yaml
# ssd.yaml
server: myserver
stack: /custom/stacks/myapp   # Shared by all services

services:
  web:
    name: myapp-web
    context: ./apps/web
    dockerfile: ./Dockerfile    # relative to context
```

### Monorepo with multiple services:
```yaml
# ssd.yaml
server: myserver
stack: /stacks/myproject      # All services share this stack

services:
  web:
    context: ./apps/web
    dockerfile: ./Dockerfile    # relative to context, not to the repo root
  api:
    context: ./apps/api
    dockerfile: ./Dockerfile
```

`dockerfile` is resolved **inside the build context**: ssd ships the contents of
`context` to the server and builds from there, so `context: ./apps/web` plus
`dockerfile: ./apps/web/Dockerfile` looks for `apps/web/Dockerfile` *within*
`apps/web` and fails.

Deploy specific service:
```bash
ssd deploy web
```

### Full-featured service with all options:
```yaml
# ssd.yaml
server: myserver

services:
  web:
    name: myapp-web
    stack: /stacks/myapp
    context: ./apps/web
    dockerfile: ./Dockerfile    # relative to context
    target: production          # Docker build target stage (optional)
    build_args:                     # --build-arg KEY=VALUE (optional)
      BUILD_CHANNEL: stable
    build_secrets:                  # BuildKit --secret mounts (optional)
      MAXMIND_LICENSE_KEY: ${secret:MAXMIND_LICENSE_KEY}
    domain: example.com         # Enable Traefik routing
    path: /api                  # Path prefix routing (optional)
    https: true                 # Default true, set false to disable
    port: 3000                  # Container port, default 80
    ports:                          # [ip:]host:container port mappings (optional)
      - "3000:3000"
      - "8080:80"
    depends_on:                     # Simple list or map with conditions
      - db
      - redis
    files:
      ./config.yaml: /app/config.yaml  # Local file -> container path
    volumes:
      postgres-data: /var/lib/postgresql/data
      redis-data: /data
    healthcheck:
      cmd: "curl -f http://localhost:3000/health || exit 1"
      interval: 30s
      timeout: 10s
      retries: 3
```

### Pre-deploy hooks and clean-tree enforcement

```yaml
server: myserver

services:
  website:
    require_clean: true             # abort if the context has uncommitted tracked changes
    pre_deploy:                     # run locally, in order, in the build context
      - sh advisories.sh
      - make gen
    post_deploy:                    # run locally, in order, after the rollout succeeds
      - sh purge.sh
```

ssd ships the build context with `git archive HEAD`, so **uncommitted tracked
changes are never deployed**. Without `require_clean` that is silent: edit a
file, deploy without committing, and the server rebuilds the previous version
while the deploy reports success.

- `pre_deploy`: shell commands run **locally**, sequentially, with the working
  directory set to the resolved `context`. The first non-zero exit aborts the
  deploy and prints the command and its output. Nothing has touched the server
  at that point.
- `require_clean`: `true` aborts when the context has uncommitted **tracked**
  changes — staged or unstaged, submodule pointer moves included. Untracked
  files are not an error (`git archive` never shipped them). The check is
  scoped to the context path, so a dirty file elsewhere in the repo is
  irrelevant. Default is `false`, which prints a warning instead of aborting.

`pre_deploy` runs **before** `require_clean`. That ordering is the point: hooks
regenerate committed artifacts, and the check then catches "you regenerated and
did not commit". Neither field applies to pre-built (`image:`) services, which
sync no build context.

### Post-deploy hooks

`post_deploy` runs **after** the service has been started or rolled out
successfully, in the same way (`sh -c`, sequential, working directory =
`context`). It is for anything that must see the new version live: a CDN
cache purge, a smoke test, a sitemap ping, a deploy notification. Purging a
CDN from `pre_deploy` is worse than not purging: the old container
repopulates the edge during the build and rollout window.

- Runs for pre-built (`image:`) services too — they still deploy.
- A non-zero exit fails the command (exit 1). The service **is** deployed and
  live at that point and the error says so; the exit code is there so a failed
  purge never hides behind a green deploy.
- In a multi-service deploy the remaining services still start; the command
  exits 1 once all of them have.
- Not run by build-only steps, and never run when the start itself failed.

All three fields can be set at the root level and are inherited by every
service; a service-level value always wins (including `require_clean: false`,
`pre_deploy: []` and `post_deploy: []`).

### Build args (secret-safe)

```yaml
server: myserver

services:
  api:
    dockerfile: ./Dockerfile
    build_args:
      MAXMIND_ACCOUNT_ID: ${secret:MAXMIND_ACCOUNT_ID}
      MAXMIND_LICENSE_KEY: ${secret:MAXMIND_LICENSE_KEY}
      BUILD_CHANNEL: stable
```

Passed to the builder as `--build-arg KEY=VALUE` — `docker build` on compose,
`nerdctl --namespace k8s.io build` on k3s. A value is either a literal or a
reference to a value already stored on the server for that service:

| Reference | Resolved from |
|---|---|
| `${secret:KEY}` | the service secret store — the `{service}-secret` Secret on k3s; on compose, which has no secret store, the service env file `{service}.env` |
| `${env:KEY}` | the service env file, `{service}.env` |

Set the referenced values first:

```bash
ssd secret api set MAXMIND_LICENSE_KEY=...   # k3s
ssd env api set MAXMIND_LICENSE_KEY=...      # compose
```

A reference to a key that is missing or empty **aborts the deploy before
anything is built**, naming the key and where ssd looked. ssd never builds with
a silently empty credential.

Secrecy rules — a resolved value is never printed:

- progress output lists key names only (`Build args: MAXMIND_ACCOUNT_ID, ...`)
- error messages name keys, never values
- `ssd config` prints `KEY: ${secret:KEY}` unresolved
- the build output stream is masked, so a build step that echoes the value (or
  a failing `curl` printing a URL with the key in it) shows `***`

Notes:

- Build args are per service and merge through env overlays
  (`.ssd/ssd.<env>.yaml`), so dev and prod can carry different values.
- Not valid on pre-built (`image:`) services — nothing is built.
- A literal value may not contain `${`; use a reference or a plain literal.
- **`--build-arg` values are recorded in the image history** (`docker history`
  on the server). For credentials, prefer `build_secrets` below.

### Build secrets (credentials that never enter the image)

```yaml
services:
  api:
    build_secrets:
      MAXMIND_LICENSE_KEY: ${secret:MAXMIND_LICENSE_KEY}
```

Same values and same `${secret:}` / `${env:}` references as `build_args` — only
the transport differs. ssd writes each value to a private temp file on the
server (outside the build context, mode 600, removed however the build exits)
and passes BuildKit `--secret id=KEY,src=…`, so the credential is mounted into
the one `RUN` that needs it and **never becomes a layer or a history entry**.

The Dockerfile has to read it from the mount instead of an `ARG`:

```dockerfile
# build_args
ARG MAXMIND_LICENSE_KEY
RUN curl "…license_key=$MAXMIND_LICENSE_KEY" -o GeoLite2.tar.gz

# build_secrets
RUN --mount=type=secret,id=MAXMIND_LICENSE_KEY \
    curl "…license_key=$(cat /run/secrets/MAXMIND_LICENSE_KEY)" -o GeoLite2.tar.gz
```

| | `build_args` | `build_secrets` |
|---|---|---|
| Flag | `--build-arg K=V` | `--secret id=K,src=…` |
| In image history | **yes** | no |
| Dockerfile | `ARG K` | `RUN --mount=type=secret,id=K` |
| Use for | versions, channels, flags | credentials |

A key may not appear in both maps. Residual exposure: the value is briefly
visible in `ps` on the server while the build command runs — that is the same
for both, and it is not what image history is.

### Config files

```yaml
server: myserver

services:
  api:
    files:
      ./config.yaml: /app/config.yaml             # relative to project
      /opt/shared/ca.pem: /etc/ssl/ca.pem          # absolute path outside project
```

Copy local files to the stack directory and bind-mount into the container. Files are transferred via SSH on every deploy, independent of git tracking (works with `.gitignore`d files). Relative paths resolve from the working directory where `ssd` is run. Absolute paths work for files outside the project. Basenames must be unique per service.

### Dependency health conditions:
```yaml
# ssd.yaml
server: myserver

services:
  web:
    depends_on:
      db:
        condition: service_healthy
      redis:
        condition: service_started
```

Conditions: `service_started` (default), `service_healthy` (requires healthcheck), `service_completed_successfully`.

### Internal-only service (no Traefik):
```yaml
# ssd.yaml
server: myserver

services:
  app:
    ports:
      - "3000:3000"             # Expose on host for Tailscale/CF tunnel
```

When no `domain` or `domains` is set, the service is deployed without Traefik labels or the `traefik_web` network. Use `ports` to map host:container ports for access via Tailscale, Cloudflare tunnels, or direct host access.

### Using pre-built images (skip build):
```yaml
# ssd.yaml
server: myserver

services:
  nginx:
    image: nginx:latest        # Use pre-built image, skip build step
    domain: example.com
```

### Multi-domain configuration (no redirects):
```yaml
# ssd.yaml
server: myserver

services:
  web:
    domains:
      - example.com
      - www.example.com
      - api.example.com
    port: 3000
```

All domains work independently, no redirects. Useful for multi-brand apps, different locales, or A/B testing.

### Multi-domain with automatic redirects:
```yaml
# ssd.yaml
server: myserver

services:
  web:
    domains:
      - example.com
      - www.example.com
      - old-domain.com
    redirect_to: example.com    # All other domains redirect to this
    port: 3000
```

When `redirect_to` is set, all other domains automatically redirect to it with a 302 temporary redirect. Common use cases:
- **www redirect**: Redirect www to non-www (or vice versa)
- **Domain migration**: Redirect old domains to new primary domain
- **Multi-TLD consolidation**: Redirect .net, .org to primary .com

### Full stack example (API + Database):
```yaml
# ssd.yaml
server: myserver
stack: /stacks/myapp

services:
  api:
    context: ./apps/api
    dockerfile: ./Dockerfile    # relative to context
    domain: api.example.com
    port: 8080
    depends_on:
      - db
    healthcheck:
      cmd: "curl -f http://localhost:8080/health || exit 1"
      interval: 30s
      timeout: 10s
      retries: 3

  db:
    image: postgres:16-alpine
    volumes:
      postgres-data: /var/lib/postgresql/data
    healthcheck:
      cmd: "pg_isready -U postgres"
      interval: 10s
      timeout: 5s
      retries: 5
```

### Configuration Fields

**Service-level fields:**
- `name`: Service name (defaults to service key)
- `stack`: Path to stack directory on server (defaults to `/stacks/{name}`)
- `context`: Build context path (defaults to `.`)
- `dockerfile`: Dockerfile path, **relative to `context`** (defaults to `./Dockerfile`). ssd syncs the contents of `context` to the server and builds there, so a path that repeats the context prefix will not be found
- `image`: Pre-built image to use (skips build step if specified)
- `target`: Docker build target stage for multi-stage builds (e.g., `production`)
- `build_args`: Map of build-time args passed as `--build-arg KEY=VALUE`. Values are literals or references to values stored on the server: `${secret:KEY}` (k3s Secret, or the env file on compose) and `${env:KEY}` (env file). A missing or empty reference aborts the deploy; resolved values are never printed or logged. Recorded in image history — for credentials use `build_secrets`
- `build_secrets`: Same shape as `build_args`, delivered as BuildKit `--secret` mounts (`RUN --mount=type=secret,id=KEY`) instead. The value never enters an image layer or the image history. A key cannot appear in both maps
- `domain`: Single domain for Traefik routing
- `domains`: Multiple domains for Traefik routing. Cannot use both `domain` and `domains`
- `redirect_to`: When set, all domains except this one redirect to it (302 temporary). Must be one of the domains in `domains` array
- `path`: Path prefix for routing (e.g., `/api`). Requires `domain` or `domains`. Generates `PathPrefix` rule with `StripPrefix` middleware
- `https`: Enable HTTPS (default: `true`)
- `port`: Container port (default: `80`)
- `ports`: `[ip:]host:container` port mappings (e.g., `["3000:3000", "100.64.0.5:9001:9001"]`). The optional IP binds the publish to one host interface (IPv6 in brackets). Maps directly to Docker Compose `ports:`
- `depends_on`: Service dependencies (list or map with conditions)
- `volumes`: Map of volume names to mount paths
- `files`: Map of local file paths to container mount paths. Copied to stack directory and bind-mounted on every deploy. Works with `.gitignore`d files. On k3s the file becomes a `hostPath` volume of type `File` mounted at the container path — no `subPath`, which a single-file volume cannot resolve
- `require_clean`: Abort the deploy when the build context has uncommitted tracked changes (default: `false`, which warns). Inherits from root
- `pre_deploy`: Shell commands run locally in the build context before the sync, in order. A non-zero exit aborts the deploy. Runs before the `require_clean` check. Inherits from root
- `post_deploy`: Shell commands run locally in the build context after the service has started/rolled out, in order. Runs for pre-built services too. A non-zero exit fails the command (exit 1) although the service is live. Inherits from root
- `healthcheck`: Health check configuration (exactly one of `cmd` / `exec`)
  - `cmd`: Shell command, rendered as `["CMD","sh","-c",cmd]` on compose and as a `sh -c` exec probe on k3s
  - `exec`: Array form, rendered as `["CMD",arg0,arg1,...]` on compose and as the probe's `exec.command` **verbatim** on k3s — no shell wrapper. Use for scratch/distroless images with no shell
  - `interval`: Check interval (e.g., `30s`)
  - `timeout`: Command timeout (e.g., `10s`)
  - `retries`: Number of retries before unhealthy

**Root-level fields:**
- `server`: SSH server name (from `~/.ssh/config`)
- `stack`: Default stack path for all services
- `require_clean`: Default for all services
- `pre_deploy`: Default for all services
- `post_deploy`: Default for all services

## Commands

### Initialize
```bash
ssd init                      # Interactive mode
ssd init -s myserver          # Non-interactive with flags
```

**Flags:**
- `-s, --server` - SSH host name (required in non-interactive mode)
- `--stack` - Stack path (e.g., `/dockge/stacks/myapp`)
- `--service` - Service name (default: `app`)
- `-d, --domain` - Domain for Traefik routing
- `--path` - Path prefix for routing (e.g., `/api`)
- `-p, --port` - Container port
- `-f, --force` - Overwrite existing `ssd.yaml`

### Deployment
```bash
ssd deploy|up|update [svc...] # Deploy named services, or all if omitted
ssd down [service]            # Stop services (or all if omitted)
ssd rm [service]              # Permanently remove services (or entire stack)
ssd restart <service>         # Restart without rebuilding
ssd rollback <service>        # Rollback to previous version
ssd status|ps [service]       # What's running (whole stack, or one service)
ssd logs <service> [-f]       # View logs, -f to follow
ssd scale <service> <count>   # Live-scale a service (does not edit ssd.yaml)
```

`ssd status` (alias `ssd ps`) prints one row per running instance, identical
across runtimes:

```
arcline on hl-master

SERVICE     STATUS             UPTIME  VERSION  PORTS
backend     running            25m     7        8092→8090
bytebucket  running            25m     0.10.0   9000→9000
kb          running (healthy)  7m      8        8102→8100
web         exited             -       8        -
```

The PORTS column is omitted when nothing publishes a port — the norm on k3s,
where traffic arrives through the Ingress.

### Replicas & scaling

Set a persistent replica count in ssd.yaml:

```yaml
services:
  web:
    deploy:
      replicas: 3    # default 1
```

- **k3s**: written to Deployment `spec.replicas` and applied on deploy.
- **compose**: written to `services.<svc>.deploy.replicas`. Docker
  Compose v2 honors this in non-swarm mode only when deploying with
  `docker compose --compatibility`. ssd does NOT add this flag;
  document it in your own deploy wrapper if you need >1 replica
  persisted across restarts. For ephemeral scaling, use `ssd scale`.

Live-scale without editing ssd.yaml (matches `kubectl scale`):

```bash
ssd scale web 3
ssd scale worker 0    # scale down to zero
```

**Deploy behavior:**
- `deploy`, `up`, and `update` are aliases
- With no argument, deploys all services; images build alphabetically, then
  services start in **dependency order** (`depends_on`). A recreate start does
  not guarantee readiness before the next service starts
- With one or more service names (`ssd update web,api`), deploys only those
  services. Unselected direct and transitive dependencies must satisfy their
  conditions before builds. Compose rechecks explicit healthy and completed
  conditions at start for both strategies.
  Compose requires ordinary dependencies to be running, every container on a
  `service_healthy` edge to be running and healthy, and exited containers on a
  `service_completed_successfully` edge to have an explicit zero exit code.
  Starting health checks can take up to two minutes. K3s checks the Running phase.
  Missing dependencies or failed checks stop the deploy. Name dependencies
  explicitly or deploy all services to bring them up
- Compose recreate uses `--no-deps`. Compose rollout uses a temporary override
  to isolate the target and verifies the resolved target before rollout
- The full manifest is regenerated for every deploy. A failure to read an
  existing manifest or preserve a safe image version for an existing built
  sibling stops the deploy. A first deploy can initialize the manifest. Select
  all locally built services when creating a missing stack
- Configured environment files are still uploaded for all services

### Configuration
```bash
ssd config                    # Show all services config
ssd config <service>          # Show specific service config
```

`ssd config` runs entirely locally. A service that fails validation is
reported as `error: …` under its name and the command exits 1, so it works as
a pre-deploy check.

### Environment Variables
```bash
ssd env <service> set KEY=VALUE      # Set environment variable
ssd env <service> list               # List all environment variables
ssd env <service> rm KEY             # Remove environment variable
```

**Note**: Environment variables are stored in `{service}.env` files in the stack directory on the server. For k3s, they are synced into a `{service}-env` ConfigMap on every deploy.

#### env_file (overwrite-on-deploy)

```yaml
services:
  web:
    env_file: ./.env    # local path, relative to project root
```

When `env_file` is set, the local file is uploaded to
`{stack}/{service}.env` (mode 600) on every deploy. This **overwrites**
any values set via `ssd env set`. To manage env vars via CLI only, remove
`env_file` from ssd.yaml first.

### Secrets (k3s only)
```bash
ssd secret <service> set KEY=VALUE   # Set or update a secret
ssd secret <service> list            # List secret names (never the values)
ssd secret <service> rm KEY          # Remove a secret
```

Stored as a `{service}-secret` K8s Secret and injected into the pod as env
vars alongside the ConfigMap vars.

Secrets work **before the first deploy**, which is what makes
`build_secrets: ${secret:KEY}` usable: `set` creates the namespace and the
Secret when they are missing, and `list` prints
`No secrets set for <svc> (stack not deployed yet: namespace "<ns>" does not
exist)` instead of failing. A real failure — unreachable server, broken
kubeconfig, RBAC — is still an error, and it names the namespace, the Secret,
and the remote stderr.

`list` prints key names only. Read a value with `kubectl` if you genuinely
need it; ssd will not put a credential in your scrollback.

### Server Provisioning
```bash
ssd provision                                         # Provision server from ssd.yaml
ssd provision --server myserver --email admin@x.com   # Explicit server and email
ssd provision check                                   # Verify server readiness
ssd provision check --server myserver                 # Check a specific server
```

Provisions the target server with:
- Docker and Docker Compose installation
- docker-rollout plugin for zero-downtime deploys
- Traefik reverse proxy with automatic HTTPS (Let's Encrypt), `--ping` endpoint, and Docker healthcheck
- `traefik_web` Docker network for service discovery

All steps are idempotent and safe to run multiple times.

`provision check` verifies that Docker, Docker Compose, docker-rollout, the traefik_web network, and Traefik are all present and running.

### Disk cleanup

ssd reclaims disk space on the server in two ways: automatically on deploy (tag retention, per-service) and manually via `ssd prune` (orphans, images, build cache, dangling).

**Per-deploy tag retention:**

```yaml
cleanup:
  retention: 2              # keep last N image tags (root default, applied to all services)

services:
  web:
    cleanup:
      retention: 5          # per-service override
```

- Default retention is **2** (current + rollback target).
- Minimum is **1**; `0` disables auto cleanup on deploy.
- Per-deploy cleanup is **warn-only** — it never fails a deploy.
- Automatic and manual tag cleanup skip deletion when the manifest cannot be
  read or the current version is nonpositive. Retention follows the disk
  manifest and does not establish the running pod image.

**Manual prune:**

```bash
ssd prune                  # Remove orphaned services (default, preserved)
ssd prune --images         # Remove old image tags beyond per-service retention
ssd prune --build-cache    # Prune build cache entries older than 168h
ssd prune --dangling       # Remove unreferenced images
ssd prune --all            # All of the above
ssd prune --keep N         # Override retention for --images/--all
ssd prune --dry-run        # Preview, combinable with any flag
```

Build cache pruning is opt-in only — never runs automatically on deploy. Threshold is 168h (7 days).

### Shell completion
```bash
ssd completion install                  # auto-detect $SHELL (bash, zsh, fish)
ssd completion install --shell zsh      # pick the shell explicitly
ssd completion bash > /path/to/ssd      # print script to stdout
```

Installed paths:
- bash: `~/.local/share/bash-completion/completions/ssd`
- zsh:  `~/.zsh/completions/_ssd` (add the directory to `fpath` in `.zshrc`
  before `compinit`)
- fish: `~/.config/fish/completions/ssd.fish` (auto-loaded by fish)

Completes top-level commands, sub-commands (`env`/`secret set|list|rm`,
`provision check`, `completion install`), common flags, and dynamically
lists services from your `ssd.yaml`.

### Other
```bash
ssd version              # Show version
ssd help                 # Show help
```

## How It Works

1. Reads `ssd.yaml` from current directory
2. SSHs into the configured server (uses `~/.ssh/config`)
3. Rsyncs code to a temp directory (excludes .git, node_modules, .next)
4. Builds Docker image on the server (or skips if using pre-built `image`)
5. Parses current version from compose.yaml, increments it
6. Recreates the service with `docker compose up -d --force-recreate`
7. Cleans up temp directory

## Requirements

- SSH access to target server (configured in `~/.ssh/config`)
- Docker and Docker Compose on the server
- A `compose.yaml` already set up in the stack directory
- rsync installed locally

## Development

```bash
# Clone and setup
git clone https://github.com/byteink/ssd.git
cd ssd
make setup    # Configures git hooks for linting

# Build and test
make build    # Build binary
make test     # Run unit tests
make lint     # Run linter

# Test tiers (development is strict red/green TDD across all tiers)
make test-integration  # Real SSH/Docker in throwaway containers (needs Docker)
make test-e2e          # Full deploy in an isolated docker-in-docker sandbox
make test-e2e-full     # Full-fidelity rollout deploy — run before a release
make test-all          # Unit + integration + full e2e (the release gate)
```

Host Docker runs the throwaway integration and docker-in-docker e2e sandboxes.
The SSH fixtures bind one ephemeral IPv4 loopback port. The e2e sandbox uses a
private Unix socket for its Docker daemon. `make test-all` runs unit, integration and full Compose rollout tests.
Run the fast recreate path with `make test-e2e` separately. Real K3s verification also runs separately in an isolated environment.
Full e2e logs the rollout plugin SHA-256. `TestE2E_TargetedDeployIsolation`
upgrades web with a backend env change and verifies the replacement web, unchanged backend, hook order, stopped dependency and invalid sibling tag.
The CLI test using fake SSH is separate. All release gate tests must pass before tagging.

Release from a clean checkout with `/dist/` ignored. Run `go mod tidy -diff`, `goreleaser check`, `make test-all` and `goreleaser release --snapshot --clean`.
Verify clean matching Git stamps on each binary. The stable release workflow verifies four published GitHub archive digests against local archives before updating existing `Formula/ssd.rb` using the tap token.

## Claude Code Skill

ssd ships with a [Claude Code](https://docs.anthropic.com/en/docs/claude-code) skill that lets Claude deploy and manage your services via the `/ssd` slash command.

### Setup

```bash
ssd skill
```

This symlinks the bundled skill directory into `~/.claude/skills/ssd`. Upgrade with `brew update && brew upgrade byteink/tap/ssd && ssd version`. Run `ssd skill` again if the symlink points to an older Cellar version.

### Usage

```
/ssd deploy web
/ssd status api
/ssd logs web -f
/ssd rollback api
```

Or ask Claude naturally and it will use `ssd` when appropriate.

## License

MIT

## Author

Built by [ByteInk](https://github.com/byteink)
