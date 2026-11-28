# Updating & Upgrading LITEPLOY

LITEPLOY is packaged as a single binary and stores all application data, environment variables, users, and Caddy certificates separately on disk (`/var/lib/liteploy/data` and `/etc/liteploy/liteploy.env`). Updating LITEPLOY upgrades the control plane **without interrupting your running application containers**.

---

## 0. Before You Update (Recommended)

1. **Check your current version:**
   ```bash
   liteploy version
   ```
2. **Create a quick backup (optional, recommended before major updates):**
   - **Via Web Dashboard:** Go to **Settings** (`/settings`) → **Backup & Migration** → click **[ DOWNLOAD BACKUP ARCHIVE (.tar.gz) ]**.
   - **Via Terminal (Linux Server / Laptop):**
     ```bash
     sudo tar -czf ~/liteploy-backup-$(date +%Y%m%d).tar.gz /var/lib/liteploy/data /etc/liteploy/liteploy.env
     ```

---

## ⚡ Method 1: One-Command Automatic Update (Recommended)

On a Linux VPS, home PC server, or Linux laptop installed via the official installer (`systemd`), run:

```bash
curl -fsSL https://raw.githubusercontent.com/nuexn0x-9/liteploy/main/scripts/install.sh | sudo bash
```

To **force compiling the latest commit directly from `main`** (useful right after a new fix is pushed before a tagged GitHub Release is published):

```bash
curl -fsSL https://raw.githubusercontent.com/nuexn0x-9/liteploy/main/scripts/install.sh | sudo FORCE_BUILD=1 bash
```

**What this script automatically does:**
- Preserves your existing `LITEPLOY_SESSION_SECRET` in `/etc/liteploy/liteploy.env` (your sessions/config remain intact).
- Preserves all apps, volumes, env vars, domains, and users in `/var/lib/liteploy/data`.
- Replaces `/usr/local/bin/liteploy` with the latest binary.
- Reloads and restarts `liteploy.service` and verifies `/health`, Caddy Admin API (`:2019`), and `liteploy-network`.

---

## 🛠️ Method 2: Manual Update from Source (Server / Laptop with Git & Go)

If you prefer building and replacing the binary manually (for example on a local laptop, WSL, or custom server setup):

1. **Clone or pull the latest `main` branch:**
   ```bash
   git clone --depth 1 https://github.com/nuexn0x-9/liteploy.git /tmp/liteploy-src
   cd /tmp/liteploy-src
   ```
   *(If you already have the repository cloned locally, just run `git pull origin main` inside your repo folder.)*

2. **Build the new binary:**
   ```bash
   VERSION=$(git describe --tags --always 2>/dev/null || echo "latest")
   COMMIT=$(git rev-parse --short HEAD)
   go build -ldflags="-s -w -X 'github.com/liteploy/liteploy/internal/system.Version=${VERSION}' -X 'github.com/liteploy/liteploy/internal/system.CommitSHA=${COMMIT}'" -o /tmp/liteploy ./cmd/liteploy
   ```

3. **Replace the installed binary and restart the service:**
   - **If managed by `systemd` (Linux server / PC):**
     ```bash
     sudo systemctl stop liteploy
     sudo mv -f /tmp/liteploy /usr/local/bin/liteploy
     sudo chmod +x /usr/local/bin/liteploy
     sudo systemctl start liteploy
     ```
   - **If running directly in a terminal on your laptop:**
     Stop the running `liteploy` process (`Ctrl+C`), replace the binary with `/tmp/liteploy`, and start it again.

4. **Clean up temporary source files:**
   ```bash
   rm -rf /tmp/liteploy-src
   ```

---

## 📦 Method 3: Manual Prebuilt Binary Update (Linux Release)

If a tagged release binary is published on GitHub Releases:

1. **Download for your architecture (`amd64` or `arm64`):**
   ```bash
   # For x86_64 / amd64:
   curl -fsSL https://github.com/nuexn0x-9/liteploy/releases/latest/download/liteploy-linux-amd64 -o /tmp/liteploy

   # Or for ARM64 / aarch64 (e.g. Raspberry Pi / Oracle ARM):
   # curl -fsSL https://github.com/nuexn0x-9/liteploy/releases/latest/download/liteploy-linux-arm64 -o /tmp/liteploy

   chmod +x /tmp/liteploy
   ```
2. **Swap binary and restart:**
   ```bash
   sudo systemctl stop liteploy
   sudo mv -f /tmp/liteploy /usr/local/bin/liteploy
   sudo systemctl start liteploy
   ```

---

## 🐳 Method 4: Updating Docker-Based Installation

If you run LITEPLOY itself inside a Docker container (with `/var/lib/liteploy` mounted as a volume):

```bash
git pull origin main
docker build -t liteploy:latest .
docker stop liteploy && docker rm liteploy
docker run -d \
  --name liteploy \
  --restart unless-stopped \
  -p 8080:8080 \
  -v /var/lib/liteploy:/var/lib/liteploy \
  -v /var/run/docker.sock:/var/run/docker.sock \
  liteploy:latest
```

---

## ✅ Verifying the Update

After updating, confirm everything is healthy:

```bash
# 1. Confirm updated version & commit SHA
liteploy version

# 2. Check systemd service status
sudo systemctl status liteploy --no-pager

# 3. Check HTTP health endpoint
curl -s http://127.0.0.1:8080/health

# 4. Check running app containers & Caddy proxy
docker ps
```

> **Hard Refresh Browser Cache:** If you updated UI/CSS fixes, press `Ctrl+Shift+R` (Windows/Linux) or `Cmd+Shift+R` (macOS) in your browser to ensure the latest static CSS/JS assets are loaded.

> **Note:** Updating LITEPLOY does **not** stop or recreate your deployed application containers. All application state is preserved on disk and reconciled automatically upon startup.
