---
name: ssd
description: Deploy and manage services on remote servers using ssd (SSH Deploy). Supports Docker Compose and K3s runtimes. Use when the user asks to deploy, restart, rollback, check status, view logs, or configure services.
argument-hint: "[command] [service] [args...]"
---

`ssd` deploys containerized stacks to remote servers via SSH. Supports Docker Compose and K3s runtimes. No agents — just rsync, build on server, and restart.

## Commands

```
ssd deploy|up|update [svc...] # Deploy named services, or all if omitted
ssd down [service]            # Stop services (or all if omitted)
ssd rm [service]              # Permanently remove services (or entire stack)
ssd restart <service>         # Restart without rebuilding
ssd rollback <service>        # Rollback to previous version
ssd status|ps [service]       # What's running: state, uptime, version, ports
ssd logs <service> [-f]       # View/follow logs
ssd config [service]          # Show resolved config
ssd env <service> set K=V     # Set env var on server
ssd env <service> list        # List env vars
ssd env <service> rm KEY      # Remove env var
ssd secret <service> set K=V  # Set K8s secret (k3s only)
ssd secret <service> list     # List secret names, values never printed (k3s only)
ssd secret <service> rm KEY   # Remove secret (k3s only)
ssd prune                     # Remove orphaned services (default)
ssd prune --images            # Remove old image tags beyond retention
ssd prune --build-cache       # Prune build cache older than 168h
ssd prune --dangling          # Remove unreferenced images
ssd prune --all               # All of the above
ssd prune --keep N            # Override retention for --images/--all
ssd prune --dry-run           # Preview, combinable with any flag
ssd scale <service> <count>   # Live-scale a service (does not edit ssd.yaml)
ssd init [-s host] [-r runtime] [-d domain] [-p port]  # Generate config (.ssd/ssd.yaml on fresh projects)
ssd migrate                   # Move legacy ./ssd.yaml into .ssd/ssd.yaml
ssd provision [--server S] [--email E] [--runtime R]    # Provision server
ssd provision check [--server S] [--runtime R]          # Verify server readiness
```

### Global flags (every command)

```
--config <path>               # Explicit config file path
-e, --env <name>              # Apply overlay .ssd/ssd.<name>.yaml on top of base (deep-merge)
```

## Config layout

ssd resolves its config in this order (first match wins):

1. `--config <path>` — explicit override
2. `.ssd/ssd.yaml` — preferred layout, keeps repo root clean
3. `./ssd.yaml` — legacy, kept for back-compat

`ssd init` writes to `.ssd/ssd.yaml` and creates `.ssd/.gitignore`
(`.cache/`) on fresh projects. Existing projects with `./ssd.yaml`
keep using that path until the user runs `ssd migrate`.

When `--config` is not given, ssd warns on stderr if the project is
still on the legacy layout, or if both files exist.

### Environment overlays

Drop sibling files alongside the base config and select with `--env`:

```
.ssd/
├── ssd.yaml          # base / shared
├── ssd.dev.yaml      # ssd deploy -e dev
└── ssd.prod.yaml     # ssd deploy -e prod
```

Overlays are deep-merged onto the base — only the keys you set in
the overlay override, everything else inherits.

## Config (ssd.yaml)

Read the resolved config (`.ssd/ssd.yaml` or `./ssd.yaml`) before
running commands. Key structure:

