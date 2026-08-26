package start

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/SKE-Labs/lightrace-cli/internal/config"
	"github.com/SKE-Labs/lightrace-cli/internal/docker"
	"github.com/SKE-Labs/lightrace-cli/internal/gateway"
	"github.com/SKE-Labs/lightrace-cli/internal/prompt"
	"golang.org/x/crypto/bcrypt"
)

type Options struct {
	IgnoreHealthCheck bool
	Exclude           []string
	Pull              string
}

// Validate checks if options are valid.
func (o Options) Validate() error {
	return docker.ValidatePullPolicy(o.Pull)
}

// NormalizedPull returns the effective pull policy, defaulting to "missing".
func (o Options) NormalizedPull() string {
	if o.Pull == "" {
		return docker.PullMissing
	}
	return o.Pull
}

func isExcluded(name string, exclude []string) bool {
	for _, e := range exclude {
		if e == name {
			return true
		}
	}
	return false
}

// ImagesForConfig returns the list of images required for the given config,
// filtered by excluded services. It deduplicates images and respects custom
// backend/frontend overrides.
func ImagesForConfig(cfg *config.Config, exclude []string) []string {
	var images []string

	if !isExcluded("postgres", exclude) {
		images = append(images, config.PostgresImage)
	}
	if !isExcluded("redis", exclude) {
		images = append(images, config.RedisImage)
	}
	if !isExcluded("postgres", exclude) {
		images = append(images, config.DefaultMigratorImage)
	}
	if !isExcluded("backend", exclude) {
		images = append(images, cfg.BackendImage())
	}
	if !isExcluded("frontend", exclude) {
		images = append(images, cfg.FrontendImage())
	}
	if !isExcluded("caddy", exclude) {
		images = append(images, config.CaddyImage)
	}

	// Deduplicate while preserving order
	seen := make(map[string]struct{}, len(images))
	uniq := make([]string, 0, len(images))
	for _, img := range images {
		if _, ok := seen[img]; ok {
			continue
		}
		seen[img] = struct{}{}
		uniq = append(uniq, img)
	}
	return uniq
}

