# MCP クライアント接続設定例

実装済みクライアント(Pi / Hermes)は実機の設定仕様を確認して作成しています。
ADOエージェント(Azure DevOps アクセス用の AI クライアント)は、一般的な JSON 設定形式で MCP サーバを登録します。以下の例は一般的な形式です。
**実際のバージョンで仕様が異なる場合は、そのクライアントの公式ドキュメントを優先してください。**

共通事項:
- エンドポイントは Streamable HTTP: `https://<bridge-host>/mcp`
- 認証は Bearer トークン(`Authorization: Bearer <token>`)。
- トークンはクライアントの安全な場所(環境変数・シークレットストア)に置く。
  **リポジトリや設定ファイルに平文でコミットしないこと。**
- トークンはロール別に発行する(requester / worker / observer)。

---

## 1. Pi (`~/.pi/agent/mcp.json` またはプロジェクトの `.pi/mcp.json`)

Pi は `url` を指定すると Streamable HTTP で接続します(`type: "http"` も可)。
`headers` には環境変数を `${VAR}` で埋め込めます。

```json
{
  "mcpServers": {
    "ai-task-bridge": {
      "type": "http",
      "url": "https://ai-task-bridge.internal.example/mcp",
      "headers": { "Authorization": "Bearer ${AI_TASK_BRIDGE_TOKEN}" },
      "description": "AI エージェント間の作業依頼・情報交換・成果物受け渡し",
      "timeout": 120
    }
  }
}
```

CLI で追加する場合:

```bash
pi mcp add ai-task-bridge --url https://ai-task-bridge.internal.example/mcp \
  --bearer-token-env-var AI_TASK_BRIDGE_TOKEN
pi mcp list
```

`/mcp` コマンドで接続状態を確認し、`/reload` で設定を再読込できます。

---

## 2. Hermes (`~/.hermes/config.yaml` の `mcp_servers`)

```yaml
mcp_servers:
  ai-task-bridge:
    url: "https://ai-task-bridge.internal.example/mcp"
    headers:
      Authorization: "Bearer ${AI_TASK_BRIDGE_TOKEN}"
    timeout: 180
    connect_timeout: 60
```

CLI で追加する場合:

```bash
hermes mcp add ai-task-bridge --url https://ai-task-bridge.internal.example/mcp --auth header
hermes mcp list
hermes mcp test ai-task-bridge
```

`--auth header` を選ぶとヘッダ認証の設定が生成されます。トークンは
`${AI_TASK_BRIDGE_TOKEN}` のように環境変数参照にしてください。

---

## 3. ADOエージェント(Azure DevOps クライアント AI)

ADOエージェント側は MCP サーバーを JSON で登録します(グローバル設定 `mcp.json`)
一般的な形式は次のとおりです。**バージョンによりキー名が異なる場合があるため、
各クライアントの設定画面 / 公式ドキュメントで確認してください。**

```json
{
  "mcpServers": {
    "ai-task-bridge": {
      "url": "https://ai-task-bridge.internal.example/mcp",
      "headers": {
        "Authorization": "Bearer ${AI_TASK_BRIDGE_TOKEN}"
      }
    }
  }
}
```

* ADOエージェントは `requester` ロールのトークンを使う。
* **Azure DevOps の PAT を MCP 設定に書かない**(ブリッジとは別管理)。
* ADO へアクセスする設定は、ADOエージェント自身の認証機構を使う。

---

## 4. Linux AI (Pi / Hermes 以外の自作エージェント)

Streamable HTTP に対応した MCP クライアントであれば、以下で接続できます。

```text
POST https://<bridge-host>/mcp
Authorization: Bearer <worker トークン>
Content-Type: application/json
Accept: application/json, text/event-stream
```

Go の公式 SDK(`github.com/modelcontextprotocol/go-sdk/mcp`)を使う例:

```go
transport := &mcp.StreamableClientTransport{
    Endpoint: "https://ai-task-bridge.internal.example/mcp",
    HTTPClient: &http.Client{Transport: bearerRoundTripper{token: os.Getenv("AI_TASK_BRIDGE_TOKEN")}},
}
session, err := mcp.NewClient(&mcp.Implementation{Name: "worker", Version: "1.0"}, nil).
    Connect(ctx, transport, nil)
```

`bearerRoundTripper` は各リクエストの `Authorization` ヘッダに `Bearer <token>` を付けるだけの実装です。

---

## 5. 接続確認

```bash
# ヘルスチェック(認証不要)
curl -s https://ai-task-bridge.internal.example/healthz

# 認証ありでの initialize
curl -s -X POST https://ai-task-bridge.internal.example/mcp \
  -H "Authorization: Bearer $AI_TASK_BRIDGE_TOKEN" \
  -H "Content-Type: application/json" \
  -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}'
```

401 が返る場合はトークン誤り、403 はロール/プロジェクト権限、404 は `mcp_path` の設定を確認してください。
