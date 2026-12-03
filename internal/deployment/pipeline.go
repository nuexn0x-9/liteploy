// Package deployment — Pipeline implements the complete build and run workflow
// for an Application deployment.
//
// Pipeline lifecycle:
//
//	PREPARING (fetch/clone source)
//	  ↓
//	BUILDING (docker build or pull)
//	  ↓
//	STARTING (create & start container)
//	  ↓
//	HEALTH_CHECK (verify readiness)
//	  ↓
//	ROUTING (configure Caddy proxy)
//	  ↓
//	SUCCESS (cleanup old container & temp files)
//
// Error handling:
//
//	If any step fails, the new container is cleaned up, the previous container
//	remains active (zero-downtime pattern), and the deployment is marked FAILED.
package deployment

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/liteploy/liteploy/internal/application"
	"github.com/liteploy/liteploy/internal/docker"
	"github.com/liteploy/liteploy/internal/git"
	"github.com/liteploy/liteploy/internal/proxy"
	"github.com/liteploy/liteploy/internal/storage"
)

// Pipeline coordinates Docker, Git, Storage, and Proxy to execute a deployment.
type Pipeline struct {
	store      *storage.Store
	dockerCli  docker.Engine
	proxyMgr   *proxy.Manager
	appSvc     *application.Service
	logger     *slog.Logger
	gitTimeout time.Duration
	buildTimeout time.Duration
	healthTimeout time.Duration
}

// NewPipeline creates a deployment Pipeline.
func NewPipeline(
	store *storage.Store,
	dockerCli docker.Engine,
	proxyMgr *proxy.Manager,
	appSvc *application.Service,
	logger *slog.Logger,
	gitTimeout, buildTimeout, healthTimeout time.Duration,
) *Pipeline {
	if logger == nil {
		logger = slog.Default()
	}
	if gitTimeout <= 0 {
		gitTimeout = 10 * time.Minute
	}
	if buildTimeout <= 0 {
		buildTimeout = 20 * time.Minute
	}
	if healthTimeout <= 0 {
		healthTimeout = 2 * time.Minute
	}

	return &Pipeline{
		store:         store,
		dockerCli:     dockerCli,
		proxyMgr:      proxyMgr,
		appSvc:        appSvc,
		logger:        logger,
		gitTimeout:    gitTimeout,
		buildTimeout:  buildTimeout,
		healthTimeout: healthTimeout,
	}
}

