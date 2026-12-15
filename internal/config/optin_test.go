package config

import (
	"strings"
	"testing"
)

func TestOptInFlagsDefaultOff(t *testing.T) {
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "")
	t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", "")
	t.Setenv("UPDASH_SNAP_RETAIN", "")
	t.Setenv("UPDASH_GROK_SESSIONS_CLEAN", "")
	if PackageRemovalEnabled() || DockerVolumePruneEnabled() || SnapRetainEnabled() || GrokSessionsCleanEnabled() {
		t.Fatal("every destructive opt-in must default to off")
	}
}

func TestOptInFlagsAcceptTruthySpellings(t *testing.T) {
	for _, v := range []string{"1", "true", "on", "yes", " YES "} {
		t.Setenv("UPDASH_PACKAGE_REMOVAL", v)
		t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", v)
		t.Setenv("UPDASH_SNAP_RETAIN", v)
		if !PackageRemovalEnabled() || !DockerVolumePruneEnabled() || !SnapRetainEnabled() {
			t.Fatalf("value %q must enable the opt-in", v)
		}
	}
}

func TestOptInFlagsRejectOtherValues(t *testing.T) {
	for _, v := range []string{"0", "false", "no", "maybe"} {
		t.Setenv("UPDASH_PACKAGE_REMOVAL", v)
		t.Setenv("UPDASH_DOCKER_VOLUME_PRUNE", v)
		t.Setenv("UPDASH_SNAP_RETAIN", v)
		if PackageRemovalEnabled() || DockerVolumePruneEnabled() || SnapRetainEnabled() {
			t.Fatalf("value %q must not enable the opt-in", v)
		}
	}
}

func TestEnvDefaultsListsDestructiveOptIns(t *testing.T) {
	t.Setenv("UPDASH_PACKAGE_REMOVAL", "1")
	out := EnvDefaults()
	for _, key := range []string{
		"UPDASH_PACKAGE_REMOVAL=true",
		"UPDASH_DOCKER_VOLUME_PRUNE=false",
		"UPDASH_SNAP_RETAIN=false",
		"UPDASH_GROK_SESSIONS_CLEAN=false",
	} {
		if !strings.Contains(out, key) {
			t.Errorf("EnvDefaults missing %q:\n%s", key, out)
		}
	}
}
