# Security Considerations

**Last Updated**: 2025-12-17
**Security Review Date**: 2025-12-17

## Overview

Ofelia implements defense-in-depth security practices across authentication, input validation, and application stability. This document covers security features, best practices, and deployment considerations for production environments.

## Security Responsibility Model

Understanding what security controls belong where is critical for proper deployment:

```
┌─────────────────────────────────────────────────────────────────────┐
│                 INFRASTRUCTURE RESPONSIBILITY                        │
│  (Docker daemon, Kubernetes, host OS, network)                       │
│                                                                      │
│  • Container privileges (--privileged, capabilities)                 │
│  • Host mounts and volume permissions                                │
│  • Network isolation and firewall rules                              │
│  • Resource limits (cgroups, ulimits)                                │
│  • Security profiles (AppArmor, SELinux, seccomp)                    │
│  • Docker socket access control                                      │
│  • TLS termination (reverse proxy)                                   │
└─────────────────────────────────────────────────────────────────────┘
                                 │
                                 ▼
┌─────────────────────────────────────────────────────────────────────┐
│                   OFELIA RESPONSIBILITY                              │
│  (Application-level controls)                                        │
│                                                                      │
│  • Authentication (tokens, passwords)                                │
│  • Authorization (who can create/run jobs) - Note: No RBAC yet       │
│  • Input format validation (cron syntax, image names)                │
│  • Rate limiting for API endpoints                                   │
│  • Session management and token handling                             │
│  • Application stability (memory bounds, graceful shutdown)          │
│  • Audit logging of security events                                  │
└─────────────────────────────────────────────────────────────────────┘
```

**Key Principle**: Ofelia schedules jobs as requested. The infrastructure enforces what's permitted. If you need to restrict container privileges, configure your Docker daemon, use rootless Docker, or deploy with Kubernetes PodSecurityStandards. See [ADR-002](./adr/ADR-002-security-boundaries.md) for the full rationale.

## Security Architecture

```
┌─────────────────────────────────────────────────┐
│         External Access Layer                   │
│  ┌──────────┐  ┌──────────┐  ┌──────────┐      │
│  │   TLS    │  │   HTTPS  │  │  mTLS    │      │
│  └──────────┘  └──────────┘  └──────────┘      │
└─────────────────────────────────────────────────┘
                      ↓
┌─────────────────────────────────────────────────┐
│         Authentication Layer                     │
│  ┌──────────┐  ┌──────────┐  ┌──────────┐      │
│  │  Token   │  │  Bcrypt  │  │   CSRF   │      │
│  └──────────┘  └──────────┘  └──────────┘      │
└─────────────────────────────────────────────────┘
                      ↓
┌─────────────────────────────────────────────────┐
│         Input Validation Layer                   │
│  ┌──────────┐  ┌──────────┐  ┌──────────┐      │
│  │Sanitizer │  │Validator │  │  Filters │      │
│  └──────────┘  └──────────┘  └──────────┘      │
└─────────────────────────────────────────────────┘
                      ↓
┌─────────────────────────────────────────────────┐
│         Application Layer                        │
│  ┌──────────┐  ┌──────────┐  ┌──────────┐      │
│  │  Jobs    │  │  API     │  │Scheduler │      │
│  └──────────┘  └──────────┘  └──────────┘      │
└─────────────────────────────────────────────────┘
                      ↓
┌─────────────────────────────────────────────────┐
│         Container Isolation Layer                │
│  ┌──────────┐  ┌──────────┐  ┌──────────┐      │
│  │ Docker   │  │Resources │  │ Networks │      │
│  └──────────┘  └──────────┘  └──────────┘      │
└─────────────────────────────────────────────────┘
```

## OWASP Top 10 Coverage

### A01:2021 - Broken Access Control
**Protection**: Token-based authentication (single-user model)

- ✅ **Secure Authentication** ([web/auth_secure.go](../web/auth_secure.go)):
  - Bcrypt password hashing (cost factor 12)
  - Cryptographically secure token generation
  - Token expiry enforcement (configurable, default 24 hours)
  - Constant-time username comparison
  - Rate limiting per IP (default 5 attempts/minute)
  - Session management with secure cookies

- ⚠️ **Current Limitations**:
  - **No RBAC**: Single credential model - any authenticated user has full access
  - **No token revocation list**: Tokens valid until expiry (use short expiry in sensitive environments)
  - LocalJob restrictions only apply to Docker label sources

- ✅ **Access Control**:
  - API endpoints require valid token (when auth enabled)
  - LocalJob execution from labels restricted by default
  - Docker socket access delegated to infrastructure