// Execute runs the complete deployment pipeline.
func (p *Pipeline) Execute(ctx context.Context, dep *Deployment, progress io.Writer) error {
	app, err := p.appSvc.Get(dep.AppID)
	if err != nil {
		return fmt.Errorf("pipeline: get app %q: %w", dep.AppID, err)
	}

	fmt.Fprintf(progress, "[liteploy] === Starting Deployment #%s for %s ===\n", dep.ID, app.Name)

	var newImageID string

	// -------------------------------------------------------------
	// Step 1: PREPARING (Source resolution)
	// -------------------------------------------------------------
	dep.Transition(StatusPreparing)
	dep.Stage = "preparing"
	fmt.Fprintf(progress, "[liteploy] Step 1/5: Preparing source (%s)...\n", app.Source.Type)

	var buildContextDir string
	var absBuildDir string
	var imageName string

	if dep.RollbackTo != "" {
		fmt.Fprintf(progress, "[liteploy] ROLLBACK INITIATED\n")
		fmt.Fprintf(progress, "[liteploy] Skipping build/pull. Reverting to Image: %s\n", dep.RollbackTo)
		imageName = dep.RollbackTo
	} else {
		switch app.Source.Type {
		case application.SourceGit:
		relBuildDir := filepath.Join("repos", app.ID)
		var err error
		absBuildDir, err = p.store.AbsPath(relBuildDir)
		if err != nil {
			return fmt.Errorf("prepare build dir: %w", err)
		}

		fmt.Fprintf(progress, "[liteploy] Synchronizing %s (branch: %s)...\n", app.Source.GitURL, app.Source.GitBranch)
		if app.Source.GitToken != "" {
			fmt.Fprintf(progress, "[liteploy] Git authentication: Personal Access Token (PAT) configured\n")
		} else if app.Source.GitSSHKey != "" {
			fmt.Fprintf(progress, "[liteploy] Git authentication: SSH Private Key configured\n")
		}

		cloneResult, err := git.Sync(ctx, git.CloneOptions{
			URL:       app.Source.GitURL,
			Branch:    app.Source.GitBranch,
			Depth:     1,
			TargetDir: absBuildDir,
			AuthToken: app.Source.GitToken,
			SSHKey:    app.Source.GitSSHKey,
			Timeout:   p.gitTimeout,
			Progress:  progress,
		})
		if err != nil {
			return fmt.Errorf("git sync: %w", err)
		}

		dep.CommitSHA = cloneResult.CommitSHA
		imageName = fmt.Sprintf("liteploy-%s:%s", app.ID, dep.ID)
		fmt.Fprintf(progress, "[liteploy] Synced commit %s\n", cloneResult.CommitSHA)

		// Monorepo support: resolve build context safely
		if app.Source.BuildContext != "" {
			ctxDir, err := safePathJoin(absBuildDir, app.Source.BuildContext)
			if err != nil {
				return fmt.Errorf("invalid build context: %w", err)
			}
			buildContextDir = ctxDir
			fmt.Fprintf(progress, "[liteploy] Monorepo BuildContext: %s\n", app.Source.BuildContext)
		} else if app.Source.ServicePath != "" {
			svcDir, err := safePathJoin(absBuildDir, app.Source.ServicePath)
			if err != nil {
				return fmt.Errorf("invalid service path: %w", err)
			}
			buildContextDir = svcDir
			fmt.Fprintf(progress, "[liteploy] Monorepo ServicePath: %s\n", app.Source.ServicePath)
		} else {
			buildContextDir = absBuildDir
		}

	case application.SourceImage:
		imageName = app.Source.ImageRef
		fmt.Fprintf(progress, "[liteploy] Using Docker image: %s\n", imageName)

	case application.SourceCompose:
		return fmt.Errorf("compose deployment pipeline not implemented in this phase")

	default:
		return fmt.Errorf("unsupported source type: %s", app.Source.Type)
	}
	}

	// -------------------------------------------------------------
	// Step 2: BUILDING (Image creation / pull)
	// -------------------------------------------------------------
	// Load application environment variables for both build-time (e.g. Next.js NEXT_PUBLIC_*)
	// and runtime container environment.
	var envVars map[string]string
	envPath := filepath.Join("applications", app.ID, "env.json")
	if err := p.store.ReadJSON(envPath, &envVars); err != nil || envVars == nil {
		envVars = make(map[string]string)
	}

	if dep.RollbackTo == "" {
		dep.Transition(StatusBuilding)
		dep.Stage = "building"
		fmt.Fprintf(progress, "[liteploy] Step 2/5: Building/pulling image...\n")

		if app.Source.Type == application.SourceGit {
			dockerfile := app.Source.DockerfilePath
			if dockerfile == "" {
				dockerfile = "Dockerfile"
			}
			// Security check: ensure Dockerfile path does not escape buildContextDir or repository
			dockerfilePath, err := safePathJoin(buildContextDir, dockerfile)
			if err != nil {
				return fmt.Errorf("invalid dockerfile path: %w", err)
			}
			if _, err := safePathJoin(absBuildDir, dockerfilePath); err != nil {
				return fmt.Errorf("dockerfile escapes repository: %w", err)
			}

			// For Next.js, Nuxt, Vite, React, etc., build-time env vars (e.g. NEXT_PUBLIC_API_URL=/api)
			// must be present during `npm run build`. We inject both .env/.env.production and Docker BuildArgs.
			if len(envVars) > 0 {
				var envContent strings.Builder
				for k, v := range envVars {
					envContent.WriteString(fmt.Sprintf("%s=%s\n", k, v))
				}
				envBytes := []byte(envContent.String())
				envDot := filepath.Join(buildContextDir, ".env")
				envProd := filepath.Join(buildContextDir, ".env.production")
				_ = os.WriteFile(envDot, envBytes, 0600)
				_ = os.WriteFile(envProd, envBytes, 0600)
				fmt.Fprintf(progress, "[liteploy] Injected %d build-time environment variables (.env / .env.production)\n", len(envVars))
			}

			fmt.Fprintf(progress, "[liteploy] Building Dockerfile: %s\n", dockerfile)
			imgID, err := p.dockerCli.BuildImage(ctx, docker.BuildOptions{
				ContextDir:     buildContextDir,
				DockerfilePath: dockerfile,
				Tags:           []string{imageName},
				BuildArgs:      envVars,
				NoCache:        false,
			}, progress)
			if err != nil {
				return fmt.Errorf("docker build: %w", err)
			}
			newImageID = imgID
			dep.ImageID = imgID
			fmt.Fprintf(progress, "[liteploy] Build complete. Image: %s\n", imgID)
		} else if app.Source.Type == application.SourceImage {
			var regAuth *docker.RegistryAuth
			if app.Source.RegistryAuth != nil {
				regAuth = &docker.RegistryAuth{
					ServerAddress: app.Source.RegistryAuth.ServerAddress,
					Username:      app.Source.RegistryAuth.Username,
					Password:      app.Source.RegistryAuth.Password,
				}
			}
			fmt.Fprintf(progress, "[liteploy] Pulling %s...\n", imageName)
			if err := p.dockerCli.PullImageWithAuth(ctx, imageName, regAuth, progress); err != nil {
				return fmt.Errorf("docker pull: %w", err)
			}
			newImageID = imageName
			dep.ImageID = imageName
			fmt.Fprintf(progress, "[liteploy] Pull complete.\n")
		}
	} else {
		newImageID = dep.RollbackTo
		dep.ImageID = dep.RollbackTo
	}

	// -------------------------------------------------------------
	// Step 3: STARTING (Container creation & start)
	// -------------------------------------------------------------
	dep.Transition(StatusStarting)
	dep.Stage = "starting"
	fmt.Fprintf(progress, "[liteploy] Step 3/5: Creating and starting container...\n")

	// Project-level network isolation:
	// If application belongs to a project, isolate inside liteploy-project-{project_id}.
	// Otherwise, fallback to the global internal network liteploy-network.
	networkName := proxy.LiteployNetwork
	if app.ProjectID != "" {
		networkName = fmt.Sprintf("liteploy-project-%s", app.ProjectID)
	}

	if p.dockerCli != nil {
		if _, err := p.dockerCli.EnsureNetwork(ctx, networkName); err != nil {
			p.logger.Warn("pipeline: ensure network warning", "network", networkName, "error", err)
		}
	}

	baseContainerName := fmt.Sprintf("liteploy-%s-%s", app.ID, dep.ID)
	containerName := p.resolveContainerName(ctx, baseContainerName, app.ContainerID, progress)
	// Canonical identity: liteploy-app-{appID}
	canonicalAlias := fmt.Sprintf("liteploy-app-%s", app.ID)
	// Compatibility identity: liteploy-{appID}
	compatAlias := fmt.Sprintf("liteploy-%s", app.ID)
	// Friendly DNS alias: lowercase application name
	friendlyAlias := strings.ToLower(app.Name)
	aliases := []string{canonicalAlias, compatAlias, friendlyAlias}

	labels := app.ManagedLabels()
	labels["liteploy.deployment_id"] = dep.ID

	// Create runtime environment variables list
	var envList []string
	for k, v := range envVars {
		envList = append(envList, fmt.Sprintf("%s=%s", k, v))
	}

	var memMB int64
	var cpus float64
	if app.ResourceLimits != nil {
		memMB = app.ResourceLimits.MemoryMB
		cpus = app.ResourceLimits.CPUs
	}

	var binds []string
	for _, vol := range app.Volumes {
		binds = append(binds, fmt.Sprintf("%s:%s", vol.HostPath, vol.ContainerPath))
	}

	var cmdArgs []string
	if strings.TrimSpace(app.StartCommand) != "" {
		parsedCmd, err := application.ParseStartCommand(app.StartCommand)
		if err != nil {
			return fmt.Errorf("invalid start_command: %w", err)
		}
		cmdArgs = parsedCmd
		fmt.Fprintf(progress, "[liteploy] Custom start command: %s\n", app.StartCommand)
	}

	spec := docker.ContainerSpec{
		Name:           containerName,
		Image:          imageName,
		Cmd:            cmdArgs,
		Env:            envList,
		Labels:         labels,
		Binds:          binds,
		ContainerPort:  app.Port,
		HostPort:       0, // no host port needed — Caddy reaches container via Docker DNS
		NetworkName:    networkName,
		NetworkAliases: aliases,
		MemoryMB:       memMB,
		CPUs:           cpus,
		RestartPolicy:  "unless-stopped",
	}
	containerID, err := p.dockerCli.CreateContainer(ctx, spec)
	if err != nil && isContainerNameConflict(err) {
		spec.Name = fmt.Sprintf("%s-%d", containerName, time.Now().UnixNano()%100000)
		fmt.Fprintf(progress, "[liteploy] Container name %s conflict; retrying as %s\n", containerName, spec.Name)
		containerID, err = p.dockerCli.CreateContainer(ctx, spec)
	}
	if err != nil {
		return fmt.Errorf("create container: %w", err)
	}
	dep.ContainerID = containerID

	fmt.Fprintf(progress, "[liteploy] Container created: %s. Starting...\n", shortContainerID(containerID))
	if err := p.dockerCli.StartContainer(ctx, containerID); err != nil {
		// Cleanup created container
		_ = p.dockerCli.RemoveContainer(context.Background(), containerID, true)
		return fmt.Errorf("start container: %w", err)
	}

	// -------------------------------------------------------------
	// Step 4: HEALTH_CHECK (Wait for readiness)
	// -------------------------------------------------------------
	dep.Transition(StatusHealthCheck)
	dep.Stage = "health_check"
	fmt.Fprintf(progress, "[liteploy] Step 4/5: Running health checks...\n")

	if err := p.waitForHealth(ctx, containerID, app); err != nil {
		fmt.Fprintf(progress, "[liteploy] Health check failed: %v. Cleaning up new container.\n", err)
		_ = p.dockerCli.StopContainer(context.Background(), containerID, 5)
		_ = p.dockerCli.RemoveContainer(context.Background(), containerID, true)
		return fmt.Errorf("health check failed: %w", err)
	}
	fmt.Fprintf(progress, "[liteploy] Container is healthy.\n")

	// -------------------------------------------------------------
	// Step 5: ROUTING (Configure Caddy reverse proxy)
	// -------------------------------------------------------------
	dep.Transition(StatusRouting)
	dep.Stage = "routing"
	fmt.Fprintf(progress, "[liteploy] Step 5/5: Configuring reverse proxy routes...\n")

	// Service Type Enforcement: worker and internal services must NEVER expose public ingress routes
	if app.ServiceType == application.ServiceTypeWorker || app.ServiceType == application.ServiceTypeInternal {
		fmt.Fprintf(progress, "[liteploy] Service type is %q (internal/worker only). Skipping Caddy ingress routing.\n", app.ServiceType)
	} else if len(app.Domains) > 0 && app.Port > 0 && p.proxyMgr != nil {
		// Ensure Caddy container (liteploy-caddy) is connected to the project network
		// if this container is isolated on a dedicated project network.
		if p.dockerCli != nil && networkName != proxy.LiteployNetwork {
			if err := p.dockerCli.ConnectNetwork(ctx, networkName, "liteploy-caddy", nil); err != nil {
				p.logger.Warn("pipeline: connect caddy to project network warning", "network", networkName, "error", err)
			}
		}

		// Caddy resolves the canonical alias via Docker DNS.
		// Format: liteploy-app-{appID}:{containerPort}
		upstream := fmt.Sprintf("liteploy-app-%s:%d", app.ID, app.Port)
		fmt.Fprintf(progress, "[liteploy] Routing %v -> %s (Docker DNS)\n", app.Domains, upstream)
		
		newRoute := &proxy.Route{
			AppID:    app.ID,
			Domains:  app.Domains,
			Upstream: upstream,
		}

		if err := proxy.ValidateRoute(newRoute); err != nil {
			fmt.Fprintf(progress, "[liteploy] Route validation error: %v. Aborting.\n", err)
			_ = p.dockerCli.StopContainer(context.Background(), containerID, 5)
			_ = p.dockerCli.RemoveContainer(context.Background(), containerID, true)
			return fmt.Errorf("route validation failed: %w", err)
		}

		if err := p.proxyMgr.UpsertRoute(ctx, newRoute); err != nil {
			p.logger.Error("pipeline: caddy route update error", "app_id", app.ID, "error", err)
			fmt.Fprintf(progress, "[liteploy] Caddy routing failed: %v. Rolling back container.\n", err)
			_ = p.dockerCli.StopContainer(context.Background(), containerID, 5)
			_ = p.dockerCli.RemoveContainer(context.Background(), containerID, true)
			return fmt.Errorf("caddy proxy configuration failed: %w", err)
		}
		fmt.Fprintf(progress, "[liteploy] Proxy routing active and verified.\n")
	} else if len(app.Domains) == 0 {
		fmt.Fprintf(progress, "[liteploy] No domains configured, skipping proxy routing.\n")
	}


	// -------------------------------------------------------------
	// SUCCESS & Zero-downtime Old Container Cleanup
	// -------------------------------------------------------------
	oldContainerID := app.ContainerID
	dep.OldContainerID = oldContainerID

	// Update application state
	app.Status = application.StatusRunning
	app.ContainerID = containerID
	if newImageID != "" {
		app.ImageID = newImageID
	}
	app.LastDeploymentID = dep.ID
	app.NetworkName = networkName
	_ = p.appSvc.Update(ctx, app)

	// Clean up old container now that the new one is healthy and routing is switched
	if oldContainerID != "" && oldContainerID != containerID {
		fmt.Fprintf(progress, "[liteploy] Stopping and removing previous container: %s\n", shortContainerID(oldContainerID))
		_ = p.dockerCli.StopContainer(context.Background(), oldContainerID, 10)
		_ = p.dockerCli.RemoveContainer(context.Background(), oldContainerID, true)
	}

	dep.Succeed()
	fmt.Fprintf(progress, "[liteploy] === Deployment #%s Successful (duration: %.1fs) ===\n", dep.ID, dep.Duration)
	return nil
}

