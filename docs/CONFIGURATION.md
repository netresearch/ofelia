# Ofelia Configuration Guide

## Configuration Methods

Ofelia supports multiple configuration methods that can be used independently or combined:

1. **INI Configuration File** (Traditional, static configuration)
2. **Docker Labels** (Dynamic, container-specific configuration)
3. **Environment Variables** (Override specific settings)
4. **Command-line Flags** (Runtime overrides)

## Configuration Precedence

**Daemon/global settings** are evaluated in the following order (highest to lowest priority):

1. Command-line flags
2. Environment variables
3. INI configuration file
4. Docker labels

**Job state** uses a separate precedence — for jobs with the same name across sources:

1. **API state file** (`--state-file`) — highest; persisted API/UI mutations are authoritative for their own job names
2. Docker labels
3. INI configuration file

Disable flags from the state file apply on top regardless of where the underlying job came from, so an INI/label job paused via the UI stays paused after restart.

A running daemon keeps a job disabled when a config reload replaces it: a changed INI or label definition, or an INI job taking over a same-named label job, comes back paused, without running first, even with `run-on-startup`. If the scheduler rejects the new definition, for example for an invalid schedule, the previous definition keeps running (or stays paused), the error is logged, and the health check reports the job as not scheduled until a later reload brings a definition the scheduler accepts or takes the change back. An INI job that would take over a same-named label job and that the scheduler rejects still replaces the label job, so nothing runs under the name. This holds with or without a state file.

## State File (`--state-file`)

