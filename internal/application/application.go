// Package application defines the Application domain model and its persistence.
//
// An Application is the core unit managed by LITEPLOY: a named deployable
// workload with a source (Git / image / Compose), domain bindings, environment
// variables, and a health state.
package application

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// SourceType identifies how an Application gets its workload.
type SourceType string

const (
	SourceGit     SourceType = "git"
	SourceImage   SourceType = "image"
	SourceCompose SourceType = "compose"
)

// Status is the runtime health state of an Application.
type Status string

const (
	StatusUnknown   Status = "unknown"
	StatusCreated   Status = "created"
	StatusRunning   Status = "running"
	StatusStopped   Status = "stopped"
	StatusDeploying Status = "deploying"
	StatusFailed    Status = "failed"
)

// Application is the persisted representation of a managed workload.
// Fields are exported for JSON serialization.
type Application struct {
	// ID is a short, human-readable unique identifier (e.g. "app-001").
	// It is used as the directory name under applications/.
	ID string `json:"id"`

	// Name is a human-readable label.
	Name string `json:"name"`

	// CreatedAt is set once on creation.
	CreatedAt time.Time `json:"created_at"`

	// UpdatedAt is refreshed on every mutation.
	UpdatedAt time.Time `json:"updated_at"`

	// Source describes where the application comes from.
	Source Source `json:"source"`

	// ProjectID links this application to an optional parent project.
	ProjectID string `json:"project_id,omitempty"`

	// ServiceType categorizes the workload.
	ServiceType ServiceType `json:"service_type,omitempty"`

	// Status is the current runtime state. This is derived from Docker state
	// on startup and updated by the deployment engine.
	Status Status `json:"status"`

	// Domains is the list of domain names routed to this Application.
	Domains []string `json:"domains,omitempty"`

	// Port is the container port LITEPLOY routes traffic to.
	Port int `json:"port"`

	// ContainerID is the current Docker container ID (empty if not running).
	ContainerID string `json:"container_id,omitempty"`

	// ImageID is the current Docker image ID.
	ImageID string `json:"image_id,omitempty"`

	// LastDeploymentID is the ID of the most recent deployment.
	LastDeploymentID string `json:"last_deployment_id,omitempty"`

	// HealthcheckPath is an optional HTTP path (e.g. "/health") used by the deployment
	// pipeline to verify the container is ready before switching traffic.
	HealthcheckPath string `json:"healthcheck_path,omitempty"`

	// NetworkName is the Docker network this application is attached to.
	NetworkName string `json:"network_name,omitempty"`

	// Labels is a map of extra Docker labels applied to the container.
	// Always includes "liteploy.app_id" = ID for recovery after restart.
	Labels map[string]string `json:"labels,omitempty"`

	// WebhookSecret is the HMAC secret for this application's webhook endpoint.
	// Stored hashed or as an opaque token — never logged.
	WebhookSecret string `json:"webhook_secret,omitempty"`

	// ResourceLimits optionally caps container resource usage.
	ResourceLimits *ResourceLimits `json:"resource_limits,omitempty"`

	// Volumes defines host-to-container directory mappings for persistent storage.
	Volumes []Volume `json:"volumes,omitempty"`

	// StartCommand optionally overrides the container's default ENTRYPOINT/CMD.
	StartCommand string `json:"start_command,omitempty"`
}

// ServiceType indicates whether the workload is web, api, worker, or internal microservice.
type ServiceType string

const (
	ServiceTypeWeb      ServiceType = "web"
	ServiceTypeAPI      ServiceType = "api"
	ServiceTypeWorker   ServiceType = "worker"
	ServiceTypeInternal ServiceType = "internal"
)

// Volume defines a persistent storage mapping.
type Volume struct {
	HostPath      string `json:"host_path"`
	ContainerPath string `json:"container_path"`
}

// Source describes where an application's workload comes from.
type Source struct {
	Type SourceType `json:"type"`

	// Git source
	GitURL         string `json:"git_url,omitempty"`
	GitBranch      string `json:"git_branch,omitempty"`
	DockerfilePath string `json:"dockerfile_path,omitempty"` // default "Dockerfile"
	ServicePath    string `json:"service_path,omitempty"`    // Monorepo service subfolder
	BuildContext   string `json:"build_context,omitempty"`   // Relative build context directory
	GitAuthType    string `json:"git_auth_type,omitempty"`    // "none", "token", "ssh_key"
	GitToken       string `json:"git_token,omitempty"`        // Personal Access Token / password
	GitSSHKey      string `json:"git_ssh_key,omitempty"`      // Private SSH key

	// Image source
	ImageRef     string        `json:"image_ref,omitempty"` // e.g. "nginx:latest"
	RegistryAuth *RegistryAuth `json:"registry_auth,omitempty"`

	// Compose source (raw YAML content stored separately, referenced here)
	ComposeFile string `json:"compose_file,omitempty"` // relative path to compose yaml
}

