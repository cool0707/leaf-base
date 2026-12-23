package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/cool0707/leaf-base/internal/httpapi"
	"github.com/cool0707/leaf-base/internal/service"
)

const defaultPort = 8080

// endpoint はHTTPの待受。画面からの設定変更に応じて、動かしたまま切り替える。
type endpoint struct {
	c         *config
	newServer func() *http.Server
	movedFrom int // 使われていたため避けたポート。なければ 0
	failed    chan error
	moved     func() // 待受を切り替えたあとに呼ぶ

	mu  sync.Mutex
	srv *http.Server
	ln  net.Listener
	service.ServerSettings
}

// openEndpoint は 引数の指定 → 画面で保存した設定 → 既定値 の順で待受アドレスを決めて開く。
// 引数で指定した場合を除き、ポートが使われていれば別の番号にする。
// ダブルクリックでの最初の起動では、設定が終わるまで他のパソコンから開けないようにする。
func openEndpoint(ctx context.Context, c *config, svc *service.Service) (*endpoint, error) {
	e := &endpoint{c: c, failed: make(chan error, 1), moved: func() {}}
	if c.addr != "" {
		return e, e.listen(c.addr)
	}
	st, saved, err := svc.ServerSettings(ctx)
	if err != nil {
		return nil, err
	}
	if c.interactive && svc.SetupToken() != "" {
		if err := e.listenFree(service.ServerSettings{Port: defaultPort}); err != nil {
			return nil, err
		}
		return e, svc.InitServerSettings(ctx, e.ServerSettings)
	}
	if !saved {
		st = service.ServerSettings{Port: defaultPort, LAN: true}
	}
	if err := e.listenFree(st); err != nil {
		return nil, err
	}
	if e.Port != st.Port { // 保存はしない。空けば、次の起動で元の番号に戻る
		e.movedFrom = st.Port
		slog.Warn("ポートが使われているため、別の番号で起動します", "port", st.Port, "using", e.Port)
	}
	return e, nil
}

func address(st service.ServerSettings) string {
	host := "127.0.0.1"
	if st.LAN {
		host = ""
	}
	return net.JoinHostPort(host, strconv.Itoa(st.Port))
}

func (e *endpoint) listen(addr string) (err error) {
	if e.ln, err = net.Listen("tcp", addr); err != nil {
		return fmt.Errorf("%s で待ち受けできません。ほかのソフトが同じポートを使っている場合は、leaf-base -addr :8081 のように別のポートを指定してください: %w", addr, err)
	}
	return nil
}

// listenFree は st のポートで待ち受ける。ほかのソフトが使っていれば、次の番号から空きを探す。
func (e *endpoint) listenFree(st service.ServerSettings) (err error) {
	e.ServerSettings = st
	for p := st.Port; p < st.Port+20 && p <= 65535; p++ {
		if inUse(p) {
			continue
		}
		e.Port = p
		if e.ln, err = net.Listen("tcp", address(e.ServerSettings)); err == nil {
			return nil
		}
		if runtime.GOOS != "windows" && errors.Is(err, fs.ErrPermission) { // 権限の問題は、番号をずらしても直らない
			return e.listen(address(st))
		}
	}
	e.Port = 0 // OSに任せる
	if err := e.listen(address(e.ServerSettings)); err != nil {
		return err
	}
	e.Port = e.ln.Addr().(*net.TCPAddr).Port
	return nil
}

// inUse は、ほかのソフトがそのポートで応答するかを、このパソコンの全アドレスについて調べる。
// Windows では、ほかのソフトが待ち受けていても、アドレスの指定が違えば同じポートを開けてしまうため、開くだけでは分からない。
func inUse(port int) bool {
	hosts := []string{"127.0.0.1", "::1"}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				hosts = append(hosts, n.IP.String())
			}
		}
	}
	found := make(chan bool, len(hosts))
	for _, h := range hosts {
		go func() {
			c, err := net.DialTimeout("tcp", net.JoinHostPort(h, strconv.Itoa(port)), 300*time.Millisecond)
			if err == nil {
				c.Close()
			}
			found <- err == nil
		}()
	}
	for range hosts {
		if <-found {
			return true
		}
	}
	return false
}

