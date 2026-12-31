package service

// 適用済みの手順は書き換えず、必ず末尾に追加する。

var coreMigrations = []string{`
CREATE TABLE users (
  id TEXT PRIMARY KEY,
  email TEXT NOT NULL UNIQUE COLLATE NOCASE,
  display_name TEXT NOT NULL,
  avatar_url TEXT,
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  password_hash TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
) STRICT;
CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL
) STRICT;
CREATE INDEX sessions_user ON sessions(user_id);
CREATE TABLE roles (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE
) STRICT;
-- app_id = '*' は全アプリ。
CREATE TABLE permissions (
  role_id TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
  app_id TEXT NOT NULL,
  action TEXT NOT NULL,
  PRIMARY KEY (role_id, app_id, action)
) STRICT;
CREATE TABLE user_roles (
  user_id TEXT NOT NULL REFERENCES users(id),
  role_id TEXT NOT NULL REFERENCES roles(id),
  PRIMARY KEY (user_id, role_id)
) STRICT;
INSERT INTO roles VALUES ('admin','管理者'),('member','一般');
INSERT INTO permissions VALUES
  ('admin','*','system.admin'),
  ('member','*','record.read'),
  ('member','*','record.write');
CREATE TABLE apps (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','deleted')),
  created_by TEXT NOT NULL REFERENCES users(id),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
) STRICT;
CREATE TABLE tasks (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'todo' CHECK (status IN ('todo','in_progress','done')),
  priority TEXT NOT NULL DEFAULT 'normal' CHECK (priority IN ('low','normal','high')),
  due_date TEXT,
  assignee_id TEXT REFERENCES users(id),
  created_by TEXT NOT NULL REFERENCES users(id),
  app_id TEXT REFERENCES apps(id),
  target_table TEXT,
  target_record_id TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
) STRICT;
CREATE INDEX tasks_assignee ON tasks(assignee_id, status);
CREATE INDEX tasks_target ON tasks(app_id, target_table, target_record_id);
CREATE TABLE notifications (
  id TEXT PRIMARY KEY,
  recipient_id TEXT NOT NULL REFERENCES users(id),
  event_type TEXT NOT NULL,
  title TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  link_url TEXT NOT NULL DEFAULT '',
  is_read INTEGER NOT NULL DEFAULT 0,
  read_at TEXT,
  created_at TEXT NOT NULL
) STRICT;
CREATE INDEX notifications_recipient ON notifications(recipient_id, created_at);
CREATE TABLE processed_events (
  event_id TEXT PRIMARY KEY,
  processed_at TEXT NOT NULL
) STRICT;
`, `
-- 開発ブランチ(アプリ構造ブランチ)の台帳。base_schema は作成時点の定義で、マージ時の比較の基準にする。
CREATE TABLE app_branches (
  id TEXT PRIMARY KEY,
  app_id TEXT NOT NULL REFERENCES apps(id),
  name TEXT NOT NULL,
  with_data INTEGER NOT NULL,
  status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','merged','discarded')),
  base_schema TEXT NOT NULL CHECK (json_valid(base_schema)),
  summary TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(summary)),
  created_by TEXT NOT NULL REFERENCES users(id),
  created_at TEXT NOT NULL,
  closed_by TEXT REFERENCES users(id),
  closed_at TEXT
) STRICT;
CREATE INDEX app_branches_app ON app_branches(app_id, status);
`, `
-- 社内の認証基盤(OIDC・AD)のアカウントと利用者の対応。これだけを使う利用者の password_hash は空にする。
CREATE TABLE identities (
  provider TEXT NOT NULL CHECK (provider IN ('oidc','ad')),
  issuer TEXT NOT NULL,
  subject TEXT NOT NULL,
  user_id TEXT NOT NULL REFERENCES users(id),
  created_at TEXT NOT NULL,
  PRIMARY KEY (provider, issuer, subject),
  UNIQUE (user_id, provider)
) STRICT;
`, `
-- 管理者が付けたロール(manual)と、ADの属性・グループから自動で付いたロール(directory)を分けて持つ。
CREATE TABLE user_roles_new (
  user_id TEXT NOT NULL REFERENCES users(id),
  role_id TEXT NOT NULL REFERENCES roles(id),
  source TEXT NOT NULL CHECK (source IN ('manual','directory')),
  PRIMARY KEY (user_id, role_id, source)
) STRICT;
INSERT INTO user_roles_new SELECT user_id, role_id, 'manual' FROM user_roles;
DROP TABLE user_roles;
ALTER TABLE user_roles_new RENAME TO user_roles;
CREATE TABLE settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL CHECK (json_valid(value)),
  updated_by TEXT NOT NULL REFERENCES users(id),
  updated_at TEXT NOT NULL
) STRICT;
`, `
-- 部署は1つのツリー。level_id は settings の org_levels にある段階(局・部・課など)のID。
CREATE TABLE departments (
  id TEXT PRIMARY KEY,
  parent_id TEXT REFERENCES departments(id),
  level_id TEXT NOT NULL,
  name TEXT NOT NULL
) STRICT;
CREATE INDEX departments_parent ON departments(parent_id);
ALTER TABLE users ADD COLUMN department_id TEXT REFERENCES departments(id);
ALTER TABLE users ADD COLUMN title TEXT NOT NULL DEFAULT '';
CREATE INDEX users_department ON users(department_id);
CREATE TABLE settings_new (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL CHECK (json_valid(value)),
  updated_by TEXT REFERENCES users(id), -- 初期値は空
  updated_at TEXT NOT NULL
) STRICT;
INSERT INTO settings_new SELECT * FROM settings;
DROP TABLE settings;
ALTER TABLE settings_new RENAME TO settings;
INSERT INTO settings VALUES ('org_levels', '[{"id":"l1","name":"局"},{"id":"l2","name":"部"},{"id":"l3","name":"課"}]', NULL, '');
`, `
-- テーブル・項目ごとの権限。field_id が空ならテーブル全体。行がなければ制限なし、あれば grants に挙げたロールだけが使える。
-- アプリのDBに置くと、復元したときに権限まで古い状態に戻ってしまうため、ここに持つ。
CREATE TABLE access_rules (
  app_id TEXT NOT NULL,
  object_id TEXT NOT NULL,
  field_id TEXT NOT NULL,
  grants TEXT NOT NULL CHECK (json_valid(grants)),
  updated_by TEXT NOT NULL REFERENCES users(id),
  updated_at TEXT NOT NULL,
  PRIMARY KEY (app_id, object_id, field_id)
) STRICT;
`, `
-- アプリの画面のキーカラー(#rrggbb)。空なら標準の色。
ALTER TABLE apps ADD COLUMN color TEXT NOT NULL DEFAULT '';
`, `
-- 丸いアイコンの背景色(#rrggbb)と、プロフィール画像のファイル名。どちらも空なら標準の表示。
ALTER TABLE users ADD COLUMN avatar_color TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN avatar_file TEXT NOT NULL DEFAULT '';
`}

