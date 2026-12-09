package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// captureHint runs printHint and returns what it wrote to stderr.
func captureHint(t *testing.T, err error, cfgPath string) string {
	t.Helper()
	old := os.Stderr
	r, w, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	os.Stderr = w
	printHint(err, cfgPath)
	w.Close()
	os.Stderr = old
	b, readErr := io.ReadAll(r)
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(b)
}

// TestHintForMissingCredential verifies the hint explains how to register the token.
func TestHintForMissingCredential(t *testing.T) {
	err := errors.New(`cannot obtain the Gitea token: Credential "gitea_token" was not found.`)
	got := captureHint(t, err, "/etc/ai-task-bridge/config.yaml")
	for _, want := range []string{"hint:", "gitea-token set", "gitea.enabled: false"} {
		if !strings.Contains(got, want) {
			t.Fatalf("hint is missing %q:\n%s", want, got)
		}
	}
}

// TestHintForMissingConfig verifies the hint explains how to install the sample.
func TestHintForMissingConfig(t *testing.T) {
	err := errors.New("cannot read the configuration file: no such file")
	got := captureHint(t, err, "/etc/ai-task-bridge/config.yaml")
	if !strings.Contains(got, "config.yaml.example") {
		t.Fatalf("hint should mention the sample template:\n%s", got)
	}
}

// TestHintForInvalidConfig verifies the hint points at config validate and diff.
func TestHintForInvalidConfig(t *testing.T) {
	err := errors.New("cannot parse the configuration file: field bogus_key not found")
	got := captureHint(t, err, "/etc/ai-task-bridge/config.yaml")
	for _, want := range []string{"config validate", "diff -u"} {
		if !strings.Contains(got, want) {
			t.Fatalf("hint is missing %q:\n%s", want, got)
		}
	}
}

// TestHintForAddressInUse verifies the hint explains how to find and change the port.
func TestHintForAddressInUse(t *testing.T) {
	err := errors.New("listen tcp 127.0.0.1:8140: bind: address already in use")
	got := captureHint(t, err, "/etc/ai-task-bridge/config.yaml")
	for _, want := range []string{"ss -tlnp", "server.listen"} {
		if !strings.Contains(got, want) {
			t.Fatalf("hint is missing %q:\n%s", want, got)
		}
	}
}

// TestHintFallbackAlwaysPointsAtJournal verifies every hint points at the log.
func TestHintFallbackAlwaysPointsAtJournal(t *testing.T) {
	got := captureHint(t, errors.New("something unexpected"), "/etc/ai-task-bridge/config.yaml")
	if !strings.Contains(got, "journalctl -u ai-task-bridge") {
		t.Fatalf("fallback hint should mention journalctl:\n%s", got)
	}
}

// TestCfgPathFromArgs verifies the --config argument is picked up for hints.
func TestCfgPathFromArgs(t *testing.T) {
	old := os.Args
	defer func() { os.Args = old }()

	os.Args = []string{"ai-task-bridge", "--config", "/tmp/a.yaml"}
	if got := cfgPathFromArgs(); got != "/tmp/a.yaml" {
		t.Fatalf("cfgPathFromArgs = %q, want /tmp/a.yaml", got)
	}
	os.Args = []string{"ai-task-bridge", "--config=/tmp/b.yaml"}
	if got := cfgPathFromArgs(); got != "/tmp/b.yaml" {
		t.Fatalf("cfgPathFromArgs = %q, want /tmp/b.yaml", got)
	}
	os.Args = []string{"ai-task-bridge"}
	if got := cfgPathFromArgs(); got != "/etc/ai-task-bridge/config.yaml" {
		t.Fatalf("cfgPathFromArgs default = %q", got)
	}
}
