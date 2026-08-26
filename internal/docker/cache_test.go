package docker

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/image"
)

// mockImageAPI is a test double for ImageAPI.
type mockImageAPI struct {
	inspectFunc func(ctx context.Context, ref string) (image.InspectResponse, error)
	pullFunc    func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error)
	mu            sync.Mutex
	inspectCalls []string
	pullCalls    []string
}

func (m *mockImageAPI) ImageInspect(ctx context.Context, ref string) (image.InspectResponse, error) {
	m.mu.Lock()
	m.inspectCalls = append(m.inspectCalls, ref)
	m.mu.Unlock()
	if m.inspectFunc != nil {
		return m.inspectFunc(ctx, ref)
	}
	return image.InspectResponse{}, errors.New("not implemented")
}

func (m *mockImageAPI) ImagePull(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
	m.mu.Lock()
	m.pullCalls = append(m.pullCalls, ref)
	m.mu.Unlock()
	if m.pullFunc != nil {
		return m.pullFunc(ctx, ref, opts)
	}
	return io.NopCloser(strings.NewReader("")), nil
}

func (m *mockImageAPI) getInspectCalls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]string, len(m.inspectCalls))
	copy(cp, m.inspectCalls)
	return cp
}

func (m *mockImageAPI) getPullCalls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]string, len(m.pullCalls))
	copy(cp, m.pullCalls)
	return cp
}

func TestImageExists_found(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{ID: "abc123"}, nil
		},
	}
	exists, err := ImageExists(context.Background(), mock, "postgres:16-alpine")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !exists {
		t.Fatalf("expected exists=true, got false")
	}
	if len(mock.inspectCalls) != 1 || mock.inspectCalls[0] != "postgres:16-alpine" {
		t.Fatalf("unexpected inspectCalls: %v", mock.inspectCalls)
	}
}

func TestImageExists_notFound(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
	}
	exists, err := ImageExists(context.Background(), mock, "missing:latest")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exists {
		t.Fatalf("expected exists=false, got true")
	}
}

func TestImageExists_otherError(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errors.New("daemon not reachable")
		},
	}
	_, err := ImageExists(context.Background(), mock, "postgres:16-alpine")
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "daemon") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestValidatePullPolicy_valid(t *testing.T) {
	for _, p := range []string{"always", "missing", "never", ""} {
		if err := ValidatePullPolicy(p); err != nil {
			t.Fatalf("policy %q should be valid, got %v", p, err)
		}
	}
}

func TestValidatePullPolicy_invalid(t *testing.T) {
	if err := ValidatePullPolicy("invalid"); err == nil {
		t.Fatalf("expected error for invalid policy")
	}
}

func TestEnsureImage_missing_policy_cached(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{ID: "cached"}, nil
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			t.Fatalf("pull should not be called when image is cached and policy=missing")
			return nil, nil
		},
	}
	if err := EnsureImage(context.Background(), mock, "myimage:latest", PullMissing); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.pullCalls) != 0 {
		t.Fatalf("pull should not be called, got %v", mock.pullCalls)
	}
	if len(mock.inspectCalls) != 1 {
		t.Fatalf("inspect should be called once, got %v", mock.inspectCalls)
	}
}

func TestEnsureImage_missing_policy_notCached(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			// Return minimal JSON stream that renderPullProgress can handle
			return io.NopCloser(strings.NewReader(`{"status":"Status: Downloaded newer image for myimage:latest"}`)), nil
		},
	}
	if err := EnsureImage(context.Background(), mock, "myimage:latest", PullMissing); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.pullCalls) != 1 {
		t.Fatalf("expected pull to be called once, got %v", mock.pullCalls)
	}
}

func TestEnsureImage_always_policy_alwaysPullsEvenIfCached(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{ID: "cached"}, nil
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(`{"status":"Status: Image is up to date for myimage:latest"}`)), nil
		},
	}
	if err := EnsureImage(context.Background(), mock, "myimage:latest", PullAlways); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.pullCalls) != 1 {
		t.Fatalf("expected pull to be called even when cached, got %v", mock.pullCalls)
	}
	// For always, we may or may not inspect first depending on impl; but pull must happen
}

func TestEnsureImage_never_policy_cached(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{ID: "cached"}, nil
		},
	}
	if err := EnsureImage(context.Background(), mock, "myimage:latest", PullNever); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.pullCalls) != 0 {
		t.Fatalf("pull should not be called for never policy when cached")
	}
}

func TestEnsureImage_never_policy_notCached_shouldError(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
	}
	err := EnsureImage(context.Background(), mock, "myimage:latest", PullNever)
	if err == nil {
		t.Fatalf("expected error when image not cached and policy=never")
	}
	if !strings.Contains(err.Error(), "not found") && !strings.Contains(err.Error(), "never") {
		t.Fatalf("unexpected error message: %v", err)
	}
	if len(mock.pullCalls) != 0 {
		t.Fatalf("pull should not be called for never policy")
	}
}

func TestEnsureImage_invalidPolicy(t *testing.T) {
	mock := &mockImageAPI{}
	err := EnsureImage(context.Background(), mock, "myimage:latest", "invalid")
	if err == nil {
		t.Fatalf("expected error for invalid policy")
	}
}

func TestEnsureImage_emptyPolicy_defaultsToMissing(t *testing.T) {
	// empty should behave like "missing": skip pull if cached
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{ID: "cached"}, nil
		},
	}
	if err := EnsureImage(context.Background(), mock, "myimage:latest", ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.pullCalls) != 0 {
		t.Fatalf("pull should not be called for default missing when cached")
	}
}

