# OSS ライセンス一覧

本プロジェクトが利用する Go モジュールとライセンスです。
`go list -m all` と各モジュールの LICENSE ファイルをもとに作成しました。
ビルド時の最終的な依存は `go mod graph` / `go list -m all` で確認してください。

## 直接依存

| モジュール | バージョン | ライセンス |
|---|---|---|
| github.com/modelcontextprotocol/go-sdk | v1.9.1 | MIT → Apache-2.0 へ移行中(配布物に両ライセンス同梱) |
| modernc.org/sqlite | v1.52.0 | BSD-3-Clause |
| gopkg.in/yaml.v3 | v3.0.1 | MIT / Apache-2.0(デュアル) |
| github.com/google/jsonschema-go | v0.4.3 | MIT |

## 間接依存

| モジュール | バージョン | ライセンス |
|---|---|---|
| cloud.google.com/go/compute/metadata | v0.3.0 | Apache-2.0 |
| github.com/dustin/go-humanize | v1.0.1 | MIT |
| github.com/golang-jwt/jwt/v5 | v5.3.1 | MIT |
| github.com/google/go-cmp | v0.7.0 | BSD-3-Clause |
| github.com/google/pprof | v0.0.0-20250317173921 | Apache-2.0 |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/hashicorp/golang-lru/v2 | v2.0.7 | MPL-2.0 |
| github.com/mattn/go-isatty | v0.0.24 | MIT |
| github.com/ncruces/go-strftime | v1.0.0 | MIT |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748 | BSD-3-Clause |
| github.com/segmentio/asm | v1.1.3 | MIT |
| github.com/segmentio/encoding | v0.5.4 | MIT |
| github.com/yosida95/uritemplate/v3 | v3.0.2 | BSD-3-Clause |
| golang.org/x/mod | v0.41.0 | BSD-3-Clause |
| golang.org/x/oauth2 | v0.35.0 | BSD-3-Clause |
| golang.org/x/sync | v0.23.0 | BSD-3-Clause |
| golang.org/x/sys | v0.48.0 | BSD-3-Clause |
| golang.org/x/time | v0.15.0 | BSD-3-Clause |
| golang.org/x/tools | v0.50.0 | BSD-3-Clause |
| gopkg.in/check.v1 | v0.0.0-20161208181325 | BSD-2-Clause |
| modernc.org/cc/v4 | v4.29.7 | BSD-3-Clause |
| modernc.org/ccgo/v4 | v4.36.1 | BSD-3-Clause |
| modernc.org/fileutil | v1.4.0 | BSD-3-Clause |
| modernc.org/gc/v2 | v2.6.5 | BSD-3-Clause |
| modernc.org/gc/v3 | v3.1.5 | BSD-3-Clause |
| modernc.org/goabi0 | v0.2.0 | BSD-3-Clause |
| modernc.org/libc | v1.77.1 | BSD-3-Clause |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause |
| modernc.org/memory | v1.12.1 | BSD-3-Clause |
| modernc.org/opt | v0.2.0 | BSD-3-Clause |
| modernc.org/sortutil | v1.2.1 | BSD-3-Clause |
| modernc.org/strutil | v1.2.1 | BSD-3-Clause |
| modernc.org/token | v1.1.0 | BSD-3-Clause |

## 備考

* `modernc.org/sqlite` は CGO 不要の SQLite 実装で、SQLite 本体(パブリックドメイン)を含みます。
* `github.com/hashicorp/golang-lru/v2` は MPL-2.0 です。改変せず依存として利用する限り、
  本プロジェクトのコードに MPL のソース公開義務は波及しません。
* 完全なライセンス本文は各モジュールのソース(`$(go env GOMODCACHE)/<module>@<version>/LICENSE`)に
  同梱されています。再配布時はこれらを同梱してください。

## ライセンス一覧の再生成

```bash
go list -m -f '{{if not .Main}}{{.Path}} {{.Version}}{{end}}' all | sort
# 各モジュールの LICENSE を確認:
for m in $(go list -m -f '{{if not .Main}}{{.Path}}@{{.Version}}{{end}}' all); do
  d=$(go mod download -json "$m" | grep '"Dir"' | sed 's/.*: "\(.*\)".*/\1/')
  echo "== $m"; ls "$d" | grep -iE '^(LICEN[CS]E|COPYING)'
done
```
