// Package httpapi はHTTPとサービス層の変換だけを行う。業務ルールはここに書かない。
package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/cool0707/leaf-base/internal/extauth"
	"github.com/cool0707/leaf-base/internal/service"
)

const (
	cookieName  = "leaf_session"
	maxBodySize = 4 << 20
	maxAvatar   = 1 << 20
)

type api struct {
	svc          *service.Service
	secureCookie bool
	auth         Auth
}

// ServerInfo は接続の受け付け方。Fixed なら画面からは変えられない。
type ServerInfo struct {
	service.ServerSettings
	Fixed   bool     `json:"fixed"`
	Console bool     `json:"console"` // コンソールを閉じると止まる
	URLs    []string `json:"urls"`    // ほかのパソコンから開くアドレス
}

// Server は待受の状態を返し、切り替える。
type Server interface {
	Info() ServerInfo
	Change(service.ServerSettings) error
}

type handler func(w http.ResponseWriter, r *http.Request) (any, error)
type authed func(r *http.Request, a service.Actor) (any, error)

// New はAPIとフロントエンドを提供するハンドラーを返す。
// secureCookie は HTTPS で提供する場合(リバースプロキシでの終端を含む)に true にする。
func New(svc *service.Service, static fs.FS, secureCookie bool, auth Auth, server Server) http.Handler {
	h := &api{svc, secureCookie, auth}
	mux := http.NewServeMux()
	open := func(pattern string, fn handler) { mux.HandleFunc(pattern, h.wrap(fn)) }
	on := func(pattern string, fn authed) {
		open(pattern, func(w http.ResponseWriter, r *http.Request) (any, error) {
			a, err := h.actor(r)
			if err != nil {
				return nil, err
			}
			return fn(r, a)
		})
	}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	open("GET /api/status", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		need, err := svc.NeedsSetup(r.Context())
		return map[string]any{"needsSetup": need, "auth": auth.methods()}, err
	})
	open("POST /api/setup", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := body[struct{ Token, Email, DisplayName, Password string }](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.Setup(r.Context(), in.Token, in.Email, in.DisplayName, in.Password)
	})
	open("POST /api/login", h.login)
	open("POST /api/logout", h.logout)
	open("POST /api/auth/ad", h.loginAD)
	open("POST /api/auth/ad/link", func(w http.ResponseWriter, r *http.Request) (any, error) {
		a, err := h.actor(r)
		if err != nil {
			return nil, err
		}
		return h.linkAD(w, r, a)
	})
	open("POST /api/auth/oidc", h.startOIDC)
	mux.HandleFunc("GET "+extauth.CallbackPath, h.finishOIDC)
	on("GET /api/me/logins", func(r *http.Request, a service.Actor) (any, error) { return svc.Logins(r.Context(), a) })
	on("GET /api/me", func(_ *http.Request, a service.Actor) (any, error) { return a, nil })
	on("PUT /api/me/password", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct{ Current, Next string }](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.ChangePassword(r.Context(), a, in.Current, in.Next)
	})

	on("PUT /api/me/avatar-color", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct{ Color string }](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.SetAvatarColor(r.Context(), a, in.Color)
	})
	on("PUT /api/me/avatar", func(r *http.Request, a service.Actor) (any, error) {
		data, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxAvatar))
		if err != nil {
			return nil, badRequest("画像を受け取れませんでした。1MB以内のファイルを選んでください")
		}
		return nil, svc.SetAvatar(r.Context(), a, data)
	})
	on("DELETE /api/me/avatar", func(r *http.Request, a service.Actor) (any, error) { return nil, svc.DeleteAvatar(r.Context(), a) })
	on("GET /api/avatars/{user}/{file}", func(r *http.Request, _ service.Actor) (any, error) {
		data, err := svc.Avatar(r.Context(), r.PathValue("user"), r.PathValue("file"))
		return picture(data), err
	})

	// ユーザー・ロール・バックアップ
	on("GET /api/users", func(r *http.Request, _ service.Actor) (any, error) { return svc.ListUserRefs(r.Context()) })
	on("GET /api/org", func(r *http.Request, _ service.Actor) (any, error) { return svc.Org(r.Context()) })
	on("PUT /api/admin/org-levels", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[[]service.OrgLevel](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.SaveOrgLevels(r.Context(), a, in)
	})
	saveDepartment := func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.Department](r)
		if err != nil {
			return nil, err
		}
		in.ID = r.PathValue("id")
		return created(svc.SaveDepartment(r.Context(), a, in))
	}
	on("POST /api/admin/departments", saveDepartment)
	on("PUT /api/admin/departments/{id}", saveDepartment)
	on("DELETE /api/admin/departments/{id}", func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.DeleteDepartment(r.Context(), a, r.PathValue("id"))
	})
	on("GET /api/admin/users", func(r *http.Request, a service.Actor) (any, error) { return svc.ListUsers(r.Context(), a) })
	on("POST /api/admin/users", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.UserInput](r)
		if err != nil {
			return nil, err
		}
		return created(svc.CreateUser(r.Context(), a, in))
	})
	on("PUT /api/admin/users/{id}", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.UserInput](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.UpdateUser(r.Context(), a, r.PathValue("id"), in)
	})
	on("DELETE /api/admin/users/{id}/logins/{provider}", func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.Unlink(r.Context(), a, r.PathValue("id"), r.PathValue("provider"))
	})
	on("GET /api/admin/roles", func(r *http.Request, a service.Actor) (any, error) { return svc.ListRoles(r.Context(), a) })
	saveRole := func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.Role](r)
		if err != nil {
			return nil, err
		}
		in.ID = r.PathValue("id")
		return created(svc.SaveRole(r.Context(), a, in))
	}
	on("POST /api/admin/roles", saveRole)
	on("PUT /api/admin/roles/{id}", saveRole)
	const directory = "/api/admin/directory"
	on("GET "+directory, func(r *http.Request, a service.Actor) (any, error) { return svc.DirectorySettings(r.Context(), a) })
	on("PUT "+directory, func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.DirectorySettings](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.SaveDirectorySettings(r.Context(), a, in)
	})
	on("POST "+directory+"/browse", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct{ Username, Password string }](r)
		if err != nil {
			return nil, err
		}
		return svc.BrowseDirectory(r.Context(), a, in.Username, in.Password)
	})
	on("POST "+directory+"/test", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct {
			Username, Password, Target string
			Settings                   service.DirectorySettings
		}](r)
		if err != nil {
			return nil, err
		}
		return svc.TestDirectory(r.Context(), a, in.Username, in.Password, in.Target, in.Settings)
	})
	on("GET /api/admin/server", func(_ *http.Request, a service.Actor) (any, error) {
		if !a.IsAdmin() {
			return nil, &service.Error{Code: service.CodeForbidden, Message: "この操作を行う権限がありません"}
		}
		return server.Info(), nil
	})
	on("PUT /api/admin/server", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.ServerSettings](r)
		if err != nil {
			return nil, err
		}
		if server.Info().Fixed {
			return nil, &service.Error{Code: service.CodeConflict, Message: "起動時の引数で指定されているため、画面からは変更できません"}
		}
		if ip, err := netip.ParseAddrPort(r.RemoteAddr); !in.LAN && (err != nil || !ip.Addr().Unmap().IsLoopback()) {
			return nil, &service.Error{Code: service.CodeInvalid, Message: "「このパソコンだけ」にすると今の画面が使えなくなります。サーバーのパソコンで開いて変更してください"}
		}
		if err := svc.ChangeServerSettings(r.Context(), a, in, func() error { return server.Change(in) }); err != nil {
			return nil, err
		}
		return server.Info(), nil
	})
	on("GET /api/admin/backups", func(_ *http.Request, a service.Actor) (any, error) { return svc.ListBackups(a) })
	on("POST /api/admin/backups", func(r *http.Request, a service.Actor) (any, error) {
		return created(svc.CreateBackup(r.Context(), a))
	})

	// アプリ
	on("GET /api/apps", func(r *http.Request, a service.Actor) (any, error) { return svc.ListApps(r.Context(), a) })
	on("POST /api/apps", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.AppInput](r)
		if err != nil {
			return nil, err
		}
		return created(svc.CreateApp(r.Context(), a, in))
	})
	on("PUT /api/apps/{app}", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.AppInput](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.UpdateApp(r.Context(), a, r.PathValue("app"), in)
	})
	on("DELETE /api/apps/{app}", func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.DeleteApp(r.Context(), a, r.PathValue("app"))
	})

	// 開発ブランチ(アプリ構造)。中の操作は {app} に「アプリID@ブランチID」を指定して、本番と同じAPIで行う
	const devs = "/api/apps/{app}/dev-branches"
	type mergeInput struct {
		Fingerprint string
		Takes       map[string]string
	}
	on("GET "+devs, func(r *http.Request, a service.Actor) (any, error) {
		return svc.ListDevBranches(r.Context(), a, r.PathValue("app"))
	})
	on("POST "+devs, func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct {
			Name     string
			WithData bool
		}](r)
		if err != nil {
			return nil, err
		}
		return created(svc.CreateDevBranch(r.Context(), a, r.PathValue("app"), in.Name, in.WithData))
	})
	on("DELETE "+devs+"/{dev}", func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.DiscardDevBranch(r.Context(), a, r.PathValue("app"), r.PathValue("dev"))
	})
	on("POST "+devs+"/{dev}/diff", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[mergeInput](r)
		if err != nil {
			return nil, err
		}
		return svc.DevBranchDiff(r.Context(), a, r.PathValue("app"), r.PathValue("dev"), in.Takes)
	})
	on("POST "+devs+"/{dev}/merge", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[mergeInput](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.MergeDevBranch(r.Context(), a, r.PathValue("app"), r.PathValue("dev"), in.Fingerprint, in.Takes)
	})
	on("GET /api/apps/{app}/restore-points", func(r *http.Request, a service.Actor) (any, error) {
		return svc.ListRestorePoints(r.Context(), a, r.PathValue("app"))
	})
	on("POST /api/apps/{app}/restore", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct{ Name string }](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.RestoreApp(r.Context(), a, r.PathValue("app"), in.Name)
	})

	// メタデータ
	on("GET /api/apps/{app}/schema", func(r *http.Request, a service.Actor) (any, error) {
		return svc.Schema(r.Context(), a, r.PathValue("app"))
	})
	const objects = "/api/apps/{app}/objects"
	const object = objects + "/{obj}"
	on("POST "+objects, func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.ObjectInput](r)
		if err != nil {
			return nil, err
		}
		return created(svc.CreateObject(r.Context(), a, r.PathValue("app"), in))
	})
	on("PUT "+object, func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.ObjectInput](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.UpdateObject(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), in)
	})
	on("DELETE "+object, func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.DeleteObject(r.Context(), a, r.PathValue("app"), r.PathValue("obj"))
	})
	on("POST "+object+"/fields", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.Field](r)
		if err != nil {
			return nil, err
		}
		return created(svc.CreateField(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), in))
	})
	on("PUT "+object+"/fields/{field}", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.Field](r)
		if err != nil {
			return nil, err
		}
		warnings, err := svc.UpdateField(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("field"), in)
		return map[string][]string{"warnings": warnings}, err
	})
	on("POST "+object+"/formula", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.FormulaInput](r)
		if err != nil {
			return nil, err
		}
		return svc.PreviewFormula(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), in)
	})
	on("DELETE "+object+"/fields/{field}", func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.DeleteField(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("field"))
	})
	on("PUT "+object+"/field-order", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[[]string](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.ReorderFields(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), in)
	})
	on("GET /api/apps/{app}/access", func(r *http.Request, a service.Actor) (any, error) {
		return svc.Access(r.Context(), a, r.PathValue("app"))
	})
	on("PUT "+object+"/access", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[[]service.AccessRule](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.SaveAccess(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), in)
	})
	saveView := func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct {
			Name   string
			Config service.ViewConfig
		}](r)
		if err != nil {
			return nil, err
		}
		return created(svc.SaveView(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("view"), in.Name, in.Config))
	}
	on("POST "+object+"/views", saveView)
	on("PUT "+object+"/views/{view}", saveView)
	on("DELETE "+object+"/views/{view}", func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.DeleteView(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("view"))
	})

	// レコード。?branch=ID を付けると、本番ではなくデータブランチを読み書きする
	const records = object + "/records"
	const record = records + "/{id}"
	on("GET "+records, func(r *http.Request, a service.Actor) (any, error) {
		q, err := recordQuery(r)
		if err != nil {
			return nil, err
		}
		return svc.ListRecords(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), q)
	})
	on("GET "+object+"/pivot", func(r *http.Request, a service.Actor) (any, error) {
		q, err := recordQuery(r)
		if err != nil {
			return nil, err
		}
		var p service.PivotConfig
		if json.Unmarshal([]byte(r.URL.Query().Get("pivot")), &p) != nil {
			return nil, badRequest("pivot の形式が正しくありません")
		}
		return svc.Pivot(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), q, p)
	})
	on("GET "+object+"/values/{field}", func(r *http.Request, a service.Actor) (any, error) {
		q, err := recordQuery(r)
		if err != nil {
			return nil, err
		}
		return svc.FieldValues(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("field"), r.URL.Query().Get("contains"), q)
	})
	on("GET /api/apps/{app}/search", func(r *http.Request, a service.Actor) (any, error) {
		return svc.SearchApp(r.Context(), a, r.PathValue("app"), r.URL.Query().Get("q"))
	})
	on("POST "+records, func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct{ Values map[string]any }](r)
		if err != nil {
			return nil, err
		}
		app, obj := r.PathValue("app"), r.PathValue("obj")
		if b := branchOf(r); b != "" {
			return created(svc.CreateBranchRecord(r.Context(), a, app, obj, b, in.Values))
		}
		return created(svc.CreateRecord(r.Context(), a, app, obj, in.Values))
	})
	on("GET "+record, func(r *http.Request, a service.Actor) (any, error) {
		return svc.GetBranchRecord(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), branchOf(r), r.PathValue("id"))
	})
	on("PATCH "+record, func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct {
			Version int64
			Values  map[string]any
		}](r)
		if err != nil {
			return nil, err
		}
		app, obj, id := r.PathValue("app"), r.PathValue("obj"), r.PathValue("id")
		b := branchOf(r)
		if b != "" {
			err = svc.UpdateBranchRecord(r.Context(), a, app, obj, b, id, in.Version, in.Values)
		} else {
			err = svc.UpdateRecord(r.Context(), a, app, obj, id, in.Version, in.Values)
		}
		if err != nil {
			return nil, err
		}
		return svc.GetBranchRecord(r.Context(), a, app, obj, b, id)
	})
	on("DELETE "+record, func(r *http.Request, a service.Actor) (any, error) {
		v, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		if err != nil {
			return nil, badRequest("version を指定してください")
		}
		app, obj, id := r.PathValue("app"), r.PathValue("obj"), r.PathValue("id")
		if b := branchOf(r); b != "" {
			return nil, svc.DeleteBranchRecord(r.Context(), a, app, obj, b, id, v)
		}
		return nil, svc.DeleteRecord(r.Context(), a, app, obj, id, v)
	})
	on("GET "+record+"/history", func(r *http.Request, a service.Actor) (any, error) {
		return svc.History(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("id"))
	})
	on("GET "+record+"/tasks", func(r *http.Request, a service.Actor) (any, error) {
		return svc.ListRecordTasks(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("id"))
	})

	// データブランチ
	const branches = object + "/branches"
	const branch = branches + "/{branch}"
	on("GET "+branches, func(r *http.Request, a service.Actor) (any, error) {
		return svc.ListBranches(r.Context(), a, r.PathValue("app"), r.PathValue("obj"))
	})
	on("POST "+branches, func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct{ Name string }](r)
		if err != nil {
			return nil, err
		}
		return created(svc.CreateBranch(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), in.Name))
	})
	on("PUT "+branch+"/status", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct {
			Status  string
			Version int64
		}](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.SetBranchStatus(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("branch"), in.Status, in.Version)
	})
	on("GET "+branch+"/diff", func(r *http.Request, a service.Actor) (any, error) {
		q, err := recordQuery(r)
		if err != nil {
			return nil, err
		}
		return svc.BranchDiff(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("branch"), q.Limit, q.Offset)
	})
	on("POST "+branch+"/bulk", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.BulkEdit](r)
		if err != nil {
			return nil, err
		}
		n, err := svc.BulkEditBranch(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("branch"), in)
		return map[string]int{"changed": n}, err
	})
	on("DELETE "+branch+"/changes/{id}", func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.RevertBranchRecord(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("branch"), r.PathValue("id"))
	})
	on("POST "+branch+"/resolve", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct {
			Seq     int64
			Records []service.Resolution
		}](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.ResolveBranch(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("branch"), in.Seq, in.Records)
	})
	on("POST "+branch+"/merge", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct{ Version int64 }](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.MergeBranch(r.Context(), a, r.PathValue("app"), r.PathValue("obj"), r.PathValue("branch"), in.Version)
	})

	// タスク・通知
	on("GET /api/tasks", func(r *http.Request, a service.Actor) (any, error) { return svc.ListMyTasks(r.Context(), a) })
	on("POST /api/tasks", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.Task](r)
		if err != nil {
			return nil, err
		}
		return created(svc.CreateTask(r.Context(), a, in))
	})
	on("PUT /api/tasks/{id}", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[service.Task](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.UpdateTask(r.Context(), a, r.PathValue("id"), in)
	})
	on("DELETE /api/tasks/{id}", func(r *http.Request, a service.Actor) (any, error) {
		return nil, svc.DeleteTask(r.Context(), a, r.PathValue("id"))
	})
	on("GET /api/notifications", func(r *http.Request, a service.Actor) (any, error) {
		items, unread, err := svc.ListNotifications(r.Context(), a)
		return map[string]any{"items": items, "unread": unread}, err
	})
	on("POST /api/notifications/read", func(r *http.Request, a service.Actor) (any, error) {
		in, err := body[struct{ ID string }](r)
		if err != nil {
			return nil, err
		}
		return nil, svc.MarkRead(r.Context(), a, in.ID)
	})

	open("/api/", func(http.ResponseWriter, *http.Request) (any, error) {
		return nil, &service.Error{Code: service.CodeNotFound, Message: "APIが見つかりません"}
	})
	mux.Handle("/", staticFiles(static))
	// 他サイトからの更新リクエスト(CSRF)を Sec-Fetch-Site / Origin で拒否する
	return securityHeaders(http.NewCrossOriginProtection().Handler(mux))
}