When the daemon runs with `--state-file=/path/to/state.json` (or `OFELIA_STATE_FILE=...`), Ofelia persists API-mutated state to disk so changes survive restarts ([#593](https://github.com/lufox-digital/ofelia/issues/593)):

- **Jobs created/updated via `POST /api/jobs/create` or `/api/jobs/update`** are recorded on each successful call and reapplied on the next daemon boot
- **Disable flags** (`POST /api/jobs/disable` / `/enable`) are persisted regardless of the job's origin — operators can pause an INI-defined job from the UI and the pause survives restart
- **Schedule records** of Compose jobs with `missed_fires: one` or `concurrency: queue` ([catch-up and the queue](jobs.md#missed-fires-and-the-queue)). They are written as the jobs fire; records of jobs that no longer exist are removed when the configuration loads, except for jobs of a project that is currently rejected

**Lifecycle**:

1. Boot loads INI + scans Docker labels (unchanged)
2. State file loads last; persisted API-origin jobs shadow same-named INI/label jobs
3. Persisted disable flags are applied to whatever jobs ended up in the scheduler

**Delete semantics**:

- `POST /api/jobs/delete` is **only** allowed against API-origin jobs; INI/Docker-label jobs return 403 with a message naming the origin so operators know which source file to edit. (Pre-fix this handler silently removed any job from memory until the next reload — a sharp edge that #593 tightens.)
- To suppress an INI/label job temporarily, use `POST /api/jobs/disable` instead — that *does* persist across restart.
- Deleting an API job that had taken the name of an INI or label job registers that job again at once. A pause of the deleted job carries over, as the persisted pause does after a restart.

**On-disk format** (JSON, atomic tmp+rename, schema-versioned):

```json
{
  "version": 1,
  "jobs": {
    "backup-db": {
      "type": "run",
      "schedule": "@daily",
      "image": "postgres:15",
      "command": "pg_dump mydb"
    }
  },
  "disabled": ["paused-job"],
  "schedules": {
    "shop.backup": {
      "revision": "3f2a9c1b7e04",
      "activated": "2026-10-20T08:00:00Z",
      "cursor": "2026-10-25T00:00:00Z",
      "dispatch": {
        "scheduled": "2026-10-25T00:00:00Z",
        "trigger": "scheduled",
        "execution": "5d1626707da0",
        "state": "ended",
        "outcome": "success"
      }
    }
  }
}
```

An older Ofelia refuses a file with a `schedules` section, because it rejects fields it does not know. Remove the section before downgrading.

**Operator workflow** (typical):

```yaml
services:
  ofelia:
    image: ghcr.io/netresearch/ofelia:latest
    command: daemon --config=/etc/ofelia/config.ini --state-file=/var/lib/ofelia/state.json
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - ./config.ini:/etc/ofelia/config.ini:ro
      - ofelia-state:/var/lib/ofelia    # mount-mapped so the file survives container recycle
volumes:
  ofelia-state:
```

**Empty path = disabled** (the default) preserves the pre-#593 behavior.

### Hybrid Configuration (INI + Docker Labels)

A common pattern is using INI configuration for global settings (like email credentials) while using Docker labels for job definitions. This keeps sensitive credentials out of container metadata and allows dynamic job discovery.

**Example Setup**:

1. **Create INI config with global settings only** (`/etc/ofelia/config.ini`):

```ini
[global]
# Email notification settings (credentials hidden from labels)
smtp-host = smtp.gmail.com
smtp-port = 587
smtp-user = notifications@example.com
smtp-password = ${SMTP_PASSWORD}
email-from = notifications@example.com
email-to = admin@example.com

# Slack notifications
slack-webhook = https://hooks.slack.com/services/XXX/YYY/ZZZ
slack-only-on-error = true

# Output settings
save-folder = /var/log/ofelia
save-only-on-error = true

# No job definitions in INI - jobs come from Docker labels
```

2. **Docker Compose with config volume and labels** (`docker-compose.yml`):

```yaml
version: '3.8'
services:
  ofelia:
    image: ghcr.io/netresearch/ofelia:latest
    command: daemon --config=/etc/ofelia/config.ini
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - ./config.ini:/etc/ofelia/config.ini:ro
      - ./logs:/var/log/ofelia
    environment:
      - SMTP_PASSWORD=${SMTP_PASSWORD}  # Injected from .env file

  database:
    image: postgres:15
    labels:
      ofelia.enabled: "true"
      # Jobs inherit email settings from INI [global] section
      ofelia.job-exec.backup.schedule: "@daily"
      ofelia.job-exec.backup.command: "pg_dump -U postgres mydb > /backup/db.sql"
      ofelia.job-exec.backup.email-to: "dba@example.com"  # Override recipient
```

**How It Works**:
- Ofelia always reads the config file first (defaults to `/etc/ofelia/config.ini`)
- Global settings (email, slack, save options) are loaded from INI
- Docker labels provide job definitions dynamically
- Jobs inherit global notification settings unless explicitly overridden
- If a job is defined in both INI and labels with the same name, the INI version takes precedence

**Benefits**:
- Credentials stay in config files, not exposed in `docker inspect`
- Jobs can be added/removed by updating container labels
- Global settings centralized in one place
- Environment variable substitution for secrets (`${SMTP_PASSWORD}`)

> [!NOTE]
> Please check the `Include stopped containers` documentation below if you are using `--docker-include-stopped` flag.

### Labels-Only Configuration (No INI File)

Ofelia can run entirely without an INI configuration file, using only Docker labels and environment variables. This is ideal for simple setups, Kubernetes environments, or when you want all configuration in one place.

**When the INI file is missing or unreadable, Ofelia**:
- Logs a warning but continues running
- Creates an empty internal configuration
- Relies entirely on Docker labels for job definitions
- Uses environment variables for daemon settings

**Example: Pure Docker Labels Setup**

```yaml
version: '3.8'
services:
  ofelia:
    image: ghcr.io/netresearch/ofelia:latest
    command: daemon --docker-events
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
    environment:
      # Daemon settings via environment variables
      - OFELIA_LOG_LEVEL=info
      - OFELIA_ENABLE_WEB=true
      - OFELIA_WEB_ADDRESS=:8081
    labels:
      # Mark this as the Ofelia service container
      ofelia.service: "true"
      ofelia.enabled: "true"
      # Global settings via labels (on Ofelia container with ofelia.service=true)
      ofelia.slack-webhook: "https://hooks.slack.com/services/XXX/YYY/ZZZ"
      ofelia.slack-only-on-error: "true"
      # Webhook notifications (recommended over deprecated slack-webhook)
      ofelia.webhook.slack.preset: "slack"
      ofelia.webhook.slack.id: "T00000000/B00000000000"
      ofelia.webhook.slack.secret: "XXXXXXXXXXXXXXXXXXXXXXXX"
      ofelia.webhook.slack.trigger: "error"
      ofelia.webhook-webhooks: "slack"
      # job-run can be defined on Ofelia container
      ofelia.job-run.cleanup.schedule: "@daily"
      ofelia.job-run.cleanup.image: "alpine:latest"
      ofelia.job-run.cleanup.command: "echo 'Daily cleanup'"
      ofelia.job-run.cleanup.delete: "true"
    ports:
      - "8081:8081"

  app:
    image: myapp:latest
    labels:
      ofelia.enabled: "true"
      # job-exec defined on target container
      ofelia.job-exec.health.schedule: "*/5 * * * *"
      ofelia.job-exec.health.command: "curl -f http://localhost:8080/health"
```

**Key Points**:

| Setting Type | Configuration Method | Notes |
|--------------|---------------------|-------|
| Daemon options | Environment variables | `OFELIA_*` prefix |
| Global notifications | Labels on Ofelia container | Requires `ofelia.service=true` |
| job-exec | Labels on target container | Container auto-detected |
| job-run, job-local, job-service-run | Labels on Ofelia container | Requires `ofelia.service=true` |
| Webhook definitions | Labels on Ofelia container | Requires `ofelia.service=true` |

**Available Environment Variables**:

| Variable | Description | Default |
|----------|-------------|---------|
| `OFELIA_CONFIG` | Config file path | `/etc/ofelia/config.ini` |
| `OFELIA_LOG_LEVEL` | Logging level (DEBUG, INFO, WARNING, ERROR) | INFO |
| `OFELIA_DOCKER_FILTER` | Docker container filter | (none) |
| `OFELIA_POLL_INTERVAL` | Deprecated legacy poll interval (affects config and container polling) | (unset) |
| `OFELIA_DOCKER_EVENTS` | Use Docker events instead of polling | true |
| `OFELIA_DOCKER_NO_POLL` | Disable Docker polling | false |
| `OFELIA_DOCKER_INCLUDE_STOPPED` | Include stopped containers when reading Docker labels (only for job-run) | false |
| `OFELIA_ENABLE_WEB` | Enable web UI | false |
| `OFELIA_WEB_ADDRESS` | Web UI bind address | :8081 |
| `OFELIA_WEB_AUTH_ENABLED` | Enable web UI authentication | false |
| `OFELIA_WEB_USERNAME` | Web UI username | (none) |
| `OFELIA_WEB_PASSWORD_HASH` | bcrypt hash of password | (none) |
| `OFELIA_WEB_SECRET_KEY` | Currently has no effect: sessions are kept in memory and end when the daemon restarts | (none) |
| `OFELIA_WEB_TOKEN_EXPIRY` | Token expiry in hours | 24 |
| `OFELIA_WEB_MAX_LOGIN_ATTEMPTS` | Max login attempts per minute | 5 |
| `OFELIA_WEB_TRUSTED_PROXIES` | Comma-separated CIDRs or IPs of every reverse proxy in front of Ofelia | (none; loopback is always trusted) |
| `OFELIA_ENABLE_PPROF` | Enable pprof profiling | false |
| `OFELIA_PPROF_ADDRESS` | pprof bind address | 127.0.0.1:8080 |
| `OFELIA_STATE_FILE` | JSON file persisting API-mutated jobs and disable flags across restarts (#593) | (none, disabled) |
| `OFELIA_UI_DEV_DIR` | Serve the web UI from this directory instead of the embedded assets, re-parsing templates on every request. Development only; leave unset in production | (none, embedded assets) |

**Limitations of Labels-Only Configuration**:
- No environment variable substitution in label values (`${VAR}` won't expand)
- Sensitive values (passwords, API keys) visible in `docker inspect`
- Global notification settings require `ofelia.service=true` on Ofelia container
- Per-job SMTP credentials not recommended (use INI for credentials)

**When to Use Labels-Only**:
- Simple setups without email notifications
- Slack-only notifications (webhook URL is less sensitive)
- Development and testing environments
- When all configuration should be in docker-compose.yml

**When to Use Hybrid (INI + Labels)**:
- Production environments with email notifications
- When credentials must be protected
- When you need environment variable substitution for secrets

#### Include stopped containers (OFELIA_DOCKER_INCLUDE_STOPPED, --docker-include-stopped)

You can enable `include-stopped` via the env var **`OFELIA_DOCKER_INCLUDE_STOPPED`**, the flag **`--docker-include-stopped`**, or in config under `[docker]` as **`include-stopped = true`**. Default is `false`.

**Purpose**

- **Job-run on stopped containers:** This option is for running **job-run** jobs whose Ofelia labels are defined on **stopped** containers (e.g. scheduled backup, configure or migrate tasks on containers that stops after executing a task). Other job types (job-exec, job-local, job-service-run, job-compose) from stopped containers are ignored; only job-run labels are parsed on stopped containers.
- **Decentralization:** Each service can own its job-run definitions via Docker labels on its own container instead of configuring them only on the Ofelia service container.

**Behaviour**

- When `include-stopped` is true, Ofelia searches for job-run labels across **all** matching containers (running and stopped). Stopped containers are included in the label scan.
- Only one definition per job-run **name** is kept. Definitions from **running** containers take precedence over definitions from stopped containers.

**Recommendations**

- Set up **container pruning** (or a clear lifecycle for stopped containers) so that old stopped containers with Ofelia labels do not accumulate and are not used unintentionally.
- Avoid defining the same job-run name on multiple stopped containers if you need a predictable result.
- Prefer specifying a **Docker filter** (`--docker-filter` or `[docker]` `filters`) to limit which containers Ofelia inspects; this reduces the set of running and stopped containers considered.

#### Retry the Docker connection at startup (OFELIA_DOCKER_STARTUP_RETRY_*, --docker-startup-retry-*)

Ofelia pings Docker once at startup and exits when that ping fails. On a TCP-based Docker host — a socket proxy, a remote daemon, Docker-in-Docker — the daemon is often not reachable yet in the first seconds after the stack comes up, and Ofelia exits before it becomes reachable ([#522](https://github.com/lufox-digital/ofelia/issues/522)).

Two settings make it wait instead. Both are available as an environment variable, a flag, and a key under `[docker]`:

| Setting | Env var | Flag | `[docker]` key | Default |
|---|---|---|---|---|
| Extra attempts | `OFELIA_DOCKER_STARTUP_RETRY_COUNT` | `--docker-startup-retry-count` | `startup-retry-count` | `0` |
| Base interval | `OFELIA_DOCKER_STARTUP_RETRY_INTERVAL` | `--docker-startup-retry-interval` | `startup-retry-interval` | `1s` |

**Behaviour**

- The count is **extra attempts beyond the initial ping**, so the total budget is `count + 1`. The default `0` keeps the original behaviour of a single ping.
- Backoff is exponential: the wait before attempt *n* is `interval × 2^(n-1)`. With the count at `5` and the default interval that is 1s → 2s → 4s → 8s → 16s — 31s of sleeping.
- Each individual attempt is additionally bounded by a 10s ping timeout, so a wedged daemon cannot hang startup. Those timeouts are not part of the 31s: if all six pings run into them, startup takes about 91s before it gives up.
- Accepted ranges are `0`–`20` for the count and `0`–`5m` for the interval; a larger interval is rejected when the configuration is validated, not silently reduced. An interval of `0` retries immediately, without sleeping between attempts.
- The 5-minute cap applies to each *computed* backoff step, which the exponent can push past the interval itself — with `1m` and a count of `20`, the later waits sit at the cap rather than doubling on.
- Each failed attempt that still has a retry left is logged at `WARN` with the wait before the next one; the final failure becomes the startup error instead. Connecting after one or more retries logs how many it took at `INFO`.

**Example**

```ini
[docker]
startup-retry-count = 5
startup-retry-interval = 1s
```

```bash
ofelia daemon --docker-startup-retry-count=5 --docker-startup-retry-interval=1s
```

**Recommendations**

- Prefer `depends_on` with `condition: service_healthy` in Docker Compose where you control the stack; it removes the wait entirely rather than absorbing it.
- Reach for these settings when the ordering is not yours to control — an external socket proxy, a remote daemon, a host that restarts both at once.

## INI Configuration

### Environment Variable Substitution

INI config files support `${VAR}` syntax for environment variable substitution. Variables are resolved before the INI file is parsed.

| Syntax | Behavior |
|---|---|
| `${VAR}` | Replaced with env value if defined and non-empty; kept as literal `${VAR}` if undefined |
| `${VAR:-default}` | Replaced with env value if defined and non-empty; uses `default` if undefined or empty |

```ini
[global]
smtp-host = ${SMTP_HOST:-mail.example.com}
smtp-password = ${SMTP_PASS}

[job-run "backup"]
schedule = @daily
image = ${BACKUP_IMAGE:-postgres:15}
command = pg_dump ${DB_NAME:-mydb}
```

**Notes:**
- Only `${VAR}` syntax is supported — `$VAR` without braces is **not** substituted, keeping cron expressions and shell commands safe.
- Substitution happens in **all** config values, including `command`. If your command uses `${VAR}` shell syntax, Ofelia will substitute it before the shell sees it. Use `$VAR` (without braces) in commands if you want shell expansion instead of Ofelia expansion.
- Undefined variables without a default stay as the literal string `${VAR}`, making typos visible in logs.
- Defaults can contain special characters including colons (`${IMG:-nginx:1.25-alpine}`) but not closing braces (`}`).

> **Tip:** If you need advanced substitution features (error on undefined, conditional replacement), use Docker Compose's own variable substitution to set environment variables on the Ofelia container, then reference those variables in the INI config:
>
> ```yaml
> # compose.yml — Compose handles validation
> services:
>   ofelia:
>     environment:
>       - SMTP_PASS=${SMTP_PASS:?SMTP_PASS must be set}
>       - DB_HOST=${DB_HOST:-localhost}
> ```
>
> ```ini
> # ofelia.ini — Ofelia handles simple substitution
> smtp-password = ${SMTP_PASS}
> ```

### Basic Structure

```ini no-validate
[global]
# Global configuration options

[job-TYPE "NAME"]
# Job-specific configuration
# TYPE: exec, run, local, service-run, compose
#       (so the sections are [job-exec], [job-run], [job-local],
#        [job-service-run] and [job-compose])
# NAME: Unique job identifier

[compose-project "NAME"]
# Registers a Compose project; its scheduled jobs become jobs named NAME.<job>
```

A `#` or `;` starts a comment at the start of a line, or after a space inside
a value: `schedule = @daily # once a day` is `@daily`. Without a space before
it, the character belongs to the value, so `schedule = 0 12 * * FRI#3` keeps the
nth-weekday syntax and `command = echo a;echo b` keeps the second command.
Only a space counts: after a tab, `#` and `;` belong to the value too. A
value that is only a comment, such as `log-level = # default`, is empty.

### Global Settings

```ini
[global]
# Docker Configuration
# The Docker daemon address comes from the DOCKER_HOST environment variable
# (default unix:///var/run/docker.sock) — there is no INI key for it.
# Event/polling settings (events, docker-poll-interval, ...) belong in the
# [docker] section — see "Docker label configurations" in the README.
allow-host-jobs-from-labels = false
default-user = nobody        # For job-exec, job-run and job-service-run; see "The default-user setting" below

# How label-defined job-exec names are scoped (see "Cross-Container Job
# References" below). Default `service` is collision-prone when one daemon
# watches several Compose projects that reuse a service name; use `container`,
# `container-service` or `project-service` to keep them distinct.
#   service           - {service}.{job} (default; falls back to container name)
#   container         - {container}.{job} (collision-safe per Docker daemon)
#   container-service - {container}.{service}.{job} (descriptive + collision-safe)
#   project-service   - {project}.{service}.{job} (distinct per Compose project;
#                       replicas of one scaled service share the name)
job-exec-label-scope = service

# Notification deduplication: suppress duplicate error notifications (Slack, email,
# save) for jobs that fail repeatedly with the same error. Set to 0 (default) to
# disable deduplication and emit every notification. Accepts any Go duration
# (`5m`, `1h`, `30s`).
notification-cooldown = 0

# How many jobs run at once, counted across every job of the daemon (default 10).
# A job that is due while every slot is taken does not run: that run is skipped
# and recorded as a skipped run (job history, notifications, a Warn log line
# naming the job). A manual run through the web API or UI is refused with
# 409 Conflict instead. Compose jobs with missed_fires: one or
# concurrency: queue wait for a slot in both cases. Set it above the number of
# jobs that can be due at the same moment. INI-only: a container label cannot set it. Applied on reload.
max-concurrent-jobs = 10

# Notification Settings (deprecated Slack middleware - prefer the webhook system below)
slack-webhook = https://hooks.slack.com/services/XXX/YYY/ZZZ
slack-only-on-error = true

# Email Settings
email-from = ofelia@example.com
email-to = admin@example.com
smtp-host = smtp.gmail.com
smtp-port = 587
smtp-user = ofelia@example.com
smtp-password = ${SMTP_PASSWORD}  # Environment variable reference
# Skip TLS certificate verification when dialing the SMTP server. Default: false.
# WARNING: Disables MITM protection — only enable for test environments or when
# the SMTP server uses a private/internal CA that cannot be trusted system-wide.
# See docs/TROUBLESHOOTING.md for the security trade-off.
smtp-tls-skip-verify = false
# STARTTLS posture for the outbound SMTP dialer. Default: mandatory.
# Valid values:
#   mandatory     - Require STARTTLS; abort with an error if the server does not advertise it.
#                   This is the default and prevents silent cleartext fallback.
#   opportunistic - Use STARTTLS when offered, silently fall back to plaintext otherwise.
#                   Use only with a fully trusted network path (e.g. localhost relay).
#   none          - Disable STARTTLS entirely; messages and credentials sent in cleartext.
#                   Required for some test fixtures (MailHog); intentionally insecure.
# See docs/TROUBLESHOOTING.md for the rationale and the security trade-offs.
smtp-tls-policy = mandatory
# Put job output into the mail body instead of stdout.log/stderr.log attachments.
#   0 (or unset) - attachments (default)
#   N > 0        - last N lines of stdout and of stderr in the body, no log attachments
#   -1           - whole captured output in the body, no log attachments
# Output is HTML-escaped. Captured output is bounded by the output buffer, so
# -1 means "what the buffer holds"; a section that lost lines is marked "(truncated)".
mail-output-in-body = 0

# Output Settings
save-folder = /var/log/ofelia
save-only-on-error = false

# Web UI Settings
enable-web = true
# Bind to localhost by default to avoid exposing the web UI to untrusted networks.
# Change only when you have proper network access controls in place.
web-address = 127.0.0.1:8080

# Web UI Authentication (RECOMMENDED for production)
# WARNING: Disabling auth exposes /api/* endpoints including job creation/execution.
# If auth is disabled, ensure web-address is bound to localhost or a protected interface.
web-auth-enabled = true
web-username = admin
web-password-hash = $2a$12$...  # bcrypt hash - use 'ofelia hash-password' to generate
web-token-expiry = 24  # hours
web-max-login-attempts = 5
# Trusted proxy CIDRs (comma-separated). Only requests originating from these
# networks will have their X-Forwarded-For / X-Real-IP headers honored when
# determining the client IP for login rate-limiting and audit logs.
# X-Forwarded-For is read from the right: the client is the rightmost entry
# that is not itself a trusted proxy, so a client cannot choose its own IP by
# sending the header. Loopback is always trusted.
# List EVERY proxy stage between the client and Ofelia (e.g. a CDN in front of
# nginx: both the nginx network and the CDN's published address ranges). An
# untrusted stage in the middle becomes the "client", and all users behind it
# share one rate-limit budget (100 requests/minute; each open UI tab polls
# about 12 times a minute).
# Also settable as --web-trusted-proxies or OFELIA_WEB_TRUSTED_PROXIES.
# SECURITY: leave empty if Ofelia is exposed directly (no reverse proxy) — any
# entry here lets a request from that network spoof its source IP via headers.
# Set to your reverse proxy's network only (e.g. Docker bridge, k8s pod CIDR,
# load-balancer subnet). Accepts CIDRs ("172.17.0.0/16") or single IPs.
web-trusted-proxies = 172.17.0.0/16, 10.0.0.0/8

# Monitoring
enable-pprof = false
pprof-address = :6060

# Security
enable-strict-validation = false
```

#### The default-user setting

`default-user` supplies the user for `job-exec`, `job-run` and `job-service-run`
jobs that do not name one themselves, and for `exec` and `run` jobs created
through the web API or restored from the state file. Four spellings resolve to three
outcomes — an empty value and `default` mean the same thing:

| `[global] default-user` | A job without its own `user` runs as |
|---|---|
| absent | `nobody` — the built-in default |
| empty (`default-user =`) | the container's own default user |
| `default` | the container's own default user |
| any other value | that user |

A job can set `user` itself, and the empty value means something different at
that level — this is the easy mistake:

| A job's own `user` | Result |
|---|---|
| absent or empty | inherit whatever the table above resolves the global to |
| `default` | the container's own default user, whatever the global says |
| any other value | that user |

So an empty `user` on a job is "inherit", not "container default". Only
`user = default` bypasses the global.

**`default` is reserved for that meaning.** A container user literally named
`default` cannot be selected at either level, because the value is always read
as the sentinel ([#718](https://github.com/lufox-digital/ofelia/issues/718)).

For `[global] default-user` there is a second spelling that avoids the
collision — an empty value means the same thing — and it is the one to prefer.
A job's own `user` has no such alternative: empty means inherit, so `default`
is the only way to ask for the container's user there.

## Job Types

### ExecJob - Execute in Existing Container

Runs commands inside an already-running container.

```ini
[job-exec "database-backup"]
# Required
schedule = @midnight        # Cron expression or preset
container = postgres         # Container name or ID
command = pg_dump mydb > /backup/db.sql

# Optional
user = postgres             # User to run command as
environment = DB_NAME=mydb,BACKUP_RETENTION=7
tty = false                 # Allocate TTY
console-height = 24         # Initial pseudo-TTY rows (only honored when tty=true; #235)
console-width  = 80         # Initial pseudo-TTY columns

# Middleware Configuration
slack-webhook = https://hooks.slack.com/...
slack-only-on-error = true

email-to = dba@example.com
email-subject = Database Backup Report

save-folder = /logs/backups
save-only-on-error = false

no-overlap = true           # Prevent overlapping runs
```

### RunJob - Execute in New Container

Creates a new container for each job execution.

```ini
[job-run "data-processor"]
# Required
schedule = 0 */6 * * *      # Every 6 hours
image = myapp/processor:latest

# Optional
command = process-data --mode=batch
pull = always               # always, never, if-not-present
network = backend           # Docker network
user = 1000:1000           # UID:GID or username
hostname = processor-job

# Container Configuration
environment = ENV=production,LOG_LEVEL=info
volume = /data:/data:ro
volume = /output:/output:rw
working-dir = /app
max-runtime = 1h            # Abort the run after this long

# Cleanup
delete = true               # Delete container after execution
stop-signal = SIGINT        # Signal sent at stop time (#234); empty = image's STOPSIGNAL or SIGTERM
stop-timeout = 30s          # Grace period before SIGKILL in cleanupOnDeadline (#234); 0 = legacy 10s default
```

Ofelia does not set resource limits, capabilities, devices, DNS servers or
container labels on the containers it creates — there are no configuration keys
for them, and a key it does not recognize is ignored without a warning. Apply
those settings where the container is defined instead: in the image, in the
Compose service that ofelia execs into, or as daemon-wide defaults. See
[Security](SECURITY.md#resource-limits) for how to constrain a job's resources.

### LocalJob - Execute on Host

Runs commands directly on the host machine.

```ini
[job-local "system-cleanup"]
# Required
schedule = @daily
command = /usr/local/bin/cleanup.sh

# Optional
dir = /var/maintenance      # Working directory
environment = CLEANUP_DAYS=30,LOG_FILE=/var/log/cleanup.log

# Local jobs run as the user the ofelia process runs as; there is no way to
# switch user per job. Use a wrapper (su, sudo, setpriv) in the command if a
# job must run as someone else.
# Security Warning: LocalJobs run with host privileges
# Not available from Docker labels unless explicitly allowed
```

### ServiceJob - Docker Swarm Service

Deploys as a Docker Swarm service (requires Swarm mode).

```ini
[job-service-run "distributed-task"]
schedule = @hourly
image = myapp/worker:latest
command = run-distributed-task
network = swarm_network
environment = DB_HOST=postgres
environment = DB_PORT=5432
hostname = worker-1
dir = /opt/app
user = appuser
delete = true
max-runtime = 1h
```

### ComposeJob - Docker Compose Operations

Runs a command in a service of a Compose project, through the `docker compose` CLI.

```ini
[job-compose "nightly-cleanup"]
# Required
schedule = 0 4 * * *        # 4 AM daily
service = web               # Service (or Compose job) the command runs in

# Optional
command = php bin/cleanup.php   # Passed to the service; empty runs its default command
file = /opt/compose/myapp/compose.yml   # Compose file; default compose.yml
exec = false                # true runs `compose exec` instead of `compose run`
max-runtime = 1h            # run mode only; default [global] max-runtime
```

`file`, `service` and `exec` are the only compose-specific keys; `max-runtime`
works as for run jobs. The project
name and the working directory follow from the compose file's location, as they
do for the `docker compose` CLI.

When a `run`-mode execution is canceled or reaches its `max-runtime` (the job's
own value, else `[global] max-runtime`), Ofelia stops and removes the run
container it labeled with the execution ID; dependency services keep running.
`exec`-mode commands cannot be stopped from outside the container, so
`max-runtime` together with `exec = true` is ignored with a logged warning. See [jobs.md](jobs.md#cancellation-and-maximum-runtime)
for details, including which Docker endpoint the compose CLI uses.

### Compose Projects - Jobs Defined in Compose Files

A `[compose-project "NAME"]` section registers a Compose project. Every job in
its top-level `jobs:` section that has a schedule becomes an Ofelia job named
`NAME.<job>`; the workload stays defined in the Compose files.

```ini
[compose-project "shop"]
# Required, repeatable: merged in this order
file = /srv/shop/compose.yaml
file = /srv/shop/compose.jobs.yaml

# Optional
profile = scheduled-jobs        # repeatable; jobs behind other profiles are not scheduled
env-file = /srv/shop/.env.prod  # repeatable; replaces the default .env of the project directory
project-name = shop             # default: derived by Compose
project-directory = /srv/shop   # default: derived by Compose
```

Compose projects need the Compose CLI 5.6.0 or later (for example the
`-compose` image variant); Ofelia checks the version when it loads the
configuration. Only a subset of the Compose trigger model is accepted: a five-field `cron`,
`timezone`, `concurrency` and `missed_fires`. `missed_fires: one`, which is the
default, and `concurrency: queue` need a state file (`--state-file`), which keeps
a schedule record per job. With other settings, without a state file where one
is needed, or with a missing or older CLI, the project is rejected: Ofelia
logs an error that names the job and the setting, the flag or the version, and
schedules none of the project's jobs, while all other jobs keep running. The
section is INI-only. See [jobs.md](jobs.md#compose-projects) for the full table,
[catch-up and the queue](jobs.md#missed-fires-and-the-queue), and the profile
setup that keeps `docker compose up` working.

## Docker Labels Configuration

Configure jobs using container labels:

### Basic Label Format

```yaml
labels:
  # Enable Ofelia for this container
  ofelia.enabled: "true"
  
  # Job configuration: ofelia.JOB-TYPE.JOB-NAME.PROPERTY
  ofelia.job-exec.backup.schedule: "@midnight"
  ofelia.job-exec.backup.command: "backup.sh"
  ofelia.job-exec.backup.user: "root"
```

### Webhook Labels

Define named webhooks using Docker labels on the **service container** (`ofelia.service: "true"`):

```yaml
labels:
  ofelia.enabled: "true"
  ofelia.service: "true"

  # Define a webhook: ofelia.webhook.NAME.PROPERTY
  ofelia.webhook.slack-alerts.preset: slack
  ofelia.webhook.slack-alerts.id: "T00000000/B00000000000"
  ofelia.webhook.slack-alerts.secret: "XXXXXXXXXXXXXXXXXXXXXXXX"
  ofelia.webhook.slack-alerts.trigger: error

  # Global webhook keys exposed via labels. SSRF-sensitive globals
  # (allowed-hosts, allow-remote-presets, etc.) must be set in the INI
  # [global] section. See webhooks.md and #486.
  ofelia.webhook-webhooks: "slack-alerts"
  ofelia.webhook-preset-cache-ttl: "12h"
```

Assign webhooks to jobs on any container:

```yaml
labels:
  ofelia.enabled: "true"
  ofelia.job-exec.backup.schedule: "@daily"
  ofelia.job-exec.backup.command: "pg_dump mydb"
  ofelia.job-exec.backup.webhooks: "slack-alerts"
```

> See [Webhook Documentation](./webhooks.md) for all parameters and presets.

### Complete Example

```yaml
version: '3.8'
services:
  database:
    image: postgres:15
    labels:
      # Enable Ofelia
      ofelia.enabled: "true"
      
      # Backup job
      ofelia.job-exec.db-backup.schedule: "0 2 * * *"
      ofelia.job-exec.db-backup.command: "pg_dump -U postgres mydb > /backup/db.sql"
      ofelia.job-exec.db-backup.user: "postgres"
      ofelia.job-exec.db-backup.environment: "PGPASSWORD=secret"
      
      # Maintenance job
      ofelia.job-exec.db-vacuum.schedule: "@weekly"
      ofelia.job-exec.db-vacuum.command: "vacuumdb --all --analyze"
      
      # Health check job
      ofelia.job-exec.db-health.schedule: "@every 5m"
      ofelia.job-exec.db-health.command: "pg_isready -U postgres"
      ofelia.job-exec.db-health.slack-only-on-error: "true"
      
  app:
    image: myapp:latest
    labels:
      ofelia.enabled: "true"
      
      # Cache warming
      ofelia.job-exec.cache-warm.schedule: "0 */4 * * *"
      ofelia.job-exec.cache-warm.command: "php artisan cache:warm"
      
      # Queue processing
      ofelia.job-exec.queue-process.schedule: "@every 1m"
      ofelia.job-exec.queue-process.command: "php artisan queue:work --stop-when-empty"
```

### Global Settings in Docker Compose

Docker labels configure **jobs and webhooks**, but not global settings like logging or output storage. For global configuration in Docker Compose, use environment variables on the Ofelia container:

```yaml
version: '3.8'
services:
  ofelia:
    image: ghcr.io/netresearch/ofelia:latest
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - ./logs:/var/log/ofelia  # Mount for save-folder
    environment:
      # Logging Configuration
      - OFELIA_LOG_LEVEL=debug            # DEBUG, INFO, WARNING, ERROR

      # Docker Settings
      - OFELIA_DOCKER_EVENTS=true         # Use events instead of polling
      - OFELIA_POLL_INTERVAL=30s          # Poll interval for labels
      - OFELIA_DOCKER_FILTER=label=monitored=true  # Filter containers

      # Web UI
      - OFELIA_ENABLE_WEB=true
      - OFELIA_WEB_ADDRESS=:8080

      # Performance Profiling
      - OFELIA_ENABLE_PPROF=false
    labels:
      ofelia.enabled: "true"
      # Job-run labels go on Ofelia container
      ofelia.job-run.cleanup.schedule: "@daily"
      ofelia.job-run.cleanup.image: "alpine:latest"
      ofelia.job-run.cleanup.command: "rm -rf /tmp/*"
```

**Configuration by Method**:

| Setting Type | Docker Labels | Environment Variables | INI Config |
|--------------|---------------|----------------------|------------|
| Job schedules | ✅ Yes | ❌ No | ✅ Yes |
| Job commands | ✅ Yes | ❌ No | ✅ Yes |
| Log level | ❌ No | ✅ `OFELIA_LOG_LEVEL` | ✅ `log-level` |
| Save folder | ❌ No | ❌ No | ✅ `save-folder` |
| Save only on error | ❌ No | ❌ No | ✅ `save-only-on-error` |
| Docker host | ❌ No | ✅ `DOCKER_HOST` | ❌ No |
| Web UI | ❌ No | ✅ `OFELIA_ENABLE_WEB` | ✅ `enable-web` |
| Webhook definitions | ✅ `ofelia.webhook.NAME.*` | ❌ No | ✅ `[webhook "NAME"]` |
| Webhook assignment | ✅ `ofelia.job-*.NAME.webhooks` | ❌ No | ✅ `webhooks` in job section |

**Note**: For output capture (`save-folder`, `save-only-on-error`), use an INI configuration file. These settings require file system paths and are not available via environment variables or labels.

## Schedule Expressions

### Cron Format

Standard cron expressions with seconds (optional):

```
┌───────────── second (0-59) [OPTIONAL]
│ ┌───────────── minute (0-59)
│ │ ┌───────────── hour (0-23)
│ │ │ ┌───────────── day of month (1-31)
│ │ │ │ ┌───────────── month (1-12)
│ │ │ │ │ ┌───────────── day of week (0-7, 0 and 7 are Sunday)
│ │ │ │ │ │
│ │ │ │ │ │
* * * * * *
```

### Preset Schedules

```text
@yearly     # Run once a year (0 0 1 1 *)
@annually   # Same as @yearly
@monthly    # Run once a month (0 0 1 * *)
@weekly     # Run once a week (0 0 * * 0)
@daily      # Run once a day (0 0 * * *)
@midnight   # Same as @daily
@hourly     # Run once an hour (0 * * * *)
@every 5m   # Run every 5 minutes
@every 1h30m # Run every 1.5 hours
@triggered  # Only run when triggered (via on-success, on-failure, or RunJob)
@manual     # Alias for @triggered
@none       # Alias for @triggered
```

### Examples

```ini
# Every 15 minutes
schedule = */15 * * * *

# Monday to Friday at 9 AM
schedule = 0 9 * * 1-5

# First day of month at 2:30 AM
schedule = 30 2 1 * *

# Every 30 seconds
schedule = */30 * * * * *

# Complex: Every 2 hours between 8 AM and 6 PM on weekdays
schedule = 0 8-18/2 * * 1-5
```

## Environment Variables

Override configuration using environment variables:

```bash
# Global settings
OFELIA_DOCKER_HOST=tcp://docker:2376
OFELIA_DOCKER_POLL_INTERVAL=1m
OFELIA_SLACK_URL=https://hooks.slack.com/...
OFELIA_WEB_PASSWORD_HASH='$2a$12$...'

# Job-specific (format: OFELIA_JOB_TYPE_NAME_PROPERTY)
OFELIA_JOB_EXEC_BACKUP_SCHEDULE=@hourly
OFELIA_JOB_RUN_CLEANUP_IMAGE=alpine:3.18
```

## Command-line Flags

```bash
ofelia daemon \
  --config=/etc/ofelia/config.ini \
  --docker-poll-interval=30s \
  --docker-events \
  --enable-web \
  --web-address=:8080 \
  --enable-pprof \
  --pprof-address=:6060 \
  --log-level=debug
```

## Middleware Configuration

### Webhook Notifications (Recommended)

The new webhook notification system supports multiple services (Slack, Discord, Teams, Matrix, ntfy, Pushover, PagerDuty, Gotify) with named webhooks that can be assigned to specific jobs.

```ini
[global]
webhook-allow-remote-presets = false

[webhook "slack-alerts"]
preset = slack
id = T00000000/B00000000000
secret = XXXXXXXXXXXXXXXXXXXXXXXX
trigger = error

[webhook "discord-notify"]
preset = discord
id = 1234567890123456789
secret = abcdefghijklmnopqrstuvwxyz1234567890ABCDEF
trigger = always

[job-exec "important-task"]
schedule = @daily
container = worker
command = important-task.sh
webhooks = slack-alerts, discord-notify
```

> **See [Webhook Documentation](./webhooks.md)** for complete configuration options, all bundled presets, custom preset creation, and security considerations.

### Slack Notifications (Deprecated)

> **Note**: The `slack-webhook` option is deprecated. Please migrate to the new [webhook notification system](#webhook-notifications-recommended) which provides better flexibility, multiple service support, and per-job webhook assignment.

```ini
[job-exec "important-task"]
schedule = @daily
container = worker
command = important-task.sh

# Slack settings (DEPRECATED - use [webhook "name"] sections instead)
# Only slack-webhook and slack-only-on-error are accepted by the legacy
# middleware. For channel routing, mentions, custom username/avatar, etc.,
# migrate to the webhook notification system above (preset = slack).
slack-webhook = https://hooks.slack.com/services/XXX/YYY/ZZZ
slack-only-on-error = false
```

### Email Notifications

```ini
[job-exec "critical-job"]
schedule = @hourly
container = app
command = critical-check.sh

# Email settings
email-to = ops@example.com,alerts@example.com
email-subject = Critical Job Report
email-from = ofelia@example.com
mail-only-on-error = true
# Last 50 lines of stdout and stderr in the mail body instead of attachments
mail-output-in-body = 50
```

### Configuration Inheritance

Notification settings support inheritance from global to job-level configuration. When a job specifies only some notification settings, the missing values are automatically inherited from the `[global]` section.

**Inheritance Rules:**

| Setting Type | Inherited Fields | Notes |
|--------------|------------------|-------|
| **Email** | `smtp-host`, `smtp-port`, `smtp-user`, `smtp-password`, `email-from`, `email-to`, `email-subject`, `mail-only-on-error`, `mail-output-in-body` | SMTP connection details and behavior flags are inherited |
| **Slack** | `slack-webhook`, `slack-only-on-error` | Webhook URL and behavior flags are inherited |
| **Save** | `save-folder`, `save-only-on-error` | Save folder and behavior flags are inherited |

**Example: Partial Override**

```ini
[global]
# Define SMTP settings once
smtp-host = smtp.example.com
smtp-port = 587
smtp-user = notifications@example.com
smtp-password = ${SMTP_PASSWORD}
email-from = ofelia@example.com
email-to = ops@example.com

[job-exec "backup"]
schedule = @daily
container = postgres
command = pg_dump mydb > /backup/db.sql
# Only override error-only behavior - inherits all SMTP settings from global
mail-only-on-error = true

[job-exec "critical-check"]
schedule = @hourly
container = app
command = health-check.sh
# Override recipient - inherits SMTP settings from global
email-to = critical-alerts@example.com
```

**Important Notes:**

- Boolean fields (`mail-only-on-error`, `slack-only-on-error`, `save-only-on-error`) are fully inherited from global config and can be overridden per-job in both directions (global true + job false, or global false + job true)
- `mail-output-in-body` is inherited the same way: a job that sets `mail-output-in-body = 0` keeps the attachments even when `[global]` sets a value
- Job-level settings always take precedence over global settings when explicitly set
- To enable notifications for a job, at minimum specify `email-to` or `slack-webhook` at either global or job level

### Output Saving

```ini
[job-exec "data-export"]
schedule = @daily
container = exporter
command = export-data.sh

# Save output
save-folder = /var/log/ofelia/exports
save-only-on-error = false

# File/directory permissions for saved output (octal). Defaults are
# security-hardened: 0600 files (daemon-uid only) and 0750 folder. Widen them
# when a non-root operator or shared group must read the logs on the host.
# Accepts 0644, 0o644 or 644. Like save-folder, these are not in the global
# Docker-label allow-list, so a container cannot change the daemon-wide default.
# save-folder-mode applies only when Ofelia creates the folder; an existing
# folder keeps its current permissions (mkdir -p semantics).
save-mode = 0644          # default 0600
save-folder-mode = 0755   # default 0750

# History restoration on startup (set on the [global] section)
# - restore-history: enable/disable replaying saved executions on daemon start
#   (default: enabled when save-folder is set)
# - restore-history-max-age: only replay executions newer than this duration
#   (default: 24h)
restore-history = true
restore-history-max-age = 48h
```

### Overlap Prevention

```ini
[job-exec "long-running"]
schedule = */10 * * * *
container = worker
command = long-task.sh

# Prevent overlapping runs
no-overlap = true
```

## Job Dependencies

Ofelia supports job dependencies to create workflows where jobs can depend on other jobs, or trigger other jobs on success or failure.

### Dependency Configuration

Define job execution order and conditional triggers:

```ini
[job-exec "init-database"]
schedule = @daily
container = postgres
command = /scripts/init-db.sh

[job-exec "backup-database"]
schedule = @daily
container = postgres
command = /scripts/backup.sh
# Wait for init-database to complete first
depends-on = init-database

[job-exec "process-data"]
schedule = @daily
container = worker
command = /scripts/process.sh
# Multiple dependencies (use multiple lines)
depends-on = init-database
depends-on = backup-database
# Trigger these jobs on success
on-success = notify-complete
# Trigger these jobs on failure
on-failure = alert-ops

[job-exec "notify-complete"]
schedule = @triggered
container = notifier
command = /scripts/success-notify.sh

[job-exec "alert-ops"]
schedule = @triggered
container = notifier
command = /scripts/failure-alert.sh
```

> **Note**: Jobs triggered only via `on-success` or `on-failure` should use `@triggered` (or aliases `@manual`/`@none`).
> These jobs are registered but not scheduled in cron - they only run when triggered by another job or manually.

### Dependency Options

| Option | Description | Example |
|--------|-------------|---------|
| `depends-on` | Jobs that must complete successfully before this job runs | `depends-on = init-job` |
| `on-success` | Jobs to trigger when this job completes successfully | `on-success = cleanup-job` |
| `on-failure` | Jobs to trigger when this job fails | `on-failure = alert-job` |

### Docker Labels Syntax

```yaml
version: '3.8'
services:
  worker:
    image: myapp:latest
    labels:
      ofelia.enabled: "true"

      # Main processing job
      ofelia.job-exec.process.schedule: "@hourly"
      ofelia.job-exec.process.command: "process.sh"
      ofelia.job-exec.process.depends-on: "setup"
      ofelia.job-exec.process.on-success: "cleanup"
      ofelia.job-exec.process.on-failure: "alert"

      # Setup job (dependency)
      ofelia.job-exec.setup.schedule: "@hourly"
      ofelia.job-exec.setup.command: "setup.sh"

      # Cleanup job (triggered on success)
      ofelia.job-exec.cleanup.schedule: "@triggered"
      ofelia.job-exec.cleanup.command: "cleanup.sh"

      # Alert job (triggered on failure)
      ofelia.job-exec.alert.schedule: "@triggered"
      ofelia.job-exec.alert.command: "alert.sh"
```

### Cross-Container Job References (Docker Compose)

When using Docker Compose, jobs are automatically named using the **service name** from `docker-compose.yml`, not the generated container name. This enables intuitive cross-container job references:

```yaml
version: '3.8'
services:
  database:
    image: postgres:15
    labels:
      ofelia.enabled: "true"
      ofelia.job-exec.backup.schedule: "@daily"
      ofelia.job-exec.backup.command: "pg_dump -U postgres mydb"
      ofelia.job-exec.backup.on-success: "app.notify"  # Reference job on 'app' service

  app:
    image: myapp:latest
    labels:
      ofelia.enabled: "true"
      ofelia.job-exec.process.schedule: "@hourly"
      ofelia.job-exec.process.command: "process.sh"
      ofelia.job-exec.process.depends-on: "database.backup"  # Wait for database backup
      ofelia.job-exec.notify.schedule: "@triggered"
      ofelia.job-exec.notify.command: "notify.sh"
```

Jobs are named as `{service}.{job-name}`:
- `database.backup` - Backup job on the database service
- `app.process` - Process job on the app service
- `app.notify` - Notify job on the app service

For non-Compose containers (without the `com.docker.compose.service` label), the container name is used instead.

#### Collision-safe scoping for multi-project hosts (`job-exec-label-scope`)

The default `{service}.{job}` naming is **load-bearing** for the cross-container references above, but it is **not collision-safe** when one central Ofelia daemon watches several independent Compose projects that share a service name. Two stacks deployed from the same template — e.g. `acme-web` and `globex-web`, both with Compose service `web` and an identical `ofelia.job-exec.sync-news` label — both collapse to the single key `web.sync-news`. Only the first container (running → newest → name order) wins; the other stack's job is dropped (see [#734](https://github.com/lufox-digital/ofelia/issues/734)). Whenever this happens Ofelia logs a `job-exec name collision` **warning** naming both containers and this option, so a dropped job is never lost silently — but you still need to pick a collision-safe scope below to actually run both jobs.

The `[global]` option `job-exec-label-scope` controls how job-exec names are scoped:

| Value | Job name | Notes |
|-------|----------|-------|
| `service` (default) | `web.sync-news` | Compose service name (falls back to container name). Required for cross-container `depends-on`/`on-success` references. Collides across projects that reuse a service name. |
| `container` | `acme-web.sync-news` | Container name, which Docker guarantees unique per daemon. Collision-safe. |
| `container-service` | `acme-web.web.sync-news` | Container **and** service name — descriptive and collision-safe. Falls back to `{container}.{job}` for non-Compose containers. |
| `project-service` | `acme.web.sync-news` | Compose project **and** service name (`com.docker.compose.project`, `com.docker.compose.service`) — keeps projects that reuse a service name distinct and shows which project a job belongs to. Replicas of one scaled service share the name, so only one of them runs the job and Ofelia logs the collision warning. A container without both Compose labels is named as under `service`. |

```ini
[global]
# One daemon serving acme-web and globex-web (both Compose service "web"):
job-exec-label-scope = container
```

This is a **daemon-wide** setting configured in the Ofelia `[global]` section (INI), not via container labels — a single container must not redefine how every other container's jobs are named. When you switch away from `service`, update any cross-container `depends-on`/`on-success`/`on-failure` references to use the new scoped names (e.g. `acme-database.backup` instead of `database.backup`, or `acme.database.backup` under `project-service`).

### Important Notes

1. **Circular dependencies are detected** - Ofelia will reject configurations with circular dependency chains
2. **Dependencies must exist** - Referenced jobs must be defined in the configuration
3. **All job types supported** - Dependencies work across all job types (exec, run, local, service-run, compose)
4. **Multiple dependencies** - Use multiple `depends-on` lines in INI format to specify multiple dependencies
5. **Service name precedence** - Docker Compose service names take precedence over container names for job naming

## Security Considerations

### Restricting Host Jobs

```ini
[global]
# Restrict host-touching / privilege-escalating jobs defined via Docker labels:
# drops job-local, job-compose, and job-run/job-service-run with host mounts or
# volumes-from; strips privileged/env-file/env-from from any label job.
# Defense-in-depth for the label vector, not multi-tenant isolation — see docs/SECURITY.md.
allow-host-jobs-from-labels = false
```

### Web UI Authentication

Ofelia's web UI supports optional authentication to protect API endpoints:

```ini
[global]
# Enable authentication
web-auth-enabled = true
web-username = admin
web-password-hash = $2a$12$LQv3c1yqBWVHxkd0LHAkCOYz6TtxMQJqhN8/X4.F3V7Y8GdDmz7hG

# Token configuration
web-token-expiry = 24               # Hours
web-max-login-attempts = 5          # Per minute per IP
```

**Generating a password hash:**

Ofelia generates it itself. `hash-password` prompts twice with the input masked, refuses anything under eight characters, and prints the hash together with ready-made `config.ini` and environment-variable snippets:

```bash
ofelia hash-password            # cost 12; --cost accepts 4-31, 10-14 recommended
```

On a machine without the binary — writing a Compose file elsewhere, for instance — either of these produces the same kind of hash:

```bash
# Using htpasswd (Apache utils)
htpasswd -nBC 12 "" | tr -d ':\n'

# Using Python
python3 -c "import bcrypt, getpass; print(bcrypt.hashpw(getpass.getpass('Password: ').encode(), bcrypt.gensalt(12)).decode())"
```

**In the web UI:** with authentication enabled, the UI opens a sign-in dialog when no session exists or when the session has expired. After sign-in, the session lives in an HttpOnly `auth_token` cookie, so it survives a page reload. The **Log out** button in the top bar ends the session.

**Authentication flow for API clients:**
1. GET `/api/csrf-token` to receive a single-use `csrf_token`
2. POST `/api/login` with `{"username":"...", "password":"..."}` and the header `X-CSRF-Token: <csrf_token>`
3. Receive token in response and `auth_token` cookie
4. Include token as `Authorization: Bearer <token>` or cookie for subsequent requests
5. POST `/api/logout` to invalidate token

**Security features:**
- bcrypt password hashing (cost 12)
- Rate limiting per IP; behind a proxy listed in `web-trusted-proxies`, the client IP comes from the rightmost untrusted `X-Forwarded-For` entry
- Single-use CSRF token on the login, valid for 10 minutes
- Cross-origin protection: a state-changing request (POST and the like) that a browser sends from another origin is rejected with 403, with and without authentication. Requests without browser headers, such as `curl` or scripts, are not affected
- Request bodies are capped at 1 MiB, the login body at 4 KiB (413 when exceeded)
- Secure cookie settings (HttpOnly, SameSite=Strict); token responses carry `Cache-Control: no-store`
- Constant-time credential comparison

**Sessions:** a session is a random token held in the daemon's memory. It ends at logout, at expiry (`web-token-expiry`) or when the daemon restarts. `web-secret-key` is accepted but currently has no effect.

**Without authentication:** the API can create and run jobs, including local jobs that execute commands on the host. The daemon logs a warning at startup when the web UI runs without authentication, and a stronger one when `web-address` is reachable from other hosts. When the config does not load at startup, the daemon does not know whether it turns authentication on, so it does not start the web UI unless `web-auth-enabled` is set by flag or environment; fix the config and restart. The web UI starts as before only when the config path is a plain path (no `*`, `?` or `[`, and on Linux and macOS no `\`) that does not exist or is a directory. A symlink at that path counts as a config file, even when its target is missing or is a directory, because a mounted config (for example a Kubernetes ConfigMap) can briefly point to nothing while it is updated.

### Input Validation

Ofelia provides two levels of input validation:

**Basic Validation (Default)**
- Cron expression validation
- Required field checks
- Docker image name format validation

A job that fails these checks is not registered: a `job-exec` without
`container` or `command`, a `job-local` without `command`, a `job-run`
without `image` or `container`, a `job-service-run` without `image`, and a
`job-compose` whose service name is invalid or whose file lies in a sensitive
directory such as `/etc`. For INI files, labels and jobs restored from the
state file, the error is logged, the health check lists the job as not
scheduled, and the other jobs run; `ofelia validate` reports the same jobs.
The web API answers such a request with HTTP 400 and keeps nothing. A state-file job refused at restore stays in the state file until
`POST /api/jobs/delete` removes it.

**Strict Validation (Opt-in)**

Enable strict validation for security-conscious environments:

```ini
[global]
enable-strict-validation = true
```

When enabled, strict validation provides:
- Command injection prevention (blocks shell metacharacters)
- Path traversal protection (blocks `../` patterns)
- Network restriction (blocks private IP ranges)
- File extension filtering (blocks `.sh`, `.exe`, etc.)
- Tool restrictions (blocks `wget`, `curl`, `rsync`, etc.)

**Default**: `false` (disabled)

**When to enable**:
- Multi-tenant environments with untrusted users
- Strict security compliance requirements (SOC2, PCI-DSS)
- Public-facing job scheduling systems
- Highly regulated environments

**When to keep disabled**:
- Infrastructure automation requiring shell scripts
- Backup operations using `rsync`, `wget`, `curl`
- Jobs accessing private networks (192.168.*, 10.*, 172.*)
- Airgapped/restricted environments with `.local` domains
- Most production deployments (Ofelia runs commands inside isolated containers)

## Best Practices

1. **Use environment variables for secrets**
   ```ini
   smtp-password = ${SMTP_PASSWORD}
   ```

2. **Enable Docker events for real-time updates**
   ```ini
   [docker]
   events = true
   ```

3. **Bound how long a job may run** (`job-run` and `job-service-run` only)
   ```ini
   max-runtime = 1h
   ```

4. **Use overlap prevention for long-running jobs**
   ```ini
   no-overlap = true
   ```

5. **Constrain job resources where the container is defined** — ofelia has no
   keys for memory or CPU limits; set them on the image, the Compose service or
   the Docker daemon's defaults.

6. **Use save-only-on-error for debugging**
   ```ini
   save-only-on-error = true
   ```

7. **Implement health checks**
   ```ini
   [job-exec "health-check"]
   schedule = @every 5m
   container = app
   command = health-check.sh
   slack-only-on-error = true
   ```

## Validation

Validate configuration before deployment:

```bash
# Validate INI file
ofelia validate --config=/etc/ofelia/config.ini

# Test specific job
ofelia test --config=/etc/ofelia/config.ini --job=backup

# Dry run (show what would be executed)
ofelia daemon --config=/etc/ofelia/config.ini --dry-run
```

---
*See also: [API Documentation](./API.md) | [CLI Package](./packages/cli.md) | [Project Index](./PROJECT_INDEX.md)*