```yaml
runtime: k3s                  # "compose" (default) or "k3s"
server: myserver              # SSH host from ~/.ssh/config
stack: /stacks/myapp          # Stack dir on server (default: /stacks/{name})
deploy:
  strategy: rollout           # "rollout" (zero-downtime) or "recreate" (brief downtime)

services:
  web:
    name: myapp-web           # Defaults to service key
    context: ./apps/web       # Build context (default: .)
    dockerfile: ./Dockerfile  # Dockerfile path, RELATIVE TO context (not the repo root)
    target: production        # Multi-stage build target
    build_args:               # --build-arg KEY=VALUE at build time
      BUILD_CHANNEL: stable                              # literal
      MAXMIND_LICENSE_KEY: ${secret:MAXMIND_LICENSE_KEY} # k3s Secret (compose: {svc}.env)
      API_URL: ${env:API_URL}                            # {svc}.env
                              # Missing/empty reference aborts the deploy before the build.
                              # Resolved values are never printed, logged, or shown by `ssd config`.
                              # Not valid with `image:`. RECORDED IN IMAGE HISTORY.
    build_secrets:            # same shape, delivered as BuildKit --secret mounts
      MAXMIND_LICENSE_KEY: ${secret:MAXMIND_LICENSE_KEY}
                              # Dockerfile reads it via:
                              #   RUN --mount=type=secret,id=MAXMIND_LICENSE_KEY \
                              #       ... "$(cat /run/secrets/MAXMIND_LICENSE_KEY)"
                              # Never enters a layer or image history. Use for credentials.
                              # A key cannot appear in both build_args and build_secrets.
    image: nginx:latest       # Pre-built image (skips build)
    domain: example.com       # Traefik routing (single)
    domains: [a.com, b.com]   # Traefik routing (multi, mutually exclusive with domain)
    redirect_to: a.com        # Redirect other domains to this one
    path: /api                # Path prefix routing
    https: true               # Default true
    port: 3000                # Container port, default 80
    ports: ["3000:3000"]      # [ip:]host:container port mappings (optional)
    depends_on: [db, redis]   # Or map with conditions (service_healthy, service_started)
    env_file: ./.env          # Upload local .env to {stack}/{service}.env on every deploy (mode 600)
                              # OVERWRITES values set via `ssd env set`. Remove to manage vars via CLI only.
    require_clean: true       # Abort if the build context has uncommitted TRACKED changes
                              # (default false = warn). Deploys ship `git archive HEAD`.
    pre_deploy:               # Shell commands run LOCALLY in the context, in order, before
      - make gen              # the sync. Non-zero exit aborts. Runs BEFORE require_clean.
    post_deploy:              # Shell commands run LOCALLY in the context, in order, AFTER the
      - sh purge.sh           # start/rollout succeeded (CDN purge, smoke test). Runs for image:
                              # services too. Non-zero exit = exit 1, but the service IS live.
    files:
      ./config.yaml: /app/config.yaml  # Local file -> container path (works with .gitignored files)
    volumes:
      pg-data: /var/lib/postgresql/data
    healthcheck:
      cmd: "curl -f http://localhost:3000/health || exit 1"
      interval: 30s
      timeout: 10s
      retries: 3
    deploy:
      strategy: recreate      # Per-service override
      replicas: 3             # default 1 (compose: requires `docker compose --compatibility`)
```

Root-level `server`, `stack`, `deploy.strategy`, `require_clean`, `pre_deploy`, and `post_deploy` are inherited by all services.
Traefik is only included when a service has `domain` or `domains` set. Services without domains can use `ports` for host access (Tailscale, Cloudflare tunnels).

Targeted deploys use only the named services. Required unselected dependencies
must satisfy their conditions before builds, including transitive dependencies.
Compose rechecks explicit healthy and completed conditions at start for both
strategies. Compose requires ordinary
dependencies to be running, all containers on a `service_healthy` edge to be
running and healthy, and exited containers on a `service_completed_successfully`
edge to have an explicit zero exit code. Starting health checks can take up to two
minutes. K3s checks the Running phase. If a dependency is missing or its check
fails, name it explicitly or deploy all services to bring it up.
Compose recreate uses `--no-deps`; rollout verifies an isolated temporary
override before invoking the plugin. The full
manifest is regenerated, and an unreadable existing manifest or an unsafe image
version for an existing built sibling stops the deploy. A first deploy can
initialize the manifest. Configured environment files are uploaded for all
services.

## Workflow

1. Read the resolved config (`.ssd/ssd.yaml` first, falling back to `./ssd.yaml`) to understand what services exist
2. Run the appropriate `ssd` command
3. If deploying, confirm which service(s) unless the user was specific
4. Check output for errors; on failure suggest `ssd logs <service> -f`
5. If you see the "using legacy ./ssd.yaml" warning, suggest `ssd migrate` to the user

If `$ARGUMENTS` is provided, run: `ssd $ARGUMENTS`
