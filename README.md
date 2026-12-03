# ⚡ LITEPLOY

> **Lightweight Docker Deployment Platform for Small VPS**  
> Deploy, run, and manage Docker workloads on $5/mo servers (1 GB RAM target) with zero database overhead.

[![CI](https://github.com/nuexn0x-9/liteploy/actions/workflows/ci.yml/badge.svg)](https://github.com/nuexn0x-9/liteploy/actions)
[![Go Version](https://img.shields.io/github/go-mod/go-version/nuexn0x-9/liteploy)](https://github.com/nuexn0x-9/liteploy)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![RAM Idle](https://img.shields.io/badge/idle_RAM-~18.5_MB-success.svg)](#resource-philosophy)

<p align="center">
  <img src="docs/images/liteploy01.png" alt="LITEPLOY Dashboard Preview" width="100%" />
</p>

---

## 🎯 Overview

**LITEPLOY** is a self-hosted, single-binary application deployment platform engineered specifically for resource-constrained Virtual Private Servers (VPS). 

If you want the convenience of modern PaaS platforms (like Vercel or Render) on your own $5/month VPS (1 CPU, 1 GB RAM) without sacrificing 400+ MB of RAM to heavy management panels, LITEPLOY is built for you.

---

## 🤔 Why LITEPLOY Exists

Traditional self-hosted deployment panels often ship with PostgreSQL, Redis, background task queues, complex microservice architectures, and heavy frontend SPA bundles. On a 1 GB RAM VPS, these panels can consume 40%–60% of host memory before you even deploy your first application!

**LITEPLOY solves this problem with a lightweight architecture:**

- **Zero Database:** Application state and deployment history are persisted atomically directly on the filesystem as structured JSON.
- **Zero Redis / Queue Infrastructure:** Bounded in-process worker pool and job queues guard against memory spikes.
- **Embedded Frontend:** Server-rendered HTML templates, HTMX, and offline `xterm.js` compiled directly into a single ~17 MB binary (no Node.js or external CDN required).
- **Containerized Caddy Reverse Proxy:** Managed `liteploy-caddy` container in a shared `liteploy-network` for direct Docker DNS routing (`liteploy-app-xxx:PORT`) and automated Let's Encrypt HTTPS.
- **Homelab & CGNAT Ready:** Works out of the box on VPS without a public IP (e.g., home PCs) via **Cloudflare Tunnel (`cloudflared`)**.

---

### 🏗️ Architecture Overview

```
                    +-------------------------------------+
                    |  Browser / WebSocket TTY / Webhooks |
                    |  (Direct HTTPS or Cloudflare Tunnel)|
                    +-------------------------------------+
                                       │
                                       ▼
                        +----------------------------+
                        |     LITEPLOY Binary        |
                        | (net/http + HTMX + WS TTY) |
                        +----------------------------+
                          /           │            \
                         /            │             \
                        ▼             ▼              ▼
            +---------------+  +------------+  +--------------------------+
            | Filesystem    |  | Docker     |  | Caddy Container (Docker) |
            | Atomic State  |  | Engine API |  | Admin API (127.0.0.1:2019)|
            +---------------+  +------------+  +--------------------------+
                                      │                      │
                                      ▼                      ▼
        +────────────────────────────────────────────────────────────────────────+
        │             Isolated Project Network (liteploy-project-xxx)            │
        │  ├── liteploy-caddy (:80, :443 dynamic bridge attachment)              │
        │  ├── inventory-api (alias: liteploy-app-001, private port 8080)        │
        │  ├── storefront-web (alias: liteploy-app-002, port 3000 -> public HTTPS)│
        │  └── queue-worker (alias: liteploy-app-003, no inbound port)           │
        +────────────────────────────────────────────────────────────────────────+
```

## 🚀 Key Features

- **⚡ Lightweight Footprint:** Observed idle memory footprint of **~18.5 MB RSS** in internal testing, engineered for 1 GB RAM VPS.
- **⌨️ Interactive Container Web Terminal:** Built-in browser TTY shell per application (`/applications/{id}/terminal`) and unified workload switcher (`/terminal`) powered by embedded `xterm.js` and RFC 6455 WebSockets over Docker Exec (`bash` / `ash` / `sh` auto-detection, dynamic resize, font sizing, and proxy keepalive).
- **☁️ Homelab & No-Public-IP Support (Cloudflare Tunnel):** Deploy on home servers or CGNAT environments behind `cloudflared`, with `X-Forwarded-Proto` & `Cf-Visitor` HTTPS cookie detection and an optional DNS wizard skip.
- **🎨 Retro Console UI:** A distinctive, readable, retro-inspired HTMX control panel with tactile controls, live system status, and responsive mobile navigation.
- **📁 Native Monorepo Support:** Deploy multiple services from a single repository using granular `ServicePath`, `BuildContext`, and `DockerfilePath` configuration.
- **🛡️ Zero-Escape Path Sanitization:** Strict lexical and symlink validation (`filepath.EvalSymlinks`) guarantees builds and contexts never escape the repository root.
- **🕸️ Microservices & Project Network Isolation:** Separate projects into private Docker networks (`liteploy-project-{id}`). Internal microservices communicate privately via friendly DNS names (e.g. `http://inventory-api:8080`).
- **🏷️ Strict Service Type Rules:** Enforce roles for `web`, `api`, `worker` (outbound-only background jobs), and `internal` (private-only services with public domain blocking).
- **🌐 One-Domain & Path Routing:** Route multiple services on the same domain (`domain.com` → frontend, `domain.com/api/*` → backend, `domain.com/assets/*` → backend static assets) with automatic Caddy route ordering.
- **🌐 Primary Domain & Wildcard Subdomains:** Set your root domain once (`example.com`), route your dashboard to `liteploy.example.com`, and deploy applications to any subdomain (`app.example.com`, `api.example.com`) instantly with automatic Caddy TLS.
- **🧙‍♂️ Initial Setup Wizard:** Guided 2-step onboarding to create admin credentials and configure wildcard DNS with 1-click DNS verification (or skip for Cloudflare Tunnel / IP setups).
- **📦 Zero-Downtime HTTP Healthchecks:** Validates container HTTP endpoints before switching traffic and gracefully tears down old containers.
- **♻️ 1-Click Rollbacks:** Instantly revert to a previous successful image deployment in seconds.
- **🖥️ Native CLI Commands:** Built-in CLI operations (`liteploy status`, `liteploy deploy <app>`, `liteploy logs <app>`, `liteploy reset-password <user> <pass>`) for headless server management.
- **💾 Zero-Leak SSE Log Streaming:** Efficient file-seek chunk reading eliminates background goroutine and pipe leaks during live build log observation, plus unified runtime logs (`/logs`).
- **💾 1-Click Backup & VPS Migration:** Export and import full platform state as a portable `.tar.gz` archive.
- **📈 Live Container Metrics:** Real-time CPU, RAM, disk, and container monitoring straight from host and Docker Stats API.
- **🧹 System Auto-Prune & Retention:** Built-in garbage collection and automatic pruning of old/failed deployment logs.
- **🗄️ Persistent Volumes:** Map host directories to containers via an isolated volume editor without overwriting app config (including shared host path mounts across multiple apps).
- **⚙️ Custom Start Command:** Override container `CMD` from the UI or JSON API (`PATCH /api/applications/{id}`), supporting both direct argv commands and compound shell chains (`&&`, `$VAR`).
- **🔄 Dual Workload Sources:** Deploy directly from Git repositories (with persistent fetch cache) or Docker image registries.
- **🔑 Private Repository Authentication:** Support for Personal Access Tokens (PAT) and SSH Private Keys.
- **🔒 Secret & Environment Manager:** Two-way synced Key-Value and Raw `.env` editor with secret masking.
- **📡 Realtime Log Streaming:** Live SSE build log tailing and runtime stdout/stderr streaming.
- **🔗 Automated Webhooks:** Automatic deployment triggers on `git push` with HMAC-SHA256 signatures.
- **🛡️ Hardened Security:** Cryptographic session secrets, `/etc/liteploy/liteploy.env` with `0600` permissions, sliding session refresh preserving CSRF tokens, WebSocket same-origin & shell allowlist checks, and bcrypt password hashing.
- **🔧 Automatic Startup Recovery:** Reconciles container states and proxy routes automatically on VPS reboot.


---

## 💾 Resource Philosophy

LITEPLOY is designed with strict resource constraints:

- **Observed Idle RSS:** ~18.5 MB RAM *(measured in internal baseline testing)*
- **Target Active Peak:** < 50 MB RAM
- **Build Concurrency:** Bounded worker queue (default 1 concurrent build) to prevent RAM exhaustion.

> **Note:** While LITEPLOY itself consumes minimal RAM, application workloads (e.g. Node.js apps, Docker build steps, database containers) consume host memory independently. Always size container RAM limits accordingly.

---

## 🌍 Supported Environments

- **Operating Systems:** Linux (Ubuntu 20.04/22.04/24.04, Debian 11/12, CentOS/Rocky Linux 9, Alpine Linux 3.18+)
- **Architectures:** `amd64` (x86_64), `arm64` (aarch64)
- **Prerequisites:** Docker Engine 20.10+ and Git (Caddy reverse proxy is provisioned automatically in Docker)

---

## ⚡ Quick Installation

Run the official one-command installer on a clean Linux VPS (requires root or `sudo` privileges):

```bash
curl -fsSL https://raw.githubusercontent.com/nuexn0x-9/liteploy/main/scripts/install.sh | sudo bash
```

The installer automatically:
1. Detects your CPU architecture (`amd64` or `arm64`).
2. Verifies Docker and Git availability.
3. Provisions `liteploy-network` and initializes the `liteploy-caddy` container.
4. Generates a secure cryptographic session secret in `/etc/liteploy/liteploy.env` (`chmod 600`).
5. Installs the compiled binary to `/usr/local/bin/liteploy`.
6. Configures and starts the Systemd service (`liteploy.service`).
7. Executes strict health-check polling before confirming installation success.

---

## 🚀 Quick Start Guide

1. **Access Dashboard:** Open `http://<your-vps-ip>:8080` in your browser.
2. **Initial Setup Wizard:**
   - **Step 1:** Create your administrator credentials.
   - **Step 2:** Enter your **Primary Domain** (e.g. `example.com`), point your DNS `A` records (`@` and `*` to VPS IP), and click **[ Verify DNS & Enable HTTPS ]** (or click *Skip for now* if using Cloudflare Tunnel or IP-only access).
3. **Secure Access:** Access your dashboard securely at `https://liteploy.example.com`.
4. **Deploy Application:** Click **+ New Application**, enter a name, specify your port (e.g. `3000`), map persistent volumes if needed, and click **[ Deploy Now ]**.
5. **Add Subdomain:** Add `app.example.com` or `api.example.com` under Domains to instantly get automatic routing.
6. **Live Shell & Config:** Open **⌨ TERMINAL** on any running application (or **Terminal** in the sidebar) to inspect files or adjust configurations directly inside the container.

---

## ⌨️ Interactive Container Terminal

Every running application includes a browser-based PTY terminal (`/applications/{id}/terminal` and global `/terminal`) built with embedded `xterm.js` and RFC 6455 WebSockets (`GET /api/applications/{id}/terminal/ws`):

- **Auto Shell Detection:** Automatically selects `bash`, `ash`, or `sh` depending on what is installed inside your container (Alpine, Debian, Ubuntu, etc.), with manual override support.
- **Full TTY Support:** Supports `nano`, `vi`, `htop`, ANSI colors, tab-completion, `Ctrl+C`, font resizing (`A-` / `A+`), and automatic terminal window resize.
- **Quick Restart:** Restart the container right from the terminal toolbar after updating configurations in mounted persistent volumes.
- **Hardened Access:** Enforces authenticated session cookies, `Origin` same-site validation, shell allowlisting, and 25s WebSocket keepalive pings for reverse proxies and Cloudflare Tunnel.

---

## ☁️ Homelab / No-Public-IP Setup (Cloudflare Tunnel)

LITEPLOY can run on a home PC, local Linux server, or VPS behind CGNAT **without a public IP or router port forwarding** using **Cloudflare Tunnel (`cloudflared`)**:

| Public Hostname (Cloudflare Tunnel) | Service Target | Purpose |
|---|---|---|
| `liteploy.yourdomain.com` | `http://localhost:8080` | LITEPLOY control panel & WebSocket terminal |
| `*.yourdomain.com` *(or per-app subdomain)* | `http://localhost:80` | Routed through `liteploy-caddy` to app containers |

1. Run the LITEPLOY installer on your local Linux machine.
2. During the initial Domain Setup Wizard, click **[ Skip for now ]** (since DNS points to Cloudflare's edge rather than a public VPS IP).
3. Point your Cloudflare Tunnel public hostnames as shown above.
4. Add your app domains (e.g. `app.yourdomain.com`) in LITEPLOY — Caddy will route incoming tunnel traffic internally over `liteploy-network` to the target container.

---

## 📚 Complete Documentation

Comprehensive documentation is available in the [`docs/`](docs/) directory:

- [Installation Guide](docs/installation.md)
- [Quick Start Walkthrough](docs/quick-start.md)
- [Tutorial: Deploying a Multi-Tier App (Frontend + Backend + DB)](docs/tutorials/multi-tier-deployment.md)
- [System & VPS Requirements](docs/requirements.md)
- [Configuration Reference](docs/configuration.md)
- [Managing Applications](docs/applications.md)
- [Git & Private Repositories](docs/git-deployment.md)
- [Docker Image Registries](docs/docker-images.md)
- [Persistent Volumes](docs/features/volumes.md)
- [Environment Variables & Secrets](docs/environment-variables.md)
- [Custom Domains & HTTPS](docs/domains.md)
- [Realtime Logs & SSE](docs/logs.md)
- [Automated Webhooks](docs/webhooks.md)
- [State Persistence & Storage](docs/storage.md)
- [Updates & Maintenance](docs/updates.md)
- [Disaster Recovery & Backup](docs/backup.md)
- [Troubleshooting Guide](docs/troubleshooting.md)
- [Technical Architecture](docs/architecture.md)
- [Frequently Asked Questions (FAQ)](docs/faq.md)

---

## 🔄 Updating LITEPLOY

To update an existing LITEPLOY installation (on your VPS, home PC server, or laptop) to the latest version without interrupting running app containers:

```bash
# Standard update
curl -fsSL https://raw.githubusercontent.com/nuexn0x-9/liteploy/main/scripts/install.sh | sudo bash

# Force build directly from latest main branch commit
curl -fsSL https://raw.githubusercontent.com/nuexn0x-9/liteploy/main/scripts/install.sh | sudo FORCE_BUILD=1 bash
```

All existing applications, environment variables, volumes, domains, users (`/var/lib/liteploy/data`), and session secrets (`/etc/liteploy/liteploy.env`) are preserved automatically.

See the full step-by-step client upgrade guide (manual binary, source build, Docker, and verification) in [docs/updates.md](docs/updates.md).

---

## 🛠️ Management Commands

```bash
# Check service status
sudo systemctl status liteploy

# View live system logs
sudo journalctl -u liteploy -f

# CLI management
liteploy status
liteploy deploy <app-id>
liteploy logs <app-id>
liteploy reset-password <username> <new-password>

# Restart LITEPLOY
sudo systemctl restart liteploy

# Stop LITEPLOY
sudo systemctl stop liteploy
```

---

## 🔐 Credentials, Password Management & Hardened Setup Guide

### 1. The Environment File (`/etc/liteploy/liteploy.env`)

On a Linux VPS, LITEPLOY loads its platform configuration from:
```text
/etc/liteploy/liteploy.env
```
This file is generated with strict permissions: **`chmod 600`** (readable/writable exclusively by `root`) inside directory `/etc/liteploy` (`chmod 700`).

```ini
LITEPLOY_ADDR=:8080
LITEPLOY_DATA_DIR=/var/lib/liteploy/data
LITEPLOY_CADDY_ADMIN=http://127.0.0.1:2019
LITEPLOY_SESSION_SECRET=e7b41f8... # Cryptographically generated 32+ bytes
LITEPLOY_LOG_LEVEL=info
LITEPLOY_LOG_JSON=true
```

> [!IMPORTANT]
> **Why the admin password is NOT in `.env`:**  
> Storing administrative passwords in environment files is a critical vulnerability—passwords can easily leak to sub-processes, crash traces, or process inspection tools (`/proc/*/environ`). LITEPLOY intentionally isolates credentials in an encrypted user store.

---

### 2. Initial Password Setup (First-Run Wizard)

1. On a fresh installation, no user account exists (`/var/lib/liteploy/data/config/users.json` is empty).
2. When accessing the server URL (`:8080`), LITEPLOY automatically routes you to the **Initial Setup Wizard** (`/setup`).
3. You set your custom administrative `username` and `password`.
4. The password is immediately hashed with **bcrypt (cost 12)** and written to persistent storage. Plaintext passwords are never logged or stored on disk.
5. **Permanent Lockdown:** Once created, the `/setup` endpoint is permanently locked. Any subsequent visit is automatically redirected to `/login`.

---

### 3. Changing & Resetting Passwords

#### Method A: Normal Change (Via Web Dashboard)
1. Log in and navigate to **Settings** (`/settings`).
2. Under **Admin Password**, enter your current password and your new password.
3. Protected with **CSRF tokens** and current password hash verification.

#### Method B: Emergency Recovery (Via Server Terminal)
If you forget your administrator password and cannot log in:
```bash
sudo liteploy reset-password admin YourNewSecurePassword123!
```
*Alternatively, delete the user configuration to re-trigger the initial setup wizard:*
```bash
sudo rm /var/lib/liteploy/data/config/users.json
sudo systemctl restart liteploy
```
*(Requires host SSH access, ensuring only verified server operators can perform recovery).*

---

### 4. Hardened Security Scenario (Step-by-Step Best Practice)

Follow this deployment procedure to achieve maximum security on a public VPS:

#### Step 1: Claim Initial Setup via SSH Port Forwarding
Prevent automated internet scanners from accessing the unauthenticated `/setup` wizard over public IP:
```bash
# On your local computer, open an encrypted SSH tunnel:
ssh -L 8080:localhost:8080 root@YOUR_VPS_IP
```
Then navigate to `http://localhost:8080/setup` in your local browser to safely claim the admin account.

#### Step 2: Configure Primary Domain & Automatic HTTPS
In **Setup Wizard Step 2**, configure your domain (e.g. `liteploy.example.com`) and point DNS A records to your VPS IP. Caddy will automatically provision Let's Encrypt TLS certificates. All login credentials and session cookies are now encrypted via HTTPS.

#### Step 3: Lock Host Firewall
Once Caddy reverse proxy is handling HTTPS traffic, close port 8080 to the public internet:
```bash
# Allow only SSH, HTTP, and HTTPS
sudo ufw allow 22/tcp
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw enable
```
Port 8080 (LITEPLOY core) and port 2019 (Caddy admin API) remain accessible locally while completely hidden from external scanners.

#### Step 4: Password Complexity
- Use passwords with 14+ characters combining uppercase, lowercase, numbers, and symbols.
- Store credentials in an encrypted password manager.

---

## 🔒 Security Policy

Security is a core priority for LITEPLOY. Please review our [SECURITY.md](SECURITY.md) for details on security architecture, Docker socket privileges, and instructions for reporting vulnerabilities.

---

## 🤝 Contributing

We welcome open-source contributions! Please read [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines on setting up your local environment, running tests, and submitting pull requests.

---

## 📄 License
 
This project is licensed under the **MIT License** — free and open for personal, commercial, and educational use. See the [LICENSE](LICENSE) file for details.