func Run(ctx context.Context, cfg *config.Config, opts Options) error {
	// 0. First-time user setup
	if !cfg.UserConfigured() {
		if err := promptUserSetup(cfg); err != nil {
			return fmt.Errorf("user setup: %w", err)
		}
	}

	if err := opts.Validate(); err != nil {
		return err
	}

	networkName := docker.NetworkName(cfg.ProjectID)

	// 1. Ensure Docker network
	fmt.Println("Creating network...")
	if err := docker.EnsureNetwork(ctx, cfg.ProjectID); err != nil {
		return fmt.Errorf("network: %w", err)
	}

	// 2. Pull images (cached, respecting pull policy and excludes)
	fmt.Println("Pulling images...")
	images := ImagesForConfig(cfg, opts.Exclude)
	if len(images) > 0 {
		if err := docker.PullImagesWithClient(ctx, images, opts.NormalizedPull()); err != nil {
			return err
		}
	}

	// 3. Start PostgreSQL
	if !isExcluded("postgres", opts.Exclude) {
		fmt.Println("Starting PostgreSQL...")
		ports := map[string]string{}
		if cfg.DB.Port > 0 {
			ports["5432/tcp"] = fmt.Sprintf("%d", cfg.DB.Port)
		}
		if _, err := docker.RunContainer(ctx, docker.RunConfig{
			ProjectID:    cfg.ProjectID,
			Service:      "db",
			Image:        config.PostgresImage,
			NetworkName:  networkName,
			NetworkAlias: "lightrace-db",
			Env: []string{
				"POSTGRES_USER=lightrace",
				fmt.Sprintf("POSTGRES_PASSWORD=%s", cfg.DB.Password),
				"POSTGRES_DB=lightrace",
			},
			Ports: ports,
			Volumes: map[string]string{
				docker.PgVolumeName(cfg.ProjectID): "/var/lib/postgresql/data",
			},
			HealthCmd: []string{"pg_isready -U lightrace"},
		}); err != nil {
			return err
		}
		fmt.Println("  Waiting for PostgreSQL...")
		if err := docker.WaitHealthy(ctx, cfg.ProjectID, "db", 60*time.Second); err != nil && !opts.IgnoreHealthCheck {
			return fmt.Errorf("PostgreSQL health check failed: %w", err)
		}
	}

	// 4. Start Redis
	if !isExcluded("redis", opts.Exclude) {
		fmt.Println("Starting Redis...")
		ports := map[string]string{}
		if cfg.Redis.Port > 0 {
			ports["6379/tcp"] = fmt.Sprintf("%d", cfg.Redis.Port)
		}
		if _, err := docker.RunContainer(ctx, docker.RunConfig{
			ProjectID:    cfg.ProjectID,
			Service:      "redis",
			Image:        config.RedisImage,
			NetworkName:  networkName,
			NetworkAlias: "lightrace-redis",
			Ports:        ports,
			Volumes: map[string]string{
				docker.RedisVolumeName(cfg.ProjectID): "/data",
			},
			Cmd:       []string{"redis-server", "--appendonly", "yes"},
			HealthCmd: []string{"redis-cli ping"},
		}); err != nil {
			return err
		}
		fmt.Println("  Waiting for Redis...")
		if err := docker.WaitHealthy(ctx, cfg.ProjectID, "redis", 30*time.Second); err != nil && !opts.IgnoreHealthCheck {
			return fmt.Errorf("Redis health check failed: %w", err)
		}
	}

	// 5. Run database migrations and seed
	if !isExcluded("postgres", opts.Exclude) {
		migratorEnv := cfg.SeedEnv()

		fmt.Println("Running migrations...")
		exitCode, err := docker.RunOnce(ctx, docker.RunConfig{
			ProjectID:    cfg.ProjectID,
			Service:      "migrate",
			Image:        config.DefaultMigratorImage,
			NetworkName:  networkName,
			NetworkAlias: "lightrace-migrate",
			Env:          migratorEnv,
		})
		if err != nil {
			return fmt.Errorf("migration failed: %w", err)
		}
		if exitCode != 0 {
			return fmt.Errorf("migration exited with code %d", exitCode)
		}

		fmt.Println("Seeding database...")
		seedCode, seedErr := docker.RunOnce(ctx, docker.RunConfig{
			ProjectID:    cfg.ProjectID,
			Service:      "seed",
			Image:        config.DefaultMigratorImage,
			NetworkName:  networkName,
			NetworkAlias: "lightrace-seed",
			Env:          migratorEnv,
			Cmd: []string{
				"pnpm", "--filter", "@lightrace/shared", "exec",
				"tsx", "./prisma/seed.ts",
			},
		})
		if seedErr != nil {
			return fmt.Errorf("seeding failed: %w", seedErr)
		}
		if seedCode != 0 {
			return fmt.Errorf("seed exited with code %d", seedCode)
		}
	}

	// 6. Start backend
	if !isExcluded("backend", opts.Exclude) {
		fmt.Println("Starting Backend...")
		if _, err := docker.RunContainer(ctx, docker.RunConfig{
			ProjectID:    cfg.ProjectID,
			Service:      "backend",
			Image:        cfg.BackendImage(),
			NetworkName:  networkName,
			NetworkAlias: "lightrace-backend",
			Env: []string{
				fmt.Sprintf("DATABASE_URL=%s", cfg.DatabaseURL()),
				"REDIS_URL=redis://lightrace-redis:6379",
				"PORT=3002",
				"WS_PORT=3003",
				fmt.Sprintf("INTERNAL_SECRET=%s", cfg.Internal.Secret),
			},
			HealthCmd:  []string{"wget -qO- http://127.0.0.1:3002/health || exit 1"},
			ExtraHosts: []string{"host.docker.internal:host-gateway"},
		}); err != nil {
			return err
		}
		fmt.Println("  Waiting for Backend...")
		if err := docker.WaitHealthy(ctx, cfg.ProjectID, "backend", 90*time.Second); err != nil && !opts.IgnoreHealthCheck {
			return fmt.Errorf("Backend health check failed: %w", err)
		}
	}

	// 7. Start frontend
	if !isExcluded("frontend", opts.Exclude) {
		publicURL := cfg.PublicURL()

		fmt.Println("Starting Frontend...")
		if _, err := docker.RunContainer(ctx, docker.RunConfig{
			ProjectID:    cfg.ProjectID,
			Service:      "frontend",
			Image:        cfg.FrontendImage(),
			NetworkName:  networkName,
			NetworkAlias: "lightrace-frontend",
			Env: []string{
				fmt.Sprintf("DATABASE_URL=%s", cfg.DatabaseURL()),
				"REDIS_URL=redis://lightrace-redis:6379",
				fmt.Sprintf("AUTH_SECRET=%s", cfg.Auth.Secret),
				fmt.Sprintf("AUTH_URL=%s", publicURL),
				fmt.Sprintf("NEXTAUTH_URL=%s", publicURL),
				"BACKEND_URL=http://lightrace-backend:3002",
				fmt.Sprintf("INTERNAL_SECRET=%s", cfg.Internal.Secret),
				"WS_PORT=3003",
			},
			HealthCmd: []string{"wget -qO- http://127.0.0.1:3001/api/public/health || exit 1"},
		}); err != nil {
			return err
		}
		fmt.Println("  Waiting for Frontend...")
		if err := docker.WaitHealthy(ctx, cfg.ProjectID, "frontend", 90*time.Second); err != nil && !opts.IgnoreHealthCheck {
			return fmt.Errorf("Frontend health check failed: %w", err)
		}
	}

	// 8. Generate Caddyfile and start Caddy
	if !isExcluded("caddy", opts.Exclude) {
		fmt.Println("Starting Caddy gateway...")
		caddyfilePath, err := gateway.GenerateCaddyfile(cfg)
		if err != nil {
			return fmt.Errorf("generating Caddyfile: %w", err)
		}

		absCaddyfile, _ := filepath.Abs(caddyfilePath)
		if _, err := docker.RunContainer(ctx, docker.RunConfig{
			ProjectID:    cfg.ProjectID,
			Service:      "caddy",
			Image:        config.CaddyImage,
			NetworkName:  networkName,
			NetworkAlias: "lightrace-caddy",
			Ports: map[string]string{
				fmt.Sprintf("%d/tcp", cfg.Gateway.Port): fmt.Sprintf("%d", cfg.Gateway.Port),
			},
			Volumes: map[string]string{
				absCaddyfile: "/etc/caddy/Caddyfile",
			},
			HealthCmd: []string{fmt.Sprintf("wget -qO- http://127.0.0.1:%d/health || exit 1", cfg.Gateway.Port)},
		}); err != nil {
			return err
		}
		fmt.Println("  Waiting for Caddy...")
		if err := docker.WaitHealthy(ctx, cfg.ProjectID, "caddy", 30*time.Second); err != nil && !opts.IgnoreHealthCheck {
			return fmt.Errorf("Caddy health check failed: %w", err)
		}
	}

	// 9. Print status
	fmt.Println()
	printStatus(cfg, os.Stdout)

	return nil
}

