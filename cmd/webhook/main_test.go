package main

import (
	"flag"
	"testing"
)

func TestOwnNamespacePrefersPodNamespaceEnv(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "  aibom-system  ")
	if got := ownNamespace(); got != "aibom-system" {
		t.Fatalf("POD_NAMESPACE override: got %q, want %q", got, "aibom-system")
	}
}

func TestOwnNamespaceEmptyWhenUndeterminable(t *testing.T) {
	// No env override, and the service-account namespace file doesn't exist in
	// the test environment, so this must report "" -- which main treats as a
	// fatal, fail-fast condition rather than continuing with an empty namespace.
	t.Setenv("POD_NAMESPACE", "")
	if got := ownNamespace(); got != "" {
		t.Fatalf("expected empty namespace when undeterminable, got %q", got)
	}
}

func TestFlagsFromEnvFillsOnlyUnsetFlags(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	url := fs.String("prometheus-url", "default", "")
	port := fs.Int("port", 8443, "")
	lookup := func(k string) (string, bool) {
		v, ok := map[string]string{"AIBOM_PROMETHEUS_URL": "http://env", "AIBOM_PORT": "1"}[k]
		return v, ok
	}
	if err := fs.Parse([]string{"--port=9443"}); err != nil {
		t.Fatal(err)
	}
	if err := flagsFromEnv(fs, lookup); err != nil {
		t.Fatal(err)
	}
	if *url != "http://env" || *port != 9443 {
		t.Fatalf("got url=%q port=%d, want the env URL and the command-line port", *url, *port)
	}
	modes := flag.NewFlagSet("t", flag.ContinueOnError)
	operatorMode := modes.Bool("operator", false, "")
	if err := flagsFromEnv(modes, func(string) (string, bool) { return "true", true }); err != nil {
		t.Fatal(err)
	}
	if *operatorMode {
		t.Fatal("AIBOM_OPERATOR must not switch the process into operator mode")
	}
	fresh := flag.NewFlagSet("t", flag.ContinueOnError)
	fresh.Int("port", 8443, "")
	if err := flagsFromEnv(fresh, func(string) (string, bool) { return "x", true }); err == nil {
		t.Fatal("want an error for an unparseable value")
	}
}