// RegistryAuth contains credentials for private Docker registries.
type RegistryAuth struct {
	ServerAddress string `json:"server_address,omitempty"` // e.g. "https://index.docker.io/v1/" or "ghcr.io"
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
}

// ResourceLimits caps Docker container resources.
type ResourceLimits struct {
	MemoryMB int64   `json:"memory_mb,omitempty"` // 0 = no limit
	CPUs     float64 `json:"cpus,omitempty"`      // 0 = no limit
}

// appNameRe validates application names: alphanumeric, hyphens, underscores, 1-64 chars.
var appNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}[a-zA-Z0-9]$|^[a-zA-Z0-9]$`)

// Validate checks Application fields for correctness.
// Call before persisting or deploying.
func (a *Application) Validate() error {
	var errs []string

	if a.ID == "" {
		errs = append(errs, "id is required")
	}

	if a.Name == "" {
		errs = append(errs, "name is required")
	} else if !appNameRe.MatchString(a.Name) {
		errs = append(errs, "name must be 1-64 alphanumeric/hyphen/underscore characters")
	}

	if err := validateSource(a.Source); err != nil {
		errs = append(errs, "source: "+err.Error())
	}

	if a.Port < 0 || a.Port > 65535 {
		errs = append(errs, fmt.Sprintf("port %d is invalid", a.Port))
	}

	// ServiceType validation & domain rules
	if a.ServiceType == "" {
		a.ServiceType = ServiceTypeWeb
	}
	switch a.ServiceType {
	case ServiceTypeWeb, ServiceTypeAPI, ServiceTypeWorker, ServiceTypeInternal:
	default:
		errs = append(errs, fmt.Sprintf("invalid service_type %q (must be web, api, worker, or internal)", a.ServiceType))
	}

	if (a.ServiceType == ServiceTypeWorker || a.ServiceType == ServiceTypeInternal) && len(a.Domains) > 0 {
		errs = append(errs, fmt.Sprintf("service type %q cannot have public domain routes", a.ServiceType))
	}

	a.StartCommand = strings.TrimSpace(a.StartCommand)
	if a.StartCommand != "" {
		if _, err := ParseStartCommand(a.StartCommand); err != nil {
			errs = append(errs, "start_command: "+err.Error())
		}
	}

	for _, d := range a.Domains {
		host, _, err := ParseDomainRoute(d)
		if err != nil {
			errs = append(errs, fmt.Sprintf("domain entry %q: %v", d, err))
			continue
		}
		if err := validateDomain(host); err != nil {
			errs = append(errs, fmt.Sprintf("domain %q: %v", host, err))
		}
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// ManagedLabels returns the Docker labels that LITEPLOY always applies,
// allowing containers to be identified after a LITEPLOY restart.
func (a *Application) ManagedLabels() map[string]string {
	return map[string]string{
		"liteploy.app_id":   a.ID,
		"liteploy.app_name": a.Name,
		"liteploy.managed":  "true",
	}
}

// validateRelativeSubpath ensures that a path is relative and does not contain path traversal (e.g. "..").
func validateRelativeSubpath(p, fieldName string) error {
	if p == "" {
		return nil
	}
	// Disallow absolute paths (POSIX / or Windows C:\ or \\)
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") || (len(p) > 1 && p[1] == ':') {
		return fmt.Errorf("%s must be a relative path, got %q", fieldName, p)
	}
	cleaned := filepath.Clean(p)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "..\\") {
		return fmt.Errorf("%s contains illegal path traversal: %q", fieldName, p)
	}
	return nil
}

// validateSource checks that a Source has consistent, valid fields.
func validateSource(s Source) error {
	switch s.Type {
	case SourceGit:
		if s.GitURL == "" {
			return errors.New("git_url is required for git source")
		}
		// Basic URL safety check — no shell metacharacters.
		if strings.ContainsAny(s.GitURL, ";|&`$(){}[]<>\\\"'") {
			return errors.New("git_url contains disallowed characters")
		}
		// Prevent obvious SSRF / local path abuse.
		lower := strings.ToLower(s.GitURL)
		if !strings.HasPrefix(lower, "https://") &&
			!strings.HasPrefix(lower, "http://") &&
			!strings.HasPrefix(lower, "git@") &&
			!strings.HasPrefix(lower, "ssh://") {
			return errors.New("git_url must use https://, http://, git@, or ssh:// scheme")
		}

		if err := validateRelativeSubpath(s.ServicePath, "service_path"); err != nil {
			return err
		}
		if err := validateRelativeSubpath(s.BuildContext, "build_context"); err != nil {
			return err
		}
		if err := validateRelativeSubpath(s.DockerfilePath, "dockerfile_path"); err != nil {
			return err
		}


	case SourceImage:
		if s.ImageRef == "" {
			return errors.New("image_ref is required for image source")
		}
		if strings.ContainsAny(s.ImageRef, ";|&`$()") {
			return errors.New("image_ref contains disallowed characters")
		}
	case SourceCompose:
		// Compose file path is validated when the file is stored.
	case "":
		return errors.New("source type is required")
	default:
		return fmt.Errorf("unknown source type %q", s.Type)
	}
	return nil
}