func (h *api) login(w http.ResponseWriter, r *http.Request) (any, error) {
	in, err := body[struct{ Email, Password string }](r)
	if err != nil {
		return nil, err
	}
	token, err := h.svc.Login(r.Context(), in.Email, in.Password)
	if err != nil {
		return nil, err
	}
	h.setCookie(w, token, int(service.SessionTTL.Seconds()))
	return nil, nil
}

func (h *api) logout(w http.ResponseWriter, r *http.Request) (any, error) {
	if c, err := r.Cookie(cookieName); err == nil {
		if err := h.svc.Logout(r.Context(), c.Value); err != nil {
			return nil, err
		}
	}
	h.setCookie(w, "", -1)
	return nil, nil
}

func (h *api) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: h.secureCookie, SameSite: http.SameSiteLaxMode})
}

func badRequest(msg string) error { return &service.Error{Code: service.CodeInvalid, Message: msg} }

func created(id string, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func body[T any](r *http.Request) (T, error) {
	var v T
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBodySize))
	d.UseNumber() // 大きな整数や小数を float64 にして壊さない
	if err := d.Decode(&v); err != nil {
		return v, badRequest("リクエストの形式が正しくありません")
	}
	return v, nil
}

func branchOf(r *http.Request) string { return r.URL.Query().Get("branch") }

