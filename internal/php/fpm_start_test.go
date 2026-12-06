package php

import (
	"errors"
	"testing"
)

func stubFPMImage(t *testing.T, exists bool, buildErr error) *[]string {
	t.Helper()
	built := &[]string{}
	origExists, origBuild := fpmImageExists, buildFPMImage
	fpmImageExists = func(string) bool { return exists }
	buildFPMImage = func(version string) error {
		*built = append(*built, version)
		return buildErr
	}
	t.Cleanup(func() { fpmImageExists, buildFPMImage = origExists, origBuild })
	return built
}

func TestEnsureFPMImageBuildsAMissingImage(t *testing.T) {
	built := stubFPMImage(t, false, nil)
	if err := ensureFPMImage("7.4", "lerd-php74-fpm"); err != nil {
		t.Fatal(err)
	}
	if len(*built) != 1 || (*built)[0] != "7.4" {
		t.Fatalf("built %v, want [7.4]", *built)
	}
}

func TestEnsureFPMImageLeavesAPresentImage(t *testing.T) {
	built := stubFPMImage(t, true, nil)
	if err := ensureFPMImage("8.4", "lerd-php84-fpm"); err != nil {
		t.Fatal(err)
	}
	if len(*built) != 0 {
		t.Fatalf("built %v, want nothing", *built)
	}
}

// A custom-FPM container is built from the site's own Containerfile, not the
// version image, so its start must not build one.
func TestEnsureFPMImageSkipsACustomContainer(t *testing.T) {
	built := stubFPMImage(t, false, nil)
	if err := ensureFPMImage("8.4", "lerd-cfpm-shop"); err != nil {
		t.Fatal(err)
	}
	if len(*built) != 0 {
		t.Fatalf("built %v, want nothing", *built)
	}
}

func TestEnsureFPMImageReportsAFailedBuild(t *testing.T) {
	cause := errors.New("no network")
	stubFPMImage(t, false, cause)
	if err := ensureFPMImage("7.4", "lerd-php74-fpm"); !errors.Is(err, cause) {
		t.Fatalf("got %v, want the build error", err)
	}
}

func TestLastLinesKeepsTheEndOfTheBuildOutput(t *testing.T) {
	if got := lastLines("a\nb\nc\nd\n", 2); got != "c\nd" {
		t.Fatalf("got %q", got)
	}
	if got := lastLines("only", 5); got != "only" {
		t.Fatalf("got %q", got)
	}
}
