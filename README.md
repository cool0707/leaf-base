# leaf-base

社内サーバー1台で動くノーコードデータ管理ツールです。実行ファイル1つとデータディレクトリ1つだけで動作し、外部のDBサーバーやインターネット接続は不要です。

設計は [docs/requirements.md](docs/requirements.md) を参照してください。フェーズ1(メタデータ駆動CRUD)、フェーズ2(データブランチ)、フェーズ3(アプリ構造の開発ブランチ)と、社内アカウント(OIDC・Active Directory)でのログインを実装しています。

## ビルド

Go 1.27 以降と Node.js 22 以降が必要です。

```sh
make build     # bin/leaf-base
make release   # Windows / Linux 用をまとめて作成
make test
```

## ダウンロード

[Actions](https://github.com/cool0707/leaf-base/actions/workflows/ci.yml?query=branch%3Amain+is%3Asuccess) で最新の実行結果を開き、一番下の「Artifacts」からダウンロードします。GitHubへのログインが必要で、保存期間は90日です。

- `leaf-base-windows-amd64`: ZIPを展開すると `leaf-base.exe` が入っています。
- `leaf-base-linux-amd64`: ZIPの中の `tar.gz` を展開すると `leaf-base` が入っています。

CI は push するたびに、書式・型のチェック、Linux と Windows でのテスト、ビルド、Windows での起動確認を行います。

## はじめて使う(Windows)

1. このパソコンの中に空のフォルダーを作り、`leaf-base.exe` を置きます。ZIPで受け取った場合は、先に展開してください。共有フォルダーでは使えません。
2. `leaf-base.exe` をダブルクリックします。コンソールとブラウザが開き、初期設定の画面が出ます。「WindowsによってPCが保護されました」と出たら、「詳細情報」から実行してください(実行ファイルに署名がないため)。
3. 最初の管理者を作り、「このパソコンだけ」か「社内のほかのパソコンからも使う」かを選びます。初期設定が終わるまでは、ほかのパソコンからは開けません。

- データとログは、実行ファイルの隣の `data` フォルダーに保存します。
- コンソールを閉じると止まります。次からもダブルクリックで起動します。動いているときにもう一度ダブルクリックすると、ブラウザだけが開きます。
- ポート8080をほかのソフトが使っているときは、8081、8082…から空いている番号を自動で選びます。2回目以降の起動で塞がっていた場合も同じです(その回だけで、空けば元に戻ります)。アドレスが変わるので、ほかの人には新しいアドレスを伝えてください。
- 使う範囲とポートは、あとから「管理」画面の「接続」で変更できます。
- ほかのパソコンから開けないときは、管理者のコマンドプロンプトで受信を許可します: `netsh advfirewall firewall add rule name="leaf-base" dir=in action=allow protocol=TCP localport=8080`
- パソコンを起動するだけで使えるようにするには、[Windows サービス](#windows-サービス)として登録します。
- 「社内のほかのパソコンからも使う」では、証明書を指定しない限り通信は暗号化されません。HTTPSにするには、`-tls-cert` と `-tls-key` を指定して起動します。

## 起動

```sh
bin/leaf-base -data ./data -addr :8080
```

初回はログに **セットアップトークン** が出力されます。ブラウザで `http://localhost:8080` を開き、トークンを入力して最初の管理者を作成してください。`-open` を付けると、Windowsでダブルクリックしたときと同じように、トークン付きのアドレスでブラウザが開きます。

| 引数 | 環境変数 | 既定値 | 内容 |
| --- | --- | --- | --- |
| `-open` | | | ブラウザで開き、画面には案内だけを出す。ログの既定は `data/logs/leaf-base.log`、データの既定は実行ファイルの隣の `data` になる |
| `-data` | `LEAF_DATA` | `data` | データディレクトリ。必ずローカルディスクに置く |
| `-addr` | `LEAF_ADDR` | 画面で保存した設定、なければ `:8080` | 待受アドレス。省略時は、ポートが使われていれば空いている番号に変える。指定すると、番号は変えず、使われていれば起動しない。また、画面の「接続」からは変更できない |
| `-tls-cert` / `-tls-key` | `LEAF_TLS_CERT` / `LEAF_TLS_KEY` | | HTTPS で提供する場合の証明書と秘密鍵(PEM) |
| `-secure-cookie` | `LEAF_SECURE_COOKIE` | `false` | リバースプロキシで HTTPS を終端する場合に指定 |
| `-auth-config` | `LEAF_AUTH_CONFIG` | | 社内アカウントでログインするための設定ファイル([後述](#社内アカウントでのログイン)) |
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

## 社内アカウントでのログイン

設定ファイル(JSON)を作り、`-auth-config` で指定します。`oidc` と `ad` は片方だけでも使えます。OIDCのクライアントシークレットが入るため、leaf-base を実行するユーザーだけが読めるようにしてください。

```json
{
  "publicUrl": "https://leaf.corp.example",
  "newUserRoles": ["一般"],
  "oidc": {
    "issuer": "https://idp.corp.example/realms/corp",
    "clientId": "leaf-base",
    "clientSecret": "..."
  },
  "ad": {
    "urls": ["ldaps://dc1.corp.example", "ldaps://dc2.corp.example"],
    "domain": "CORP",
    "requiredGroup": "CN=leaf-users,OU=Groups,DC=corp,DC=example"
  }
}
```

| 項目 | 内容 |
| --- | --- |
| `publicUrl` | 利用者がブラウザで開くアドレス。`oidc` を使う場合に必須 |
| `newUserRoles` | OIDCかADで初めてログインした人に付けるロール名。省略すると何も付かず、管理者がロールを付けるまでアプリは見えない。システム管理の権限を含むロールは付かない |
| `oidc.issuer` | 認証サーバーの発行元URL。Entra ID は `https://login.microsoftonline.com/<テナントID>/v2.0` |
| `oidc.clientId` / `clientSecret` | 認証サーバーに登録したクライアント。戻り先URLには `<publicUrl>/api/auth/oidc/callback` を登録する |
| `oidc.scopes` | 省略時は `openid` `profile` `email` |
| `ad.urls` | ドメインコントローラー。`ldaps://` のみ。先頭から順に接続する |
| `ad.domain` | NetBIOSドメイン名(`CORP\alice` の `CORP`)。`whoami` コマンドで確認できる |
| `ad.requiredGroup` | 利用を許可するグループの識別名(任意)。入れ子のグループも対象。`Domain Users` などのプライマリグループは指定できない |
| `ad.maxFailures` / `failureWindowMinutes` | 失敗が続いた人の受付を止める回数(既定3)と、回数が0に戻るまでの分数(既定30)。**回数はADのロックのしきい値より少なく、分数はADの「ロックアウト カウンターのリセット」以上にする** |
| `oidc.label` / `ad.label` | ログイン画面での表示名 |
| `oidc.caFile` / `ad.caFile` | 社内の認証局の証明書(PEM)。OSに登録済みなら不要 |

- `ad` を使うには、leaf-base 自体も HTTPS で提供する必要があります(`-tls-cert` / `-tls-key`、またはリバースプロキシと `-secure-cookie`)。
- サーバーのAD参加や、検索用のサービスアカウントは不要です。Windowsのパスワードは確認に使うだけで、保存もログ出力もしません。
- 誰が利用できるかは、OIDCでは認証サーバー側で制限してください。
- 既に leaf-base のユーザーがいる人は、いつものパスワードでログインし、右上のメニューの「ログイン方法」から連携します。同じメールアドレスでも、自動では引き継ぎません。連携後は、管理者を除いて leaf-base のパスワードは使えなくなります。
- 認証サーバーが止まったときのため、最初の管理者のパスワードは残しておいてください。
- 社内アカウントでのログインは12時間で切れます。社内アカウントを止めた人をすぐに締め出すには、leaf-base の管理画面でも無効にしてください。

### ADのグループや属性からロールを付ける

「管理」画面の「Active Directoryとの対応」で設定します。

1. 自分のWindowsアカウントで「ADから読み込む」を押すと、グループ、属性、使われている値を一覧から選べるようになります。パスワードは保存しません。
2. 「グループ○○に入っている」「部署が○○で始まる」などの条件と、付けるロールを選びます。1つの割り当てに複数の条件を入れると、すべてに当てはまる人だけに付きます。
3. 「保存する前に試す」で、特定の人に付くロールを確かめてから保存します。

- 判定は、ADでログインするたびに行います。当てはまらなくなったロールは外れます。管理者が手で付けたロールは変わりません。
- 割り当てを消すと、その割り当てだけで付いていたロールは、すぐに全員から外れます。
- グループは入れ子も対象です。配布リストは対象になりません。グループの名前を変えても、割り当ては有効です。
- 電話番号や事業所(`physicalDeliveryOfficeName`)など、ADの既定で本人が書き換えられる属性は条件に使えません。自分でロールを付けられてしまうためです。会社の設定で本人が書き換えられるようにした属性も、ログイン時に検出して無視します。
- OIDCでのログインでは判定しません。両方を連携した人のロールは、最後にADでログインしたときのままになります。
- 表示名とメールアドレスに使う属性も選べます。ログインのたびに更新することもできます。

## 部署と役職

「管理」画面の「部署」で、部署のツリーを作ります。ユーザーの部署と役職は、ユーザーの編集画面で設定します。担当者などを選ぶ欄には、部署と役職も表示されます。

- 段階は「局 › 部 › 課」から始まり、名前の変更、追加(途中にも可)、削除ができます。最大8段階です。
- 「局の直下に課」のように、段階を飛ばしても構いません。
- 部署の名前や上の部署を変えると、所属する人や下の部署にもそのまま反映されます。
- 下の部署や所属する人(無効なユーザーも含む)がいる部署は削除できません。
- 1人が所属できる部署は1つです。兼務には対応していません。

ADから自動で入れるには、「Active Directoryとの対応」で役職と部署に使う属性を選びます。部署は、段階ごとに別の属性を選ぶか、「営業局/営業部/第一課」のような1つの属性を区切って使えます。

- leaf-base にない部署は、ログインしたときに自動で追加します。
- 「ADでログインするたびに更新する」を選ばないと、最初の登録のときだけ反映します。すでにいるユーザーにも入れるには、これを選んでください。
- 更新する設定では、ADで空の人は部署や役職も空になります。leaf-base で部署名を変えても、ADが古い名前のままだと、次のログインで古い名前の部署がまた作られます。

## バックアップと復元

バックアップは `<データディレクトリ>/backups/<UTC日時>/` に作られます。稼働中の `.db` ファイルを直接コピーしないでください。

復元するには、leaf-base を停止し、現在のデータディレクトリを別名で退避してから、バックアップの中身(`core.db` と `apps/`)を新しいデータディレクトリにコピーして起動します。

開発ブランチを本番に反映すると、直前の状態が復元ポイントとして保存されます。1つのアプリだけを戻す場合は、画面の「開発ブランチ」にある復元ポイントから、停止せずに戻せます。

## 開発

ADのテストは、環境変数 `LEAF_TEST_AD_URL` と `LEAF_TEST_AD_CA` を指定したときだけ動きます。必要な利用者は `internal/extauth/extauth_test.go` を参照してください。

```sh
go run ./cmd/leaf-base        # API サーバー (:8080)
cd web && npm run dev         # 画面 (:5173、API は :8080 へ中継)
```