**Configuration**:
```ini
[global]
web-auth-enabled = true
web-username = admin
web-password-hash = $2a$12$...  # bcrypt hash
web-token-expiry = 24  # hours
allow-host-jobs-from-labels = false  # Restrict LocalJobs
```

### A02:2021 - Cryptographic Failures
**Protection**: Strong cryptography and secure password storage

- ✅ **Password Hashing**:
  ```go
  // Bcrypt with cost 12 (2^12 iterations)
  hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
  ```

- ✅ **Session Tokens**:
  - 256-bit values from `crypto/rand`, held server-side in memory; nothing is signed
  - Sessions end at logout, at expiry and on daemon restart
  - `web-secret-key` is accepted but currently has no effect

- ✅ **Secure Storage**:
  - Credentials never logged
  - Environment variable injection for secrets
  - Bcrypt hashing for production passwords

**Best Practices**:
```bash
# Generate bcrypt password hash (prompts twice, prints ready-made config snippets)
ofelia hash-password

# Without the binary at hand:
python3 -c "import bcrypt, getpass; print(bcrypt.hashpw(getpass.getpass('Password: ').encode(), bcrypt.gensalt(12)).decode())"

# Store the hash in the environment instead of the config file
export OFELIA_WEB_PASSWORD_HASH='$2a$12$...'
```

### A03:2021 - Injection Attacks
**Protection**: Multi-layer input validation and sanitization ([config/sanitizer.go](../config/sanitizer.go))

#### SQL Injection Prevention
```go
// Blocked patterns
union select, insert into, update set, delete from, drop table
create table, alter table, exec, execute
```

**Example**:
```go
sanitizer := config.NewSanitizer()
cleaned, err := sanitizer.SanitizeString(userInput, 1024)
// Removes: union select, <script>, javascript:, etc.
```