var appMigrations = []string{`
CREATE TABLE _meta_app (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  schema_version INTEGER NOT NULL,
  plugins TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(plugins))
) STRICT;
INSERT INTO _meta_app (id, schema_version) VALUES (1, 1);
CREATE TABLE _meta_objects (
  id TEXT PRIMARY KEY,
  physical_name TEXT NOT NULL UNIQUE,
  label TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  title_field_id TEXT,
  position INTEGER NOT NULL,
  created_at TEXT NOT NULL
) STRICT;
CREATE TABLE _meta_fields (
  id TEXT PRIMARY KEY,
  object_id TEXT NOT NULL REFERENCES _meta_objects(id) ON DELETE CASCADE,
  physical_name TEXT NOT NULL,
  label TEXT NOT NULL,
  type TEXT NOT NULL,
  required INTEGER NOT NULL DEFAULT 0,
  is_unique INTEGER NOT NULL DEFAULT 0,
  options TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(options)),
  position INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE (object_id, physical_name)
) STRICT;
CREATE TABLE _meta_views (
  id TEXT PRIMARY KEY,
  object_id TEXT NOT NULL REFERENCES _meta_objects(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  config TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config)),
  position INTEGER NOT NULL,
  created_at TEXT NOT NULL
) STRICT;
-- 全レコード更新の変更ログ。フェーズ2の競合検知の基準になる。
CREATE TABLE record_changes (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  table_id TEXT NOT NULL,
  record_id TEXT NOT NULL,
  action_type TEXT NOT NULL CHECK (action_type IN ('CREATE','UPDATE','DELETE')),
  changes TEXT NOT NULL CHECK (json_valid(changes)),
  actor_id TEXT NOT NULL,
  source TEXT NOT NULL,
  created_at TEXT NOT NULL
) STRICT;
CREATE INDEX record_changes_record ON record_changes(table_id, record_id, seq);
-- core.db へ未反映のイベント。反映が済んだ行は削除する。
CREATE TABLE outbox (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL UNIQUE,
  event_type TEXT NOT NULL,
  payload TEXT NOT NULL CHECK (json_valid(payload)),
  attempts INTEGER NOT NULL DEFAULT 0,
  last_error TEXT,
  created_at TEXT NOT NULL
) STRICT;
`, `
CREATE TABLE data_branches (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  target_table TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','in_review','merged','discarded')),
  base_seq INTEGER NOT NULL,
  version INTEGER NOT NULL DEFAULT 1,
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL,
  closed_by TEXT,
  closed_at TEXT
) STRICT;
CREATE INDEX data_branches_target ON data_branches(target_table, status);
-- changes は {フィールドID: {"old": 値, "new": 値}}。SQL で本番の列に重ねるため、値は業務テーブルと同じ格納形式で持つ。
-- base_seq はこのレコードの競合検知の基準。競合を解消すると、解消した時点まで進める。
CREATE TABLE data_changesets (
  id TEXT PRIMARY KEY,
  branch_id TEXT NOT NULL REFERENCES data_branches(id),
  record_id TEXT NOT NULL,
  action_type TEXT NOT NULL CHECK (action_type IN ('CREATE','UPDATE','DELETE')),
  changes TEXT NOT NULL CHECK (json_valid(changes)),
  base_seq INTEGER NOT NULL,
  version INTEGER NOT NULL DEFAULT 1,
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_by TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE (branch_id, record_id)
) STRICT;
`, `
-- 型を変えたフィールドの以前の定義。until_seq までの変更ログと、created_at までに完了したデータブランチは、
-- 以前の型の値を持つため、この定義で読む。
CREATE TABLE _meta_field_versions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  field_id TEXT NOT NULL,
  until_seq INTEGER NOT NULL,
  type TEXT NOT NULL,
  options TEXT NOT NULL CHECK (json_valid(options)),
  created_at TEXT NOT NULL
) STRICT;
CREATE INDEX _meta_field_versions_field ON _meta_field_versions(field_id, id);
`, `
-- 自動で入れる項目の連番。grp は SEQ の引数で分けた組、last は最後に使った番号。レコードを消しても戻さない。
CREATE TABLE _sequences (
  field_id TEXT NOT NULL REFERENCES _meta_fields(id) ON DELETE CASCADE,
  grp TEXT NOT NULL,
  last INTEGER NOT NULL,
  PRIMARY KEY (field_id, grp)
) STRICT, WITHOUT ROWID;
`}