func recordQuery(r *http.Request) (q service.RecordQuery, err error) {
	p := r.URL.Query()
	q.Search, q.BranchID = p.Get("q"), branchOf(r)
	for name, dst := range map[string]any{"filter": &q.Filters, "sort": &q.Sort, "limit": &q.Limit, "offset": &q.Offset} {
		if s := p.Get(name); s != "" {
			d := json.NewDecoder(strings.NewReader(s))
			d.UseNumber()
			if d.Decode(dst) != nil {
				return q, badRequest(name + " の形式が正しくありません")
			}
		}
	}
	return q, nil
}

var statusOf = map[string]int{
	service.CodeInvalid: http.StatusBadRequest, service.CodeUnauthorized: http.StatusUnauthorized,
	service.CodeForbidden: http.StatusForbidden, service.CodeNotFound: http.StatusNotFound,
	service.CodeConflict: http.StatusConflict, service.CodeRateLimited: http.StatusTooManyRequests,
	service.CodeUnavailable: http.StatusBadGateway,
}

// actor はログイン中の利用者を返す。
func (h *api) actor(r *http.Request) (service.Actor, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return service.Actor{}, &service.Error{Code: service.CodeUnauthorized, Message: "ログインしてください"}
	}
	return h.svc.Authenticate(r.Context(), c.Value)
}