// serve は今の待受で受け付けを始める。切り替えで閉じたときは、エラーとして扱わない。
func (e *endpoint) serve() {
	srv, ln := e.newServer(), e.ln
	e.srv = srv
	go func() {
		var err error
		if e.c.tlsCert != "" {
			err = srv.ServeTLS(ln, e.c.tlsCert, e.c.tlsKey)
		} else {
			err = srv.Serve(ln)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.ln == ln {
			e.failed <- err
		}
	}()
}

// shutdown は処理中のリクエストを終えてから閉じる。
func (e *endpoint) shutdown(ctx context.Context) error {
	e.mu.Lock()
	srv := e.srv
	e.mu.Unlock()
	return srv.Shutdown(ctx)
}

// Change は待受を切り替える。失敗したら元の設定のまま続ける。
// 以前の接続は、処理中のリクエストを終えたら閉じる。残すと、公開をやめても開いたままの画面から使い続けられるため。
func (e *endpoint) Change(st service.ServerSettings) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if st == e.ServerSettings {
		return nil
	}
	unusable := &service.Error{Code: service.CodeInvalid, Message: fmt.Sprintf("ポート%dは使えません。ほかのソフトが使っている可能性があります。別の番号にしてください", st.Port)}
	old, oldSrv := e.ln, e.srv
	retire := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		oldSrv.Shutdown(ctx)
	}
	if st.Port == e.Port {
		old.Close() // 同じポートは、閉じてからでないと開けない
	} else if inUse(st.Port) {
		return unusable
	}
	ln, err := net.Listen("tcp", address(st))
	if err != nil {
		slog.Warn("待受を切り替えられません", "addr", address(st), "error", err)
		if st.Port == e.Port {
			if ln, err = net.Listen("tcp", address(e.ServerSettings)); err != nil {
				return err // old を閉じたままなので、serve が failed に知らせて終了する
			}
			e.ln = ln
			e.serve()
			go retire()
		}
		return unusable
	}
	e.ln, e.ServerSettings = ln, st
	e.serve()
	old.Close()
	go retire()
	slog.Info("待受を切り替えました", "addr", ln.Addr().String())
	e.moved()
	return nil
}

func (e *endpoint) scheme() string {
	if e.c.tlsCert != "" {
		return "https"
	}
	return "http"
}

// Info は画面に出す接続の情報を返す。
func (e *endpoint) Info() httpapi.ServerInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return httpapi.ServerInfo{ServerSettings: e.ServerSettings, Fixed: e.c.addr != "" || e.c.secureCookie, Console: e.c.interactive, URLs: e.lanURLs()}
}

// lanURLs は、ほかのパソコンから開くアドレス。
func (e *endpoint) lanURLs() []string {
	urls := []string{}
	if !e.LAN {
		return urls
	}
	add := func(host string) {
		urls = append(urls, e.scheme()+"://"+net.JoinHostPort(host, strconv.Itoa(e.Port)))
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		add(h)
	}
	// 通信はしない。社内ネットワークにつながっているアドレスを、OSの経路選択から知るため
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		add(c.LocalAddr().(*net.UDPAddr).IP.String())
		c.Close()
	} else if addrs, err := net.InterfaceAddrs(); err == nil { // 外への経路がない社内網
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				add(n.IP.String())
			}
		}
	}
	return urls
}

// localURL は、このパソコンのブラウザで開くアドレス。
func (e *endpoint) localURL(token string) string {
	base := e.c.auth.PublicURL
	if base == "" {
		host, port := "localhost", ""
		if a, err := netip.ParseAddrPort(e.ln.Addr().String()); err == nil {
			port = strconv.Itoa(int(a.Port()))
			if ip := a.Addr().Unmap(); !ip.IsLoopback() && !ip.IsUnspecified() {
				host = ip.String()
			}
		}
		base = e.scheme() + "://" + net.JoinHostPort(host, port)
	}
	if token != "" { // # より後ろはサーバーに送られず、ログにも残らない
		return base + "/#/setup/" + url.PathEscape(token)
	}
	return base + "/"
}

// addressFile には、動いている leaf-base を開くアドレスを書く。二重に起動されたときに使う。
func addressFile(dir string) string { return filepath.Join(dir, "address") }

// openRunning は、既に動いている leaf-base をブラウザで開く。
func openRunning(dir string) error {
	b, err := os.ReadFile(addressFile(dir))
	if err != nil {
		return err
	}
	u, err := url.Parse(string(b))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("アドレスが正しくありません")
	}
	fmt.Println("leaf-base は既に動いています。ブラウザで開きます。")
	return openBrowser(string(b))
}
