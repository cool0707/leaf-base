# leaf-base

社内サーバー1台で動くノーコードデータ管理ツールです。実行ファイル1つとデータディレクトリ1つだけで動作し、外部のDBサーバーやインターネット接続は不要です。

設計は [docs/requirements.md](docs/requirements.md) を参照してください。フェーズ1(メタデータ駆動CRUD)、フェーズ2(データブランチ)、フェーズ3(アプリ構造の開発ブランチ)を実装しています。

## ビルド

Go 1.27 以降と Node.js 22 以降が必要です。

```sh
make build     # bin/leaf-base
make release   # Windows / Linux 用をまとめて作成
make test
```

## 起動

```sh
bin/leaf-base -data ./data -addr :8080
```

初回はログに **セットアップトークン** が出力されます。ブラウザで `http://localhost:8080` を開き、トークンを入力して最初の管理者を作成してください。

| 引数 | 環境変数 | 既定値 | 内容 |
| --- | --- | --- | --- |
| `-data` | `LEAF_DATA` | `data` | データディレクトリ。必ずローカルディスクに置く |
| `-addr` | `LEAF_ADDR` | `:8080` | 待受アドレス |
| `-tls-cert` / `-tls-key` | `LEAF_TLS_CERT` / `LEAF_TLS_KEY` | | HTTPS で提供する場合の証明書と秘密鍵(PEM) |
| `-secure-cookie` | `LEAF_SECURE_COOKIE` | `false` | リバースプロキシで HTTPS を終端する場合に指定 |
| `-log-file` | `LEAF_LOG_FILE` | 標準エラー出力 | ログファイル。10MBごとに切り替え、5世代残す |
| `-backup-interval` | `LEAF_BACKUP_INTERVAL` | `24h` | 定期バックアップの間隔。`0` で無効 |
| `-backup-keep` | `LEAF_BACKUP_KEEP` | `7` | 保持世代数 |
| `-backup-copy-to` | `LEAF_BACKUP_COPY_TO` | | バックアップの複製先(別ディスクやファイルサーバー) |

### Windows サービス

管理者のコマンドプロンプトで登録します。サービスには画面がないため、`-log-file` を必ず指定してください。

```bat
sc.exe create leaf-base start= auto binPath= "\"C:\leaf-base\leaf-base.exe\" -data C:\leaf-base\data -log-file C:\leaf-base\logs\leaf-base.log"
sc.exe start leaf-base
```

### Linux (systemd)

```ini
[Unit]
Description=leaf-base
After=network.target

[Service]
User=leaf-base
ExecStart=/opt/leaf-base/leaf-base -data /var/lib/leaf-base
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

## バックアップと復元

バックアップは `<データディレクトリ>/backups/<UTC日時>/` に作られます。稼働中の `.db` ファイルを直接コピーしないでください。

復元するには、leaf-base を停止し、現在のデータディレクトリを別名で退避してから、バックアップの中身(`core.db` と `apps/`)を新しいデータディレクトリにコピーして起動します。

開発ブランチを本番に反映すると、直前の状態が復元ポイントとして保存されます。1つのアプリだけを戻す場合は、画面の「開発ブランチ」にある復元ポイントから、停止せずに戻せます。

## 開発

```sh
go run ./cmd/leaf-base        # API サーバー (:8080)
cd web && npm run dev         # 画面 (:5173、API は :8080 へ中継)
```