// waitForHealth monitors the container until it is running and responding.
func (p *Pipeline) waitForHealth(ctx context.Context, containerID string, app *application.Application) error {
	deadline := time.Now().Add(p.healthTimeout)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	httpClient := &http.Client{Timeout: 2 * time.Second}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-ticker.C:
			if now.After(deadline) {
				return fmt.Errorf("timeout waiting for container readiness after %v", p.healthTimeout)
			}

			info, err := p.dockerCli.InspectContainer(ctx, containerID)
			if err != nil {
				return fmt.Errorf("inspect container: %w", err)
			}

			if info.Status == "exited" || info.Status == "dead" {
				return fmt.Errorf("container exited prematurely with code %d", info.ExitCode)
			}

			if info.Status == "running" {
				// Wait for Docker's native healthcheck if configured
				if info.Health == "healthy" {
					return nil
				}
				if info.Health == "unhealthy" {
					return fmt.Errorf("docker container healthcheck status: unhealthy")
				}

				// If custom HTTP healthcheck is defined, ping it
				if app.HealthcheckPath != "" && app.Port > 0 && info.IPAddress != "" {
					url := fmt.Sprintf("http://%s:%d%s", info.IPAddress, app.Port, app.HealthcheckPath)
					req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
					if err == nil {
						resp, err := httpClient.Do(req)
						if err == nil {
							resp.Body.Close()
							if resp.StatusCode >= 200 && resp.StatusCode < 400 {
								return nil // Healthy!
							}
						}
					}
					continue // Try again on next tick
				}

				// If no health checks defined, just ensure it stays running.
				if info.Health == "" && app.HealthcheckPath == "" {
					return nil
				}
			}
		}
	}
}

