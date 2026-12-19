package definition

import (
	"context"
	"fmt"
	"time"
)

// Defaults are the settings the definition files leave out.
type Defaults struct {
	// System is the flake system images are built for.
	System string
	// Harness runs every agent worker.
	Harness string
	// Arch is the runner architecture when a runner does not name one.
	Arch string
	// Priority of runs an automation starts.
	Priority int
	// VisitCap per stage per run.
	VisitCap int
	// TimeCeiling per stage, by the kind of runner the stage runs on.
	TimeCeiling map[RunnerKind]time.Duration
	// MachineryTimeCeiling is the ceiling of machinery stages that need no
	// runner.
	MachineryTimeCeiling time.Duration
	// ModelPrefix is the prefix of the litellm aliases the factory's roles
	// may use; each has its own key and budget.
	ModelPrefix string
	// QueuePrefix is prepended to a runner's name to make its task queue.
	QueuePrefix string
}

// DefaultDefaults are the machinery's defaults.
func DefaultDefaults() Defaults {
	return Defaults{
		System:   "x86_64-linux",
		Harness:  "pi",
		Arch:     "x86_64",
		Priority: 3,
		VisitCap: 4,
		TimeCeiling: map[RunnerKind]time.Duration{
			RunnerOpenShell: 30 * time.Minute,
			RunnerMicroVM:   2 * time.Hour,
		},
		MachineryTimeCeiling: time.Hour,
		ModelPrefix:          "factory-",
		QueuePrefix:          "factory-",
	}
}

// Options control resolution.
type Options struct {
	// Defaults; the zero value means DefaultDefaults().
	Defaults *Defaults
	// FlakeRef is the flake image installables are built from, such as
	// git+https://forge/owner/repo?rev=<commit>. Empty means ".".
	FlakeRef string
	// KnownPackages, when not nil, are the flake's packages.<system> names;
	// an image naming any other package is an error.
	KnownPackages []string
	// Images, when not nil, resolves each image to its exact reference.
	Images ImageResolver
}

// ImageResolver turns an image's Nix build into the exact image, such as
// oci.garvey.sh/name@sha256:....
type ImageResolver interface {
	ResolveImage(ctx context.Context, img Image) (string, error)
}

// StaticImages resolves images from a fixed map of package name to image
// reference. It stands in for the resolver that builds and pushes.
type StaticImages map[string]string

// ResolveImage implements ImageResolver.
func (s StaticImages) ResolveImage(_ context.Context, img Image) (string, error) {
	ref, ok := s[img.Package]
	if !ok {
		return "", fmt.Errorf("no image for package %s", img.Package)
	}
	return ref, nil
}