#### Shell Command Injection Prevention
```go
// Blocked operators
; & | < > $ ` && || >> << $( ${

// Blocked commands
rm -rf, dd if=, mkfs, format, sudo, su -
wget, curl, nc, telnet, chmod 777
```

**Example**:
```go
err := sanitizer.ValidateCommand("/backup/script.sh --dry-run")
// Blocks: shell operators, command substitution, dangerous commands
```

#### Path Traversal Prevention
```go
// Blocked patterns
../ ..\ ..%2F %2e%2e

// Blocked extensions
.exe .sh .dll .bat .cmd
```

**Example**:
```go
err := sanitizer.ValidatePath("/var/log/backup.log", "/var/log")
// Blocks: ../../../etc/passwd, URL-encoded traversal
```

#### Docker Image Injection Prevention
```go
// Validates format: [registry/]namespace/repository[:tag][@sha256:digest]
err := sanitizer.ValidateDockerImage("nginx:1.21-alpine")
// Blocks: invalid format, suspicious patterns (.., //)
```

### A04:2021 - Insecure Design
**Protection**: Security-first architecture

- ✅ **Defense in Depth**: Multiple security layers (auth, validation, isolation)
- ✅ **Fail-Safe Defaults**: Secure defaults, explicit opt-in for privileged operations
- ✅ **Least Privilege**: Minimal permissions, container isolation
- ✅ **Separation of Duties**: Job types enforce execution boundaries
- ✅ **Input Validation**: All inputs validated before processing

**Secure Design Patterns**:
```ini
# LocalJobs disabled by default from labels
allow-host-jobs-from-labels = false

# Containers deleted after execution
delete = true

# Overlap prevention for critical jobs
no-overlap = true
```

### A05:2021 - Security Misconfiguration
**Protection**: Secure defaults and configuration validation

- ✅ **Secure Defaults**:
  - Docker events enabled for real-time monitoring
  - Container cleanup enabled
  - HTTP security headers enforced
  - Rate limiting enabled

- ✅ **Configuration Validation** ([config/validator.go](../config/validator.go)):
  ```go
  validator := config.NewValidator()
  validator.ValidateRequired("web-password-hash", config.WebPasswordHash)
  validator.ValidateCronExpression("schedule", job.Schedule)
  validator.ValidateEmail("email-to", config.EmailTo)
  ```

- ✅ **Security Headers** ([web/middleware.go](../web/middleware.go)):
  ```go
  X-Content-Type-Options: nosniff
  X-Frame-Options: DENY
  X-XSS-Protection: 1; mode=block
  Referrer-Policy: strict-origin-when-cross-origin
  Content-Security-Policy: default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'
  Strict-Transport-Security: max-age=31536000 (when HTTPS)
  ```
  
  ⚠️ **Note**: CSP allows `'unsafe-inline'` for scripts and styles to support the embedded web UI. For stricter CSP, deploy behind a reverse proxy with custom headers.

### A06:2021 - Vulnerable and Outdated Components
**Protection**: Dependency management and security updates

- ✅ **Go Dependency Management**:
  ```bash
  # Regular security updates
  go get -u ./...
  go mod tidy

  # Security scanning
  govulncheck ./...
  ```

- ✅ **Docker Image Security**:
  - Base images from official sources
  - Regular image updates
  - Minimal attack surface (Alpine Linux)
  - No unnecessary packages

**Security Update Schedule**:
- **Critical vulnerabilities**: Immediate patch
- **High severity**: Within 7 days
- **Medium/Low**: Next release cycle
- **Dependencies**: Monthly review

### A07:2021 - Identification and Authentication Failures
**Protection**: Robust authentication mechanisms

- ✅ **Authentication Protections**:
  - Authentication tokens with configurable expiry
  - Single-use CSRF token on the login, valid for 10 minutes
  - Cross-origin protection: state-changing browser requests from another origin get 403, with and without authentication
  - Rate limiting prevents brute force; behind a trusted proxy the client IP is the rightmost `X-Forwarded-For` entry that is not a trusted proxy
  - Request bodies capped at 1 MiB, the login at 4 KiB

- ✅ **Session Management** ([web/auth_secure.go](../web/auth_secure.go)):
  ```go
  // Secure cookies
  cookie := &http.Cookie{
      Name:     "auth_token",
      Value:    token,
      Path:     "/",
      HttpOnly: true,           // Prevent JavaScript access
      Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
      SameSite: http.SameSiteStrictMode,  // CSRF protection
      MaxAge:   int(h.tokenManager.tokenExpiry.Seconds()),
  }
  ```

- ✅ **Timing Attack Protection**:
  ```go
  // Constant-time comparison
  usernameMatch := subtle.ConstantTimeCompare(
      []byte(credentials.Username),
      []byte(h.config.Username)
  ) == 1

  // Delay on authentication failure (100ms)
  time.Sleep(100 * time.Millisecond)
  ```

### A08:2021 - Software and Data Integrity Failures
**Protection**: Code signing and integrity verification

- ✅ **Container Integrity**:
  - SHA256 image digests supported
  - Image signature verification (optional)
  - Immutable tags avoided in production

- ✅ **Configuration Integrity**:
  - Configuration validation before loading
  - Hash-based change detection
  - Atomic configuration updates

**Best Practices**:
```ini
# Use SHA256 digests for production images
image = nginx@sha256:abc123...

# Enable image pull always for latest security patches
pull = always
```

### A09:2021 - Security Logging and Monitoring Failures
**Protection**: Comprehensive logging and monitoring

- ✅ **Structured Logging** (stdlib `log/slog`):
  - All authentication attempts logged
  - Failed login tracking
  - Command execution logging
  - Source location via `AddSource: true`

- ✅ **Security Event Logging**:
  ```go
  logger.WarnWithFields("Authentication failed", map[string]interface{}{
      "username": username,
      "ip": clientIP,
      "attempt": attemptCount,
  })
  ```

- ✅ **Prometheus Metrics** ([metrics/prometheus.go](../metrics/prometheus.go)):
  ```
  ofelia_http_requests_total{status="401"}  # Failed auth
  ofelia_jobs_failed_total                   # Failed jobs
  ofelia_docker_errors_total                 # Docker errors
  ```

### A10:2021 - Server-Side Request Forgery (SSRF)
**Protection**: Trust-the-config model with optional host whitelist

Ofelia follows a **trust-the-config** security model for webhooks: since users can already run arbitrary commands via local/exec jobs, the same trust level applies to webhook destinations. **All hosts are allowed by default.**

- ✅ **Trust Model** ([middlewares/webhook_security.go](../middlewares/webhook_security.go)):
  - If you control the configuration, you control the behavior
  - Same trust level as local command execution
  - Default: `webhook-allowed-hosts = *` (allow all hosts)

- ✅ **URL Validation**:
  - Only `http://` and `https://` schemes allowed
  - URL must have a valid hostname

- ✅ **Optional Whitelist Mode** (for multi-tenant/cloud deployments):
  - Set specific hosts to enable whitelist mode
  - Supports wildcards: `*.example.com`

**Default** (self-hosted/trusted environments):
```ini
[global]
# All hosts allowed by default (no config needed)
# webhook-allowed-hosts = *
```

**Whitelist Mode** (for cloud/multi-tenant deployments):
```ini
[global]
# Only allow specific hosts
webhook-allowed-hosts = hooks.slack.com, discord.com, ntfy.internal, 192.168.1.20
```

## Authentication & Authorization

### Token-Based Authentication

**Implementation**: [web/auth_secure.go](../web/auth_secure.go)

**Features**:
- Bcrypt password hashing (cost 12)
- Cryptographically secure token generation
- Constant-time username comparison
- Rate limiting (5 attempts/minute)
- Single-use CSRF token on the login
- Cross-origin protection on state-changing requests
- Timing attack prevention
- Secure HTTP-only cookies

**Password Hashing**:
```bash
# Generate bcrypt hash for configuration
ofelia hash-password            # --cost accepts 4-31; 10-14 recommended, 12 default

# Without the binary at hand:
python3 -c "import bcrypt, getpass; print(bcrypt.hashpw(getpass.getpass('Password: ').encode(), bcrypt.gensalt(12)).decode())"
```

**Usage**:
```bash
# Login (needs a single-use CSRF token)
CSRF=$(curl -s http://localhost:8081/api/csrf-token | jq -r .csrf_token)
curl -X POST http://localhost:8081/api/login \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $CSRF" \
  -d '{"username":"admin","password":"your-password"}'

# Response
{
  "token": "abc123...",
  "csrf_token": "xyz789...",
  "expires_in": 86400
}

# Use token
curl -H "Authorization: Bearer abc123..." \
  http://localhost:8081/api/jobs
```

**Rate Limiting**:
```go
// 5 attempts per minute per IP
rateLimiter := NewRateLimiter(5, 5)

if !rateLimiter.Allow(clientIP) {
    return errors.New("too many authentication attempts")
}
```

**CSRF Protection**:
```go
// Generate CSRF token (one-time use)
csrfToken, err := tokenManager.GenerateCSRFToken()

// Validate and consume token
valid := tokenManager.ValidateCSRFToken(token)
```

## Input Validation & Sanitization

### Comprehensive Validation

**Validator**: [config/validator.go](../config/validator.go)

**Validation Rules**:
- Required field validation
- String length validation (min/max)
- Email format validation
- URL format validation
- Cron expression validation
- Numeric range validation
- Path validation
- Enum validation

**Example**:
```go
validator := config.NewValidator()

// Required fields
validator.ValidateRequired("job-name", jobName)

// Email validation
validator.ValidateEmail("email-to", "admin@example.com")

// Cron expression validation
validator.ValidateCronExpression("schedule", "0 */6 * * *")

// URL validation
validator.ValidateURL("webhook-url", "https://example.com/webhook")

// Check for errors
if validator.HasErrors() {
    for _, err := range validator.Errors() {
        log.Printf("Validation error: %v", err)
    }
}
```

### Input Sanitization

**Sanitizer**: [config/sanitizer.go](../config/sanitizer.go)

**Attack Vectors Protected**:

| Attack Type | Protection Method | Blocked Patterns |
|------------|-------------------|------------------|
| SQL Injection | Pattern detection | `union select`, `insert into`, `drop table`, `<script>` |
| Shell Injection | Command validation | `; & \| < >`, `&&`, `\|\|`, `$()`, `` ` `` |
| Path Traversal | Path sanitization | `../`, `..\\`, `%2e%2e`, `~` |
| XSS | HTML escaping | `<`, `>`, `&`, `"`, `'` |
| SSRF | URL validation + optional whitelist | Scheme validation, optional host whitelist |
| LDAP Injection | Character filtering | `( ) * \| & !` |

**Usage Examples**:

```go
sanitizer := config.NewSanitizer()

// String sanitization (removes control chars, null bytes)
clean, err := sanitizer.SanitizeString(userInput, 1024)

// Command validation
err := sanitizer.ValidateCommand("/backup/script.sh --dry-run")

// Path validation with base path restriction
err := sanitizer.ValidatePath("/var/log/backup.log", "/var/log")

// Docker image validation
err := sanitizer.ValidateDockerImage("nginx:1.21-alpine")

// Environment variable validation
err := sanitizer.ValidateEnvironmentVar("MY_VAR", "value123")

// URL validation (scheme and format)
err := sanitizer.ValidateURL("https://api.example.com/webhook")
```

### Command Validation

**CommandValidator**: [config/command_validator.go](../config/command_validator.go)

**Features**:
- Service name validation (Docker)
- File path validation (sensitive directories blocked)
- Command argument sanitization
- Dangerous pattern detection
- Null byte injection prevention

**Blocked Patterns**:
```go
// Command substitution
$(...), `command`, ${var}

// Shell operators
; & | < > >> << &&  ||

// Directory traversal
../ ..\ %2e%2e

// Sensitive directories
/etc/, /proc/, /sys/, /dev/
```

**Example**:
```go
cmdValidator := config.NewCommandValidator()

// Validate service name
err := cmdValidator.ValidateServiceName("web-backend")

// Validate file path
err := cmdValidator.ValidateFilePath("/app/docker-compose.yml")

// Validate command arguments
args := []string{"--flag", "value", "/path/to/file"}
err := cmdValidator.ValidateCommandArgs(args)
```

## Docker Security

### Container Isolation

#### Resource Limits

Ofelia has no configuration keys for memory limits, CPU limits, capabilities or
devices, and it ignores keys it does not recognize without warning — so these
cannot be set on the job. Constrain the container itself instead. This follows
the boundary in [ADR-002](./adr/ADR-002-security-boundaries.md): the runtime
enforces what a container may do, the scheduler decides when it runs.

For `job-exec`, the container already exists and its limits are whatever created
it, typically a Compose service:

```yaml
services:
  processor:
    image: myapp:latest
    mem_limit: 512m
    cpus: 0.5
    cap_drop: [ALL]
    cap_add: [NET_BIND_SERVICE]
    security_opt: [no-new-privileges:true]
```

For `job-run`, ofelia creates the container from the image, so the limits have
to come from the daemon: set `default-ulimits` and a default runtime in
`/etc/docker/daemon.json`, or run those workloads on a daemon configured for
them. What the job can express is how long it may run:

```ini
[job-run "isolated-job"]
image = myapp:latest
command = process-data
max-runtime = 30m
```

**User Restrictions**:
```ini
# Run as non-root user
user = 1000:1000

# Or specific username
user = appuser
```

### Network Security

**Network Isolation**:
```ini
# Isolated network
network = app_isolated

# No network access
network = none
```

**DNS Restrictions**: there is no `dns` key. A container inherits its resolver
from the network it joins, so restrict DNS by attaching the job to a network
whose resolver you control, or set `dns` on the Docker daemon.

### Volume Security

**Read-Only Mounts**:
```ini
# Read-only data volume
volume = /data:/data:ro

# Writable output only
volume = /output:/output:rw
```

**Tmpfs for Sensitive Data**: there is no `tmpfs` key either. Declare the mount
on the container definition:

```yaml
services:
  processor:
    tmpfs:
      - /tmp:rw,noexec,nosuid,size=100m
```

### Image Security

**Image Verification**:
```ini
# Use SHA256 digests
image = nginx@sha256:abc123...

# Pull policy
pull = always  # Always get latest security patches
```

**Trusted Registries**:
```ini
# Use only trusted registries
image = registry.example.com/myapp:1.0.0
```

### Docker Socket Security

**Socket Protection**:
```bash
# Restrict socket access
chmod 660 /var/run/docker.sock
chown root:docker /var/run/docker.sock

# Or use TCP with TLS
DOCKER_HOST=tcp://docker:2376
DOCKER_TLS_VERIFY=1
DOCKER_CERT_PATH=/certs
```

**Running Ofelia itself as a non-root user**: the image has no `USER`
directive, so Ofelia runs as root by default. A non-root default would break
the standard setup: the socket is `root:docker` with mode `660`, and the GID of
the `docker` group differs from host to host, so no GID baked into the image
fits everywhere. Without that group the daemon exits at startup with
`permission denied while trying to connect to the docker API`.

To run as a non-root user, pass a UID together with the socket's group ID of
your host:

```bash
DOCKER_GID=$(stat -c %g /var/run/docker.sock)

docker run -d --user "65534:${DOCKER_GID}" \
  -v /var/run/docker.sock:/var/run/docker.sock:ro \
  -v "$PWD/ofelia.ini:/etc/ofelia/config.ini:ro" \
  ghcr.io/lufox-digital/ofelia:latest
```

In Compose, set `user: "65534:${DOCKER_GID}"` on the `ofelia` service and
export `DOCKER_GID` before `docker compose up`. `job-run`, `job-exec`,
`job-local` and `job-compose` (with the `-compose` image) work in this mode, as
does the health check. That user must be able to read the configuration file
and write to `save-folder` if you use one, and `job-local` commands run as that
user.

This limits what the Ofelia process and `job-local` commands can do inside the
Ofelia container. It does not limit what Ofelia can do on the host: access to
the Docker socket is equivalent to root on the host, whichever user holds it
(see [ADR-002](./adr/ADR-002-security-boundaries.md)). A default non-root user
is tracked in [#721](https://github.com/netresearch/ofelia/issues/721).

**Host-Job Restrictions**:
```ini
[global]
# Prevent host-touching / privilege-escalating jobs from Docker labels.
# Blocks:
#   - job-local (entirely)
#   - job-compose (entirely)
#   - job-run / job-service-run entries that mount host paths via
#     volume=... (e.g. volume=/:/host:rw), OR
#   - job-run / job-service-run entries that inherit donor mounts via
#     volumes-from=... (e.g. volumes-from=ofelia would inherit
#     /var/run/docker.sock)
#   - privileged (job-exec), env-file and env-from on ANY label job:
#     stripped from the job, which then still runs without them
#     (GHSA-h7m7-v83x-vfp3)
# Named volumes and anonymous volumes pass through unchanged.
allow-host-jobs-from-labels = false
```

The `job-run` and `job-service-run` filter is **per-job**, not per-batch: a job whose `volume` list contains a host path (any spec where the source starts with `/`, `.`, or `~`, after whitespace normalization) **or** whose `volumes-from` is non-empty is dropped wholesale and a `SECURITY POLICY VIOLATION` is logged naming the job-type, the job name, the vector class, and the specific specs.

- **Volume filter**: per-spec — named volumes (`my-vol:/data`) and anonymous volumes (`/data` with no source) pass through; only host bind mounts trigger.
- **Volumes-from filter**: any non-empty value is a violation. We cannot inspect the donor container at filter time, so a donor with `/`, `/var/run/docker.sock`, or any other host bind would silently inherit those mounts into the spawned container — bypassing the `volume=` filter entirely. Conservative drop is the only safe call.
- **Fail closed**: an unexpected internal type for `volume` or `volumes-from` (which would indicate a code change broke the label-parsing contract) drops the job rather than silently bypass the security check.
- **Privilege-bearing keys** (`privileged`, `env-file`, `env-from`): stripped from every label-sourced job — `privileged` on a `job-exec` reaches `docker exec --privileged`, `env-file` reads a file from ofelia's own filesystem view into the job environment, and `env-from` copies another container's whole environment. Matched by normalized key so casing/separator variants are caught. Unlike the volume filter, the key is stripped in place and the job still runs (unprivileged, without host/cross-container environment); each strip logs a `SECURITY POLICY VIOLATION`.

See [#462](https://github.com/netresearch/ofelia/issues/462) (`volume` / `volumes-from`) and [GHSA-h7m7-v83x-vfp3](https://github.com/netresearch/ofelia/security/advisories/GHSA-h7m7-v83x-vfp3) (`privileged` / `env-file` / `env-from`).

**Scope of this filter — defense-in-depth, not multi-tenant isolation.** Per [ADR-002](./adr/ADR-002-security-boundaries.md), the trust boundary is *who can set ofelia's config and container labels*, not *what a job may do*: anyone who can define a job already has `docker run` / `docker exec` equivalence. This filter narrows one specific path — a self-labeling container escalating to the **host** or to another container's mounts/environment via labels — and only when `allow-host-jobs-from-labels=false` (the default). It does **not** make ofelia safe to run against untrusted, mutually-distrusting containers. Network attachment (`network=`, delegated to network infrastructure), the command a job runs, and privileges granted through the Docker daemon itself remain the infrastructure's responsibility and are deliberately not filtered. For untrusted multi-tenant hosts, run a separate ofelia instance per tenant — see [ADR-002 → For Multi-Tenant Environments](./adr/ADR-002-security-boundaries.md#for-multi-tenant-environments).

## Network Security

### TLS/HTTPS

**Production Deployment**:
```yaml
# Behind reverse proxy (recommended)
services:
  nginx:
    image: nginx:alpine
    ports:
      - "443:443"
    volumes:
      - ./ssl:/etc/nginx/ssl:ro
      - ./nginx.conf:/etc/nginx/nginx.conf:ro

  ofelia:
    image: ghcr.io/lufox-digital/ofelia:latest
    expose:
      - "8080"
    environment:
      - OFELIA_WEB_ADDRESS=:8080
```

**NGINX Configuration**:
```nginx
server {
    listen 443 ssl http2;
    server_name ofelia.example.com;

    ssl_certificate /etc/nginx/ssl/cert.pem;
    ssl_certificate_key /etc/nginx/ssl/key.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_ciphers HIGH:!aNULL:!MD5;

    location / {
        proxy_pass http://ofelia:8080;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

### Firewall Rules

**iptables Example**:
```bash
# Allow only necessary ports
iptables -A INPUT -p tcp --dport 443 -j ACCEPT
iptables -A INPUT -p tcp --dport 8080 -j DROP  # Block direct access

# Allow Docker network
iptables -A INPUT -i docker0 -j ACCEPT

# Rate limiting
iptables -A INPUT -p tcp --dport 443 -m state --state NEW \
  -m recent --set --name WEB
iptables -A INPUT -p tcp --dport 443 -m state --state NEW \
  -m recent --update --seconds 60 --hitcount 100 --name WEB -j DROP
```

### Rate Limiting

**Application-Level**:
```go
// HTTP rate limiting: 100 requests/minute per IP
rateLimiter := newRateLimiter(100, time.Minute)
```

**NGINX Rate Limiting**:
```nginx
limit_req_zone $binary_remote_addr zone=api:10m rate=10r/s;

location /api/ {
    limit_req zone=api burst=20 nodelay;
    proxy_pass http://ofelia:8080;
}
```

## Deployment Security

### Environment Variables

**Secret Management**:

Ofelia reads secrets from the environment: `OFELIA_WEB_PASSWORD_HASH` for the web login, and `${VAR}` references in the config file for everything else (for example `smtp-password = ${SMTP_PASSWORD}`). It does not read `*_FILE` variables, so a secret store has to deliver the value as an environment variable.

```yaml
# docker compose, values from an .env file kept out of version control
services:
  ofelia:
    env_file:
      - .env   # OFELIA_WEB_PASSWORD_HASH=..., SMTP_PASSWORD=...
```

**Kubernetes Secrets**:
```yaml
apiVersion: v1
kind: Secret
metadata:
  name: ofelia-secrets
type: Opaque
data:
  web-password-hash: <base64-encoded>
  smtp-password: <base64-encoded>

---
apiVersion: apps/v1
kind: Deployment
spec:
  template:
    spec:
      containers:
      - name: ofelia
        env:
        - name: OFELIA_WEB_PASSWORD_HASH
          valueFrom:
            secretKeyRef:
              name: ofelia-secrets
              key: web-password-hash
        - name: SMTP_PASSWORD
          valueFrom:
            secretKeyRef:
              name: ofelia-secrets
              key: smtp-password
```

### Least Privilege

**Docker Compose**:
```yaml
services:
  ofelia:
    image: ghcr.io/lufox-digital/ofelia:latest
    user: "1000:1000"  # Non-root user
    cap_drop:
      - ALL
    cap_add:
      - NET_BIND_SERVICE  # Only if binding <1024
    read_only: true
    tmpfs:
      - /tmp:noexec,nosuid
```

### Security Scanning

**Container Scanning**:
```bash
# Trivy
trivy image ghcr.io/lufox-digital/ofelia:latest

# Clair
docker run -p 6060:6060 -d --name clair clair
clairctl analyze ghcr.io/lufox-digital/ofelia:latest
```

**Code Scanning**:
```bash
# Go vulnerability check
govulncheck ./...

# Static analysis
staticcheck ./...
gosec ./...
```

## Security Best Practices

### 1. Credential Management

- ✅ **Use environment variables for all secrets**
- ✅ **Never commit secrets to version control**
- ✅ **Rotate credentials regularly (90 days)**
- ✅ **Use secret management systems (Vault, Secrets Manager)**
- ✅ **Minimum password length: 12 characters**
- ✅ **Enforce password complexity requirements**

### 2. Access Control

- ✅ **Enable web authentication in production**
- ✅ **Use HTTPS/TLS for all external connections**
- ✅ **Implement IP whitelisting for API access**
- ✅ **Disable LocalJobs from Docker labels**
- ✅ **Use least privilege for container execution**
- ✅ **Regularly review and audit access logs**

### 3. Container Security

- ✅ **Run containers as non-root users**
- ✅ **Drop unnecessary capabilities**
- ✅ **Use read-only root filesystems**
- ✅ **Implement resource limits (CPU, memory)**
- ✅ **Scan images for vulnerabilities**
- ✅ **Use official base images only**
- ✅ **Keep images updated (automated patches)**

### 4. Network Security

- ✅ **Use isolated Docker networks**
- ✅ **Implement firewall rules**
- ✅ **Enable rate limiting**
- ✅ **Use reverse proxy with TLS**
- ✅ **Disable unnecessary ports**
- ✅ **Monitor network traffic**

### 5. Monitoring & Logging

- ✅ **Enable structured logging**
- ✅ **Monitor authentication failures**
- ✅ **Track failed job executions**
- ✅ **Set up alerting for security events**
- ✅ **Retain logs for 90 days minimum**
- ✅ **Implement centralized log aggregation**

### 6. Incident Response

- ✅ **Document incident response procedures**
- ✅ **Test backup and recovery regularly**
- ✅ **Maintain security contact information**
- ✅ **Have rollback procedures documented**
- ✅ **Conduct post-incident reviews**

## Security Updates (December 2025)

Recent security enhancements implemented:

### Web Authentication System (Dec 17, 2025)
- Secure token-based authentication wired up to web API
- Bcrypt password hashing (cost factor 12)
- Cryptographically secure token generation
- Configurable token expiry
- Auth middleware protects /api/* endpoints
- Dead auth code removed (legacy plain text auth, unused JWT handlers)

### Enhanced Password Security
- Bcrypt hashing (cost factor 12)
- Constant-time username comparison
- Timing attack protection
- 100ms delay on authentication failure

### CSRF Protection
- Single-use CSRF token on the login, valid for 10 minutes, at most 10,000 outstanding
- Cross-origin protection (`http.CrossOriginProtection`) on every state-changing request
- Secure cookie attributes
- SameSite cookie protection

### Rate Limiting
- Per-IP rate limiting (5 attempts/minute for auth)
- HTTP rate limiting (100 requests/minute)
- Sliding window algorithm
- Automatic cleanup of old entries

### Input Validation
- Docker image validation
- Command argument sanitization
- Environment variable validation
- Enhanced path traversal prevention

## Web UI Security

The web UI and API are **disabled by default**. If you enable them (`enable-web = true`), see [Web Package Security](./packages/web.md#security-considerations) for:

- Token authentication configuration
- Password hashing with bcrypt
- Rate limiting, CSRF token and cross-origin protection
- Security headers

## Vulnerability Reporting

### Security Contact
- **Email**: security@netresearch.de
- **PGP Key**: Available on keyserver
- **Response Time**: 48 hours for acknowledgment

### Reporting Process
1. Send detailed vulnerability report to security contact
2. Include: description, impact, reproduction steps, suggested fix
3. Wait for acknowledgment (48 hours)
4. Allow 90 days for patch development
5. Coordinate disclosure timeline

### Bug Bounty
Currently not available. Please report vulnerabilities responsibly.

## Compliance

### Standards Alignment
- **OWASP Top 10** (2021): Full coverage
- **CWE Top 25**: Mitigations implemented
- **Docker CIS Benchmarks**: Level 1 compliance
- **NIST Cybersecurity Framework**: Core functions addressed

### Audit Logs
All security-relevant events are logged:
- Authentication attempts (success/failure)
- Authorization decisions
- Configuration changes
- Job executions
- Container operations
- API requests

**Log Retention**: 90 days minimum recommended

## Security Checklist

### Pre-Deployment

- [ ] Web auth enabled with bcrypt password hash
- [ ] Secret key configured (or auto-generated)
- [ ] HTTPS/TLS enabled (via reverse proxy)
- [ ] All secrets in environment variables
- [ ] Container resource limits set
- [ ] Non-root user configured
- [ ] Unnecessary capabilities dropped
- [ ] Docker socket access restricted
- [ ] LocalJobs from labels disabled
- [ ] Rate limiting enabled
- [ ] Firewall rules configured

### Post-Deployment

- [ ] Security scanning (Trivy/Clair)
- [ ] Vulnerability assessment
- [ ] Log monitoring enabled
- [ ] Alerting configured
- [ ] Backup tested
- [ ] Incident response plan documented
- [ ] Security training completed
- [ ] Access audit performed

### Ongoing

- [ ] Monthly vulnerability scans
- [ ] Quarterly access reviews
- [ ] Regular credential rotation (90 days)
- [ ] Security patch updates (within 7 days for high severity)
- [ ] Log review (weekly minimum)
- [ ] Incident response drills (quarterly)

## Related Documentation

- [ADR-002: Security Boundaries](./adr/ADR-002-security-boundaries.md) - Architectural decision on security responsibilities
- [Web Package](./packages/web.md) - Authentication and API security
- [Config Package](./packages/config.md) - Input validation and sanitization
- [Middlewares Package](./packages/middlewares.md) - Middleware security
- [Configuration Guide](./CONFIGURATION.md) - Secure configuration practices
- [PROJECT_INDEX](./PROJECT_INDEX.md) - Overall system architecture

---
*For security questions or vulnerability reports, contact: security@netresearch.de*