func (h *api) wrap(fn handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				slog.Error("panic", "method", r.Method, "path", r.URL.Path, "panic", p, "stack", string(debug.Stack()))
				writeJSON(w, 500, service.Error{Code: "internal", Message: "サーバー内部でエラーが発生しました"})
			}
		}()
		v, err := fn(w, r)
		var e *service.Error
		switch {
		case err == nil && v == nil:
			w.WriteHeader(http.StatusNoContent)
		case err == nil:
			if p, ok := v.(picture); ok {
				p.write(w)
				return
			}
			writeJSON(w, http.StatusOK, v)
		case errors.As(err, &e):
			writeJSON(w, statusOf[e.Code], e)
		case r.Context().Err() != nil: // 利用者が切断した
		default:
			slog.Error("内部エラー", "method", r.Method, "path", r.URL.Path, "error", err)
			writeJSON(w, 500, service.Error{Code: "internal", Message: "サーバー内部でエラーが発生しました"})
		}
	}
}

// picture は JSON ではなく画像(JPEG)として返す応答。差し替えると URL が変わるので、長くキャッシュさせる。
type picture []byte

func (p picture) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Write(p)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func staticFiles(static fs.FS) http.Handler {
	files := http.FileServerFS(static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := fs.Stat(static, "index.html"); err != nil {
			http.Error(w, "フロントエンドがビルドされていません。make build を実行してください", http.StatusNotFound)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") { // ファイル名に内容のハッシュを含む
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
