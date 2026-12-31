package httpapi

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cool0707/leaf-base/internal/service"
)

func TestHTTPFlow(t *testing.T) {
	svc, err := service.Open(t.Context(), service.Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	srv := httptest.NewServer(New(svc, fstest.MapFS{"index.html": {Data: []byte("<html>")}}, false, Auth{}, nil))
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	call := func(method, path, body string, want int, hdr ...string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		for i := 0; i < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, res.StatusCode, b, want)
		}
		var v map[string]any
		json.Unmarshal(b, &v)
		return v
	}
	q := func(v any) string { b, _ := json.Marshal(v); return string(b) }

	if call("GET", "/api/status", "", 200)["needsSetup"] != true {
		t.Fatal("needsSetup")
	}
	call("GET", "/api/apps", "", 401)
	cred := map[string]string{"token": "wrong", "email": "a@example.com", "displayName": "A", "password": "correct horse"}
	call("POST", "/api/setup", q(cred), 403)
	cred["token"] = svc.SetupToken()
	call("POST", "/api/setup", q(cred), 204)
	call("POST", "/api/login", `{"email":"a@example.com","password":"no"}`, 401)
	call("POST", "/api/login", q(cred), 204)
	call("POST", "/api/apps", `{"name":"x"}`, 403, "Sec-Fetch-Site", "cross-site")
	call("POST", "/api/apps", `{`, 400)

	// プロフィール画像
	call("PUT", "/api/me/avatar-color", `{"color":"#1d63b8"}`, 204)
	call("PUT", "/api/me/avatar", "x", 400)
	call("PUT", "/api/me/avatar", strings.Repeat("x", maxAvatar+1), 400)
	var pic bytes.Buffer
	jpeg.Encode(&pic, image.NewGray(image.Rect(0, 0, 8, 8)), nil)
	call("PUT", "/api/me/avatar", pic.String(), 204)
	var users []service.UserRef
	list, err := client.Get(srv.URL + "/api/users")
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(list.Body).Decode(&users)
	list.Body.Close()
	avatar := "/api/avatars/" + users[0].ID + "/" + users[0].AvatarFile
	shown, err := client.Get(srv.URL + avatar)
	if err != nil {
		t.Fatal(err)
	}
	shown.Body.Close()
	if shown.StatusCode != 200 || shown.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("%v", shown)
	}
	if res, err := http.Get(srv.URL + avatar); err != nil || res.StatusCode != 401 { // ログインしていない人には見せない
		t.Fatalf("%v %v", res, err)
	}
	call("DELETE", "/api/me/avatar", "", 204)
	call("GET", avatar, "", 404)

	app := "/api/apps/" + call("POST", "/api/apps", `{"name":"販売"}`, 200)["id"].(string)
	obj := app + "/objects/" + call("POST", app+"/objects", `{"label":"商品"}`, 200)["id"].(string)
	price := call("POST", obj+"/fields", `{"label":"価格","type":"integer"}`, 200)["id"].(string)
	rec := obj + "/records/" + call("POST", obj+"/records", q(map[string]any{"values": map[string]any{price: 120}}), 200)["id"].(string)
	got := call("PATCH", rec, q(map[string]any{"version": 1, "values": map[string]any{price: 150}}), 200)
	r := got["records"].([]any)[0].(map[string]any)
	if r["version"] != 2.0 || r["values"].(map[string]any)[price] != 150.0 {
		t.Fatalf("%v", got)
	}
	call("PATCH", rec, q(map[string]any{"version": 1, "values": map[string]any{price: 1}}), 409)
	bad := call("PATCH", rec, q(map[string]any{"version": 2, "values": map[string]any{price: "x"}}), 400)
	if bad["fields"].(map[string]any)[price] == nil {
		t.Fatalf("%v", bad)
	}
	// 開発ブランチの中は「アプリID@ブランチID」で操作する
	dev := app + "/dev-branches/" + call("POST", app+"/dev-branches", `{"name":"改修","withData":true}`, 200)["id"].(string)
	inDev := strings.Replace(obj, "/objects/", "@"+dev[strings.LastIndex(dev, "/")+1:]+"/objects/", 1)
	if n := call("GET", inDev+"/records", "", 200)["total"]; n != 1.0 {
		t.Fatal(n)
	}
	memo := call("POST", inDev+"/fields", `{"label":"メモ","type":"text"}`, 200)["id"].(string)
	call("PATCH", rec, q(map[string]any{"version": 2, "values": map[string]any{memo: "x"}}), 400)
	diff := call("POST", dev+"/diff", `{"takes":{}}`, 200)
	if len(diff["changes"].([]any)) != 1 {
		t.Fatalf("%v", diff)
	}
	call("POST", dev+"/merge", `{"fingerprint":"x"}`, 409)
	call("POST", dev+"/merge", q(map[string]any{"fingerprint": diff["fingerprint"]}), 204)
	call("GET", inDev+"/records", "", 404)
	call("DELETE", dev, "", 409)
	call("GET", app+"/restore-points", "", 200)
	call("POST", app+"/restore", `{"name":"../core.db"}`, 404)

	flt := url.QueryEscape(q([]map[string]any{{"field": price, "op": "gt", "value": 100}}))
	if call("GET", obj+"/records?filter="+flt, "", 200)["total"] != 1.0 {
		t.Fatal("filter")
	}
	call("GET", obj+"/records?filter=x", "", 400)

	// 集計、値の一覧、アプリ全体の検索
	pivot := func(v any) string { return obj + "/pivot?pivot=" + url.QueryEscape(q(v)) }
	sum := map[string]any{"rows": []any{}, "columns": []any{}, "values": []any{map[string]any{"field": price, "fn": "sum"}}}
	res := call("GET", pivot(sum)+"&filter="+flt, "", 200)
	if cells := res["cells"].([]any); len(cells) != 1 || cells[0].(map[string]any)["v"].([]any)[0] != "150" || len(res["rows"].([]any)) != 1 {
		t.Fatalf("pivot: %v", res)
	}
	call("GET", pivot(map[string]any{"rows": []any{map[string]any{"field": "x"}}}), "", 404)
	call("GET", obj+"/pivot?pivot=x", "", 400)
	if vals := call("GET", obj+"/values/"+price+"?contains=15", "", 200)["values"].([]any); len(vals) != 1 || vals[0].(map[string]any)["count"] != 1.0 {
		t.Fatalf("values: %v", vals)
	}
	call("GET", obj+"/values/x", "", 404)
	call("GET", app+"/search?q=150", "", 200)
	call("GET", "/api/apps/x/search?q=150", "", 404)
	view := func(mode string) string {
		return q(map[string]any{"name": "V", "config": map[string]any{"mode": mode, "pinned": []string{price}, "widths": map[string]int{price: 90}, "columns": nil, "filters": nil, "sort": nil}})
	}
	call("POST", obj+"/views", view("wbs"), 200)
	call("POST", obj+"/views", view("x"), 400)
	call("DELETE", rec, "", 400)
	call("DELETE", rec+"?version=2", "", 204)
	call("GET", "/api/none", "", 404)
	call("GET", "/", "", 200)
	call("POST", "/api/logout", "", 204)
	call("GET", "/api/me", "", 401)
}
