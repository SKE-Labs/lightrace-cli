package docker

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/client"
)

const (
	PullAlways  = "always"
	PullMissing = "missing"
	PullNever   = "never"
)

// ImageAPI abstracts docker image operations for testability.
type ImageAPI interface {
	ImageInspect(ctx context.Context, ref string) (image.InspectResponse, error)
	ImagePull(ctx context.Context, ref string, options image.PullOptions) (io.ReadCloser, error)
}



// ImageExists checks if an image exists locally via ImageInspect.
// Returns true if found, false if not found, error otherwise.
func ImageExists(ctx context.Context, api ImageAPI, ref string) (bool, error) {
	_, err := api.ImageInspect(ctx, ref)
	if err == nil {
		return true, nil
	}
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	return false, fmt.Errorf("inspecting %s: %w", ref, err)
}

// ValidatePullPolicy checks if policy is valid (including empty which defaults to missing).
func ValidatePullPolicy(policy string) error {
	if policy == "" {
		return nil
	}
	switch policy {
	case PullAlways, PullMissing, PullNever:
		return nil
	default:
		return fmt.Errorf("invalid pull policy %q: must be one of 'always', 'missing', 'never'", policy)
	}
}

// normalizePolicy returns effective policy, defaulting empty to "missing".
func normalizePolicy(policy string) string {
	if policy == "" {
		return PullMissing
	}
	return policy
}

// pullImageWithAPI pulls image via API and renders progress.
func pullImageWithAPI(ctx context.Context, api ImageAPI, ref string) error {
	reader, err := api.ImagePull(ctx, ref, image.PullOptions{})
	if err != nil {
		return fmt.Errorf("pulling %s: %w", ref, err)
	}
	defer reader.Close()
	return renderPullProgress(reader, ref)
}

// EnsureImage ensures an image is present locally respecting pull policy.
// - "always": always pull, even if cached
// - "missing": pull only if not cached (default)
// - "never": never pull, error if not cached
func EnsureImage(ctx context.Context, api ImageAPI, ref string, policy string) error {
	if err := ValidatePullPolicy(policy); err != nil {
		return err
	}
	policy = normalizePolicy(policy)

	switch policy {
	case PullNever:
		exists, err := ImageExists(ctx, api, ref)
		if err != nil {
			return err
		}
		if exists {
			fmt.Printf("  %s — cached\n", shortName(ref))
			return nil
		}
		return fmt.Errorf("image %s not found locally and pull policy is 'never'", ref)
	case PullMissing:
		exists, err := ImageExists(ctx, api, ref)
		if err != nil {
			return err
		}
		if exists {
			fmt.Printf("  %s — cached\n", shortName(ref))
			return nil
		}
		return pullImageWithAPI(ctx, api, ref)
	case PullAlways:
		return pullImageWithAPI(ctx, api, ref)
	default:
		return fmt.Errorf("invalid pull policy %q", policy)
	}
}

// PullImages pulls multiple images respecting policy, deduplicates and runs concurrently.
// It validates policy first, dedupes images, then ensures each image.
// Concurrency matches Supabase's approach: fan-out via WaitGroup.
func PullImages(ctx context.Context, api ImageAPI, images []string, policy string) error {
	if err := ValidatePullPolicy(policy); err != nil {
		return err
	}
	if len(images) == 0 {
		return nil
	}
	policy = normalizePolicy(policy)

	// Deduplicate while preserving order
	seen := make(map[string]struct{}, len(images))
	unique := make([]string, 0, len(images))
	for _, img := range images {
		img = strings.TrimSpace(img)
		if img == "" {
			continue
		}
		if _, ok := seen[img]; ok {
			continue
		}
		seen[img] = struct{}{}
		unique = append(unique, img)
	}
	if len(unique) == 0 {
		return nil
	}

	// For "never" and "missing", we can parallelize inspect+pull.
	// For "always", all pulls happen anyway.
	var wg sync.WaitGroup
	errCh := make(chan error, len(unique))
	for _, img := range unique {
		wg.Add(1)
		go func(img string) {
			defer wg.Done()
			if err := EnsureImage(ctx, api, img, policy); err != nil {
				errCh <- fmt.Errorf("%s: %w", img, err)
			}
		}(img)
	}
	wg.Wait()
	close(errCh)

	var errs []error
	for err := range errCh {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		// Join errors for reporting
		msgs := make([]string, 0, len(errs))
		for _, e := range errs {
			msgs = append(msgs, e.Error())
		}
		return fmt.Errorf("pulling images failed: %s", strings.Join(msgs, "; "))
	}
	return nil
}

// EnsureImageWithClient is a convenience wrapper that uses the global docker client.
// It respects cache: skips pull if image exists locally and policy is "missing" or "never".
func EnsureImageWithClient(ctx context.Context, ref string, policy string) error {
	c, err := Client()
	if err != nil {
		return err
	}
	api := &clientAPIWrapper{c: c}
	return EnsureImage(ctx, api, ref, policy)
}

// PullImagesWithClient pulls images using global client.
func PullImagesWithClient(ctx context.Context, images []string, policy string) error {
	c, err := Client()
	if err != nil {
		return err
	}
	api := &clientAPIWrapper{c: c}
	return PullImages(ctx, api, images, policy)
}

// clientAPIWrapper adapts *client.Client to ImageAPI.
type clientAPIWrapper struct {
	c *client.Client
}

func (w *clientAPIWrapper) ImageInspect(ctx context.Context, ref string) (image.InspectResponse, error) {
	return w.c.ImageInspect(ctx, ref)
}

func (w *clientAPIWrapper) ImagePull(ctx context.Context, ref string, options image.PullOptions) (io.ReadCloser, error) {
	return w.c.ImagePull(ctx, ref, options)
}