func TestPullImages_missing_pullsOnlyMissing(t *testing.T) {
	images := []string{"img1:latest", "img2:latest", "img3:latest"}
	cached := map[string]bool{"img1:latest": true, "img3:latest": true}
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			if cached[ref] {
				return image.InspectResponse{ID: "cached"}, nil
			}
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(`{"status":"Status: Downloaded newer image for ` + ref + `"}`)), nil
		},
	}
	if err := PullImages(context.Background(), mock, images, PullMissing); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.pullCalls) != 1 || mock.pullCalls[0] != "img2:latest" {
		t.Fatalf("expected only img2 to be pulled, got %v", mock.pullCalls)
	}
	if len(mock.inspectCalls) != 3 {
		t.Fatalf("expected 3 inspects, got %d: %v", len(mock.inspectCalls), mock.inspectCalls)
	}
}

func TestPullImages_always_pullsAll(t *testing.T) {
	images := []string{"img1:latest", "img2:latest"}
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{ID: "cached"}, nil
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(`{"status":"Status: Image is up to date for ` + ref + `"}`)), nil
		},
	}
	if err := PullImages(context.Background(), mock, images, PullAlways); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.pullCalls) != 2 {
		t.Fatalf("expected 2 pulls for always policy, got %v", mock.pullCalls)
	}
}

func TestPullImages_never_succeedsWhenAllCached(t *testing.T) {
	images := []string{"img1:latest"}
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{ID: "cached"}, nil
		},
	}
	if err := PullImages(context.Background(), mock, images, PullNever); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.pullCalls) != 0 {
		t.Fatalf("expected no pulls for never when cached")
	}
}

func TestPullImages_never_failsWhenMissing(t *testing.T) {
	images := []string{"img1:latest"}
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
	}
	if err := PullImages(context.Background(), mock, images, PullNever); err == nil {
		t.Fatalf("expected error for never when missing")
	}
}

func TestPullImages_emptyList(t *testing.T) {
	mock := &mockImageAPI{}
	if err := PullImages(context.Background(), mock, []string{}, PullMissing); err != nil {
		t.Fatalf("unexpected error for empty list: %v", err)
	}
	if len(mock.inspectCalls) != 0 || len(mock.pullCalls) != 0 {
		t.Fatalf("no calls expected for empty list")
	}
}

func TestPullImages_deduplicates(t *testing.T) {
	images := []string{"img1:latest", "img1:latest", "img2:latest"}
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(`{"status":"Status: Downloaded newer image for ` + ref + `"}`)), nil
		},
	}
	if err := PullImages(context.Background(), mock, images, PullMissing); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Should dedupe and pull only 2 unique images
	if len(mock.getPullCalls()) != 2 {
		t.Fatalf("expected 2 pulls after dedupe, got %v", mock.getPullCalls())
	}
	seen := map[string]int{}
	for _, c := range mock.getPullCalls() {
		seen[c]++
	}
	if seen["img1:latest"] != 1 {
		t.Fatalf("expected img1 pulled once, got %v", mock.getPullCalls())
	}
}

func TestEnsureImage_propagatesInspectError(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errors.New("daemon timeout")
		},
	}
	err := EnsureImage(context.Background(), mock, "img:latest", PullMissing)
	if err == nil || !strings.Contains(err.Error(), "daemon timeout") {
		t.Fatalf("expected inspect error propagated, got %v", err)
	}
	if len(mock.getPullCalls()) != 0 {
		t.Fatalf("pull should not be called when inspect errors")
	}
}

func TestEnsureImage_pullErrorPropagated(t *testing.T) {
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			return nil, errors.New("pull failed: network error")
		},
	}
	err := EnsureImage(context.Background(), mock, "img:latest", PullMissing)
	if err == nil || !strings.Contains(err.Error(), "pull failed") {
		t.Fatalf("expected pull error, got %v", err)
	}
}

func TestPullImages_invalidPolicy(t *testing.T) {
	mock := &mockImageAPI{}
	err := PullImages(context.Background(), mock, []string{"img:latest"}, "invalid")
	if err == nil {
		t.Fatalf("expected error for invalid policy")
	}
	if len(mock.getInspectCalls()) != 0 || len(mock.getPullCalls()) != 0 {
		t.Fatalf("no calls expected for invalid policy")
	}
}

func TestPullImages_pullError(t *testing.T) {
	images := []string{"img1:latest", "img2:latest"}
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			if ref == "img1:latest" {
				return nil, errors.New("pull error for img1")
			}
			return io.NopCloser(strings.NewReader(`{"status":"Status: Downloaded newer image for ` + ref + `"}`)), nil
		},
	}
	err := PullImages(context.Background(), mock, images, PullMissing)
	if err == nil || !strings.Contains(err.Error(), "img1") {
		t.Fatalf("expected error containing img1, got %v", err)
	}
}

func TestPullImages_whitespaceAndEmptyHandling(t *testing.T) {
	images := []string{"  img1:latest  ", "", "   ", "img2:latest"}
	mock := &mockImageAPI{
		inspectFunc: func(ctx context.Context, ref string) (image.InspectResponse, error) {
			return image.InspectResponse{}, errdefs.ErrNotFound
		},
		pullFunc: func(ctx context.Context, ref string, opts image.PullOptions) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(`{"status":"Status: Downloaded newer image for ` + ref + `"}`)), nil
		},
	}
	if err := PullImages(context.Background(), mock, images, PullMissing); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.getPullCalls()) != 2 {
		t.Fatalf("expected 2 pulls ignoring whitespace/empty, got %v", mock.getPullCalls())
	}
}
