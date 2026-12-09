package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/babashunsuke/ai-task-bridge/internal/config"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const base = `
server: { listen: "127.0.0.1:8140" }
database: { path: "/tmp/x.db" }
storage: { root: "/tmp/ex" }
gitea: { enabled: false }
projects:
  - key: sample-product
    name: "Sample Product"
    repositories:
      - { owner: example-org, repo: sample-product, primary: true }
      - { owner: example-org, repo: sample-driver, task_types: [unit-test, code-analysis] }
      - { owner: example-org, repo: sample-tools, task_types: [documentation] }
`

func TestMultipleRepositoriesPerProject(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, base))
	if err != nil {
		t.Fatalf("cannot load the configuration: %v", err)
	}
	p, ok := cfg.Project("sample-product")
	if !ok {
		t.Fatal("project not found")
	}
	if len(p.Repositories) != 3 {
		t.Fatalf("unexpected repository count: %d", len(p.Repositories))
	}
}

func TestRepositoryForTaskType(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, base))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := cfg.Project("sample-product")

	cases := []struct {
		taskType string
		want     string
	}{
		{"unit-test", "example-org/sample-driver"},         // routed by task_types
		{"code-analysis", "example-org/sample-driver"},     // same as above
		{"documentation", "example-org/sample-tools"},      // same as above
		{"bug-reproduction", "example-org/sample-product"}, // no match -> primary
		{"unknown-task", "example-org/sample-product"},     // no match -> primary
	}
	for _, c := range cases {
		r, ok := p.RepositoryForTaskType(c.taskType)
		if !ok {
			t.Fatalf("%s: cannot resolve a repository", c.taskType)
		}
		if got := r.FullName(); got != c.want {
			t.Fatalf("%s: unexpected target got=%s want=%s", c.taskType, got, c.want)
		}
	}
}

func TestValidateRejectsMissingPrimary(t *testing.T) {
	body := `
server: { listen: "127.0.0.1:8140" }
database: { path: "/tmp/x.db" }
storage: { root: "/tmp/ex" }
projects:
  - key: p1
    repositories:
      - { owner: o, repo: r1 }
      - { owner: o, repo: r2 }
`
	if _, err := config.Load(writeConfig(t, body)); err == nil {
		t.Fatal("a configuration without primary was accepted")
	}
}

func TestValidateRejectsMultiplePrimaries(t *testing.T) {
	body := `
server: { listen: "127.0.0.1:8140" }
database: { path: "/tmp/x.db" }
storage: { root: "/tmp/ex" }
projects:
  - key: p1
    repositories:
      - { owner: o, repo: r1, primary: true }
      - { owner: o, repo: r2, primary: true }
`
	if _, err := config.Load(writeConfig(t, body)); err == nil {
		t.Fatal("a configuration with multiple primaries was accepted")
	}
}

func TestValidateRejectsDuplicateRepository(t *testing.T) {
	body := `
server: { listen: "127.0.0.1:8140" }
database: { path: "/tmp/x.db" }
storage: { root: "/tmp/ex" }
projects:
  - key: p1
    repositories:
      - { owner: o, repo: r1, primary: true }
      - { owner: o, repo: r1 }
`
	if _, err := config.Load(writeConfig(t, body)); err == nil {
		t.Fatal("a duplicate repository was accepted")
	}
}

func TestGiteaEnabledRequiresRepositories(t *testing.T) {
	body := `
server: { listen: "127.0.0.1:8140" }
database: { path: "/tmp/x.db" }
storage: { root: "/tmp/ex" }
gitea: { enabled: true, url: "http://gitea.example:3000" }
projects:
  - key: p1
`
	if _, err := config.Load(writeConfig(t, body)); err == nil {
		t.Fatal("gitea.enabled=true without repositories was accepted")
	}
}

func TestShippedSamplesAreValid(t *testing.T) {
	for _, name := range []string{"config.minimal.yaml", "config.yaml.example"} {
		p := filepath.Join("..", "..", "configs", name)
		if _, err := os.Stat(p); err != nil {
			t.Skipf("skipping because %s is missing", name)
		}
		if _, err := config.Load(p); err != nil {
			t.Fatalf("shipped sample %s is invalid: %v", name, err)
		}
	}
}
