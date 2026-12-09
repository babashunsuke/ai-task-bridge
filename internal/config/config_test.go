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
      - { owner: example-org, repo: sample-product, primary: true, source: "example-org/sample-product" }
      - { owner: example-org, repo: sample-driver, task_types: [unit-test, code-analysis] }
      - { owner: example-org, repo: sample-tools, task_types: [documentation] }
`

func TestMultipleRepositoriesPerProject(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, base))
	if err != nil {
		t.Fatalf("設定を読み込めません: %v", err)
	}
	p, ok := cfg.Project("sample-product")
	if !ok {
		t.Fatal("project が見つかりません")
	}
	if len(p.Repositories) != 3 {
		t.Fatalf("リポジトリ数が想定外です: %d", len(p.Repositories))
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
		{"unit-test", "example-org/sample-driver"},         // task_types で振り分け
		{"code-analysis", "example-org/sample-driver"},     // 同上
		{"documentation", "example-org/sample-tools"},      // 同上
		{"bug-reproduction", "example-org/sample-product"}, // 一致なし → primary
		{"unknown-task", "example-org/sample-product"},     // 一致なし → primary
	}
	for _, c := range cases {
		r, ok := p.RepositoryForTaskType(c.taskType)
		if !ok {
			t.Fatalf("%s: リポジトリを解決できません", c.taskType)
		}
		if got := r.FullName(); got != c.want {
			t.Fatalf("%s: 解決先が想定外です got=%s want=%s", c.taskType, got, c.want)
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
		t.Fatal("primary が無い設定が受理されました")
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
		t.Fatal("primary が複数ある設定が受理されました")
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
		t.Fatal("リポジトリ重複が受理されました")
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
		t.Fatal("gitea.enabled=true で repositories 未指定が受理されました")
	}
}

func TestShippedSamplesAreValid(t *testing.T) {
	for _, name := range []string{"config.minimal.yaml", "config.yaml.example"} {
		p := filepath.Join("..", "..", "configs", name)
		if _, err := os.Stat(p); err != nil {
			t.Skipf("%s が無いためスキップ", name)
		}
		if _, err := config.Load(p); err != nil {
			t.Fatalf("同梱サンプル %s が無効です: %v", name, err)
		}
	}
}
