package start

import (
	"testing"

	"github.com/SKE-Labs/lightrace-cli/internal/config"
)

func TestImagesForConfig_allImagesWhenNoExclude(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	cfg.Images.Backend = ""
	cfg.Images.Frontend = ""
	images := ImagesForConfig(cfg, nil)

	expected := []string{
		config.PostgresImage,
		config.RedisImage,
		config.DefaultMigratorImage,
		config.DefaultBackendImage,
		config.DefaultFrontendImage,
		config.CaddyImage,
	}
	if len(images) != len(expected) {
		t.Fatalf("expected %d images, got %d: %v", len(expected), len(images), images)
	}
	for i, exp := range expected {
		if images[i] != exp {
			t.Fatalf("at index %d expected %q, got %q", i, exp, images[i])
		}
	}
}

func TestImagesForConfig_customImages(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	cfg.Images.Backend = "custom/backend:v1.2.3"
	cfg.Images.Frontend = "custom/frontend:v4.5.6"
	images := ImagesForConfig(cfg, nil)

	foundBackend := false
	foundFrontend := false
	for _, img := range images {
		if img == "custom/backend:v1.2.3" {
			foundBackend = true
		}
		if img == "custom/frontend:v4.5.6" {
			foundFrontend = true
		}
	}
	if !foundBackend {
		t.Fatalf("custom backend image not found in %v", images)
	}
	if !foundFrontend {
		t.Fatalf("custom frontend image not found in %v", images)
	}
	// Ensure default images not present when custom set
	for _, img := range images {
		if img == config.DefaultBackendImage {
			t.Fatalf("default backend should not be in list when custom set")
		}
		if img == config.DefaultFrontendImage {
			t.Fatalf("default frontend should not be in list when custom set")
		}
	}
}

func TestImagesForConfig_excludePostgres(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	images := ImagesForConfig(cfg, []string{"postgres"})

	for _, img := range images {
		if img == config.PostgresImage {
			t.Fatalf("postgres image should be excluded, got %v", images)
		}
		if img == config.DefaultMigratorImage {
			t.Fatalf("migrator image should be excluded when postgres excluded, got %v", images)
		}
	}
	// Other images should still be there
	hasRedis := false
	for _, img := range images {
		if img == config.RedisImage {
			hasRedis = true
		}
	}
	if !hasRedis {
		t.Fatalf("redis should not be excluded when only postgres excluded")
	}
}

func TestImagesForConfig_excludeRedis(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	images := ImagesForConfig(cfg, []string{"redis"})

	for _, img := range images {
		if img == config.RedisImage {
			t.Fatalf("redis image should be excluded")
		}
	}
	// postgres should still be there
	found := false
	for _, img := range images {
		if img == config.PostgresImage {
			found = true
		}
	}
	if !found {
		t.Fatalf("postgres should still be present")
	}
}

func TestImagesForConfig_excludeBackend(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	images := ImagesForConfig(cfg, []string{"backend"})

	for _, img := range images {
		if img == config.DefaultBackendImage {
			t.Fatalf("backend image should be excluded")
		}
	}
}

func TestImagesForConfig_excludeFrontend(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	images := ImagesForConfig(cfg, []string{"frontend"})

	for _, img := range images {
		if img == config.DefaultFrontendImage {
			t.Fatalf("frontend image should be excluded")
		}
	}
}

func TestImagesForConfig_excludeCaddy(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	images := ImagesForConfig(cfg, []string{"caddy"})

	for _, img := range images {
		if img == config.CaddyImage {
			t.Fatalf("caddy image should be excluded")
		}
	}
}

func TestImagesForConfig_excludeMultiple(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	images := ImagesForConfig(cfg, []string{"frontend", "caddy", "redis"})

	for _, img := range images {
		if img == config.DefaultFrontendImage || img == config.CaddyImage || img == config.RedisImage {
			t.Fatalf("image %q should be excluded, got %v", img, images)
		}
	}
	// Should still have postgres, migrator, backend
	expectedCount := 3 // postgres, migrator, backend
	if len(images) != expectedCount {
		t.Fatalf("expected %d images after excluding 3, got %d: %v", expectedCount, len(images), images)
	}
}