// checkTCPDial verifies TCP port connectivity.
func checkTCPDial(hostPort string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", hostPort, timeout)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// checkHTTPGet verifies HTTP response from a health URL.
func checkHTTPGet(url string, timeout time.Duration) bool {
	client := http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 400
}

// safePathJoin securely resolves a subpath within baseDir, preventing path traversal
// and symlink escapes outside baseDir.
func safePathJoin(baseDir, subPath string) (string, error) {
	cleanBase := filepath.Clean(baseDir)
	if subPath == "" {
		return cleanBase, nil
	}
	target := filepath.Clean(filepath.Join(cleanBase, subPath))
	rel, err := filepath.Rel(cleanBase, target)
	if err != nil || strings.HasPrefix(rel, "..") || strings.Contains(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("security violation: path %q attempts to escape repository directory", subPath)
	}

	// Canonical symlink validation: evaluate real path on disk to prevent symlink escapes
	realBase, err := filepath.EvalSymlinks(cleanBase)
	if err != nil {
		realBase = cleanBase
	}

	// Check target or its existing ancestor to ensure symlink traversal does not escape baseDir
	curr := target
	for {
		realCurr, err := filepath.EvalSymlinks(curr)
		if err == nil {
			relReal, err := filepath.Rel(realBase, realCurr)
			if err != nil || strings.HasPrefix(relReal, "..") || strings.Contains(relReal, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("security violation: path %q contains symlinks escaping repository directory (%s)", subPath, realCurr)
			}
			break
		}
		parent := filepath.Dir(curr)
		if parent == curr || parent == "." {
			break
		}
		curr = parent
	}

	return target, nil
}

func shortContainerID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func isContainerNameConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already in use") || strings.Contains(msg, "conflict")
}

