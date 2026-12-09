// Package migrations は SQLite マイグレーション SQL を埋め込みます。
// SQL ファイルはリポジトリ直下の migrations/ に置く方針(設計書 §16)のため、
// 埋め込み専用の小さなパッケージをこのディレクトリに置いています。
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