func promptUserSetup(cfg *config.Config) error {
	if !prompt.IsInteractive() {
		return nil
	}

	fmt.Println("First-time setup — configure your Lightrace user:")
	fmt.Println()

	email, err := prompt.ReadLine("Email", "")
	if err != nil {
		return err
	}
	if email == "" {
		return fmt.Errorf("email cannot be empty")
	}

	password, err := prompt.ReadLine("Password", "")
	if err != nil {
		return err
	}
	if password == "" {
		return fmt.Errorf("password cannot be empty")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return fmt.Errorf("hashing password: %w", err)
	}

	projectName, err := prompt.ReadLine("Project name", "My Project")
	if err != nil {
		return err
	}

	projectDBID := slugify(projectName) + "-" + config.RandomHex(4)

	cfg.User = config.UserConfig{
		Email:        email,
		PasswordHash: string(hash),
		ProjectName:  projectName,
		ProjectDBID:  projectDBID,
	}

	if err := cfg.Write(); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}

	fmt.Println("  Saved to config.toml")
	fmt.Println()

	return nil
}

func printStatus(cfg *config.Config, w *os.File) {
	url := cfg.PublicURL()

	fmt.Fprintln(w, "  Lightrace is running.")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  Dashboard:    %s\n", url)
	fmt.Fprintf(w, "  API:          %s/api/public\n", url)
	fmt.Fprintf(w, "  OTLP:         %s/api/public/otel/v1/traces\n", url)
	fmt.Fprintln(w)
	if cfg.UserConfigured() {
		fmt.Fprintf(w, "  Login:        %s / **********\n", cfg.User.Email)
	} else {
		fmt.Fprintln(w, "  Login:        demo@lightrace.dev / password")
	}
	fmt.Fprintf(w, "  Public Key:   %s\n", cfg.APIKeys.PublicKey)
	fmt.Fprintf(w, "  Secret Key:   %s\n", cfg.APIKeys.SecretKey)
	fmt.Fprintln(w)
}

var nonAlphaNum = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	slug := strings.ToLower(strings.TrimSpace(s))
	slug = nonAlphaNum.ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "project"
	}
	return slug
}