// resolveContainerName ensures container creation never fails due to a stale or
// colliding Docker container name:
//   - If an existing container with baseName is the active container (zero-downtime),
//     a unique suffix is chosen so the active container stays untouched until healthcheck passes.
//   - If an existing container with baseName is stale/orphaned (not activeContainerID),
//     it is stopped and removed first so baseName can be reused cleanly.
func (p *Pipeline) resolveContainerName(ctx context.Context, baseName, activeContainerID string, progress io.Writer) string {
	containers, err := p.dockerCli.ListContainers(ctx, docker.ListContainersOptions{All: true})
	if err != nil {
		return baseName
	}

	byName := make(map[string]docker.ContainerSummary, len(containers))
	for _, c := range containers {
		name := strings.TrimPrefix(c.Name, "/")
		if name != "" {
			byName[name] = c
		}
	}

	existing, exists := byName[baseName]
	if !exists {
		return baseName
	}

	// Never remove the active running container before healthcheck passes!
	if activeContainerID != "" && existing.ID == activeContainerID {
		for i := 2; i <= 100; i++ {
			candidate := fmt.Sprintf("%s-r%d", baseName, i)
			if _, taken := byName[candidate]; !taken {
				fmt.Fprintf(progress, "[liteploy] Container name %s belongs to active container; using %s\n", baseName, candidate)
				return candidate
			}
		}
		return fmt.Sprintf("%s-%d", baseName, time.Now().UnixNano()%100000)
	}

	// Stale/orphaned container with the same name: clean it up before recreating.
	fmt.Fprintf(progress, "[liteploy] Removing stale container %s (%s) before deploy...\n", baseName, shortContainerID(existing.ID))
	_ = p.dockerCli.StopContainer(ctx, existing.ID, 5)
	if rmErr := p.dockerCli.RemoveContainer(ctx, existing.ID, true); rmErr == nil {
		return baseName
	}

	// Fallback if removal failed for any reason.
	for i := 2; i <= 100; i++ {
		candidate := fmt.Sprintf("%s-r%d", baseName, i)
		if _, taken := byName[candidate]; !taken {
			return candidate
		}
	}
	return fmt.Sprintf("%s-%d", baseName, time.Now().UnixNano()%100000)
}