func TestImagesForConfig_excludeUnknownIgnored(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	imagesAll := ImagesForConfig(cfg, nil)
	imagesWithUnknown := ImagesForConfig(cfg, []string{"unknown-service"})

	if len(imagesAll) != len(imagesWithUnknown) {
		t.Fatalf("unknown exclude should not affect image count: %d vs %d", len(imagesAll), len(imagesWithUnknown))
	}
	for i := range imagesAll {
		if imagesAll[i] != imagesWithUnknown[i] {
			t.Fatalf("unknown exclude changed image at %d: %q vs %q", i, imagesAll[i], imagesWithUnknown[i])
		}
	}
}

func TestImagesForConfig_deduplicatesMigrator(t *testing.T) {
	// If backend/frontend use same image as migrator (unlikely but test dedupe)
	cfg := config.GenerateDefault("lightrace")
	// Not directly testing dedupe here, but ImagesForConfig should dedupe if migrator same as something else?
	// For now ensure migrator appears only once even though it's used for two purposes
	images := ImagesForConfig(cfg, nil)
	countMigrator := 0
	for _, img := range images {
		if img == config.DefaultMigratorImage {
			countMigrator++
		}
	}
	if countMigrator != 1 {
		t.Fatalf("migrator image should appear exactly once, got %d in %v", countMigrator, images)
	}
}

func TestValidatePullPolicy_start(t *testing.T) {
	// Ensure start's validation delegates to docker's logic but we test via Options
	for _, tc := range []struct {
		policy string
		valid  bool
	}{
		{"always", true},
		{"missing", true},
		{"never", true},
		{"", true},
		{"invalid", false},
		{"Always", false},
	} {
		opts := Options{Pull: tc.policy}
		err := opts.Validate()
		if tc.valid && err != nil {
			t.Fatalf("policy %q should be valid, got %v", tc.policy, err)
		}
		if !tc.valid && err == nil {
			t.Fatalf("policy %q should be invalid, got nil", tc.policy)
		}
	}
}

func TestOptions_NormalizePull(t *testing.T) {
	opts := Options{Pull: ""}
	if got := opts.NormalizedPull(); got != "missing" {
		t.Fatalf("empty should normalize to missing, got %q", got)
	}
	opts = Options{Pull: "always"}
	if got := opts.NormalizedPull(); got != "always" {
		t.Fatalf("expected always, got %q", got)
	}
}

func TestImagesForConfig_allExcluded(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	images := ImagesForConfig(cfg, []string{"postgres", "redis", "backend", "frontend", "caddy"})
	if len(images) != 0 {
		t.Fatalf("expected 0 images when all excluded, got %v", images)
	}
}

func TestImagesForConfig_customImagesExcluded(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	cfg.Images.Backend = "custom/backend:v1"
	cfg.Images.Frontend = "custom/frontend:v1"
	images := ImagesForConfig(cfg, []string{"backend"})
	for _, img := range images {
		if img == "custom/backend:v1" {
			t.Fatalf("custom backend should be excluded")
		}
	}
	foundFrontend := false
	for _, img := range images {
		if img == "custom/frontend:v1" {
			foundFrontend = true
		}
	}
	if !foundFrontend {
		t.Fatalf("frontend should still be present")
	}
}

func TestImagesForConfig_deduplicatesIdenticalCustom(t *testing.T) {
	cfg := config.GenerateDefault("lightrace")
	// Make backend and frontend same as migrator to test dedupe
	cfg.Images.Backend = config.DefaultMigratorImage
	cfg.Images.Frontend = config.DefaultMigratorImage
	images := ImagesForConfig(cfg, nil)
	count := 0
	for _, img := range images {
		if img == config.DefaultMigratorImage {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("migrator image should be deduped to 1, got %d in %v", count, images)
	}
	// Total should be 5: postgres, redis, migrator, caddy + (backend/frontend deduped)
	// postgres, redis, migrator, caddy = 4 unique when backend/frontend are same as migrator
	if len(images) != 4 {
		t.Fatalf("expected 4 unique images when backend/frontend == migrator, got %d: %v", len(images), images)
	}
}