// domainRe validates domain/subdomain names.
var domainRe = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}$`)

// validateDomain checks a single domain name.
func validateDomain(d string) error {
	if len(d) > 253 {
		return errors.New("domain too long (max 253 chars)")
	}
	if !domainRe.MatchString(d) {
		return errors.New("invalid domain format")
	}
	return nil
}

// ParseDomainRoute parses a domain entry string which can be a domain only ("example.com"),
// or a domain with path ("example.com/api/*", "example.com/assets/*", "example.com/api").
// Returns normalized host (lowercase, without scheme or trailing slashes) and normalized path.
func ParseDomainRoute(entry string) (host string, path string, err error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return "", "", errors.New("domain cannot be empty")
	}

	// Strip http:// or https:// if user pasted a full URL
	lower := strings.ToLower(entry)
	if strings.HasPrefix(lower, "http://") {
		entry = entry[7:]
	} else if strings.HasPrefix(lower, "https://") {
		entry = entry[8:]
	}

	var rawHost, rawPath string
	if idx := strings.Index(entry, "/"); idx != -1 {
		rawHost = entry[:idx]
		rawPath = entry[idx:]
	} else {
		rawHost = entry
		rawPath = "/*"
	}

	rawHost = strings.TrimSpace(strings.ToLower(rawHost))
	// Strip port if present in hostname (e.g. example.com:80)
	if strings.Contains(rawHost, ":") {
		parts := strings.Split(rawHost, ":")
		rawHost = parts[0]
	}

	normPath := NormalizePath(rawPath)
	return rawHost, normPath, nil
}

// NormalizePath normalizes a URL path pattern.
// E.g. "" -> "/*", "/" -> "/*", "/*" -> "/*", "/api" -> "/api/*", "/api/" -> "/api/*", "/api/*" -> "/api/*".
func NormalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" || p == "/*" {
		return "/*"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if strings.HasSuffix(p, "/*") {
		cleanPrefix := strings.TrimSuffix(p, "/*")
		cleanPrefix = strings.TrimRight(cleanPrefix, "/")
		if cleanPrefix == "" {
			return "/*"
		}
		return cleanPrefix + "/*"
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/*"
	}
	return p + "/*"
}

// ParseStartCommand parses an optional container start command string into an argv slice
// suitable for Docker's ContainerConfig.Cmd.
//
// Plain commands (e.g. `npm run start` or `uvicorn main:app --port 8000`) are split into
// direct exec args so the process runs cleanly as PID 1. Compound shell commands containing
// unquoted shell operators (&&, ||, ;, |, >, <) or variable expansion ($VAR) are wrapped
// with `/bin/sh -c <command>` so they evaluate naturally inside the container.
func ParseStartCommand(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if strings.ContainsAny(trimmed, "\x00\r\n") {
		return nil, errors.New("start command cannot contain newlines or null bytes")
	}

	var args []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false
	needsShell := false

	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]

		if inSingle {
			if ch == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(ch)
			}
			continue
		}

		if inDouble {
			if ch == '\\' && i+1 < len(trimmed) {
				next := trimmed[i+1]
				if next == '"' || next == '\\' || next == '$' {
					cur.WriteByte(next)
					i++
					continue
				}
			}
			if ch == '$' {
				needsShell = true
			}
			if ch == '"' {
				inDouble = false
			} else {
				cur.WriteByte(ch)
			}
			continue
		}

		switch ch {
		case ' ', '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case '\\':
			if i+1 >= len(trimmed) {
				return nil, errors.New("trailing backslash in start command")
			}
			inToken = true
			cur.WriteByte(trimmed[i+1])
			i++
		case ';', '|', '&', '>', '<', '$', '`':
			needsShell = true
			inToken = true
			cur.WriteByte(ch)
		default:
			inToken = true
			cur.WriteByte(ch)
		}
	}

	if inSingle || inDouble {
		return nil, errors.New("unclosed quote in start command")
	}
	if inToken {
		args = append(args, cur.String())
	}
	if len(args) == 0 {
		return nil, nil
	}
	if needsShell {
		return []string{"/bin/sh", "-c", trimmed}, nil
	}
	return args, nil
}

