// leaf-base はノーコードデータ管理ツールのサーバー。
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/cool0707/leaf-base/internal/extauth"
	"github.com/cool0707/leaf-base/internal/httpapi"
	"github.com/cool0707/leaf-base/internal/service"
	"github.com/cool0707/leaf-base/internal/store"
	"github.com/cool0707/leaf-base/web"
)

type config struct {
	addr, tlsCert, tlsKey string
	secureCookie          bool
	interactive           bool // ダブルクリックで起動された。ブラウザを開き、画面には案内だけを出す
	logFile               string
	backupEvery           time.Duration
	auth                  httpapi.Auth
	service.Options
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func parseConfig(args []string) (c config, err error) {
	f := flag.NewFlagSet("leaf-base", flag.ContinueOnError)
	keep, err1 := strconv.Atoi(env("LEAF_BACKUP_KEEP", "7"))
	every, err2 := time.ParseDuration(env("LEAF_BACKUP_INTERVAL", "24h"))
	secure, err3 := strconv.ParseBool(env("LEAF_SECURE_COOKIE", "false"))
	if err := errors.Join(err1, err2, err3); err != nil {
		return c, fmt.Errorf("環境変数の値が正しくありません: %w", err)
	}
	f.StringVar(&c.DataDir, "data", env("LEAF_DATA", ""), "データディレクトリ。既定は data (LEAF_DATA)")
	f.StringVar(&c.addr, "addr", env("LEAF_ADDR", ""), "待受アドレス。省略時は画面で保存した設定、なければ :8080 (LEAF_ADDR)")
	f.StringVar(&c.tlsCert, "tls-cert", env("LEAF_TLS_CERT", ""), "サーバー証明書のPEMファイル (LEAF_TLS_CERT)")
	f.StringVar(&c.tlsKey, "tls-key", env("LEAF_TLS_KEY", ""), "秘密鍵のPEMファイル (LEAF_TLS_KEY)")
	f.BoolVar(&c.secureCookie, "secure-cookie", secure, "リバースプロキシでHTTPSを終端する場合に指定 (LEAF_SECURE_COOKIE)")
	authFile := f.String("auth-config", env("LEAF_AUTH_CONFIG", ""), "社内の認証基盤(OIDC・Active Directory)でログインするための設定ファイル (LEAF_AUTH_CONFIG)")
	f.StringVar(&c.logFile, "log-file", env("LEAF_LOG_FILE", ""), "ログファイル。省略時は標準エラー出力 (LEAF_LOG_FILE)")
	f.DurationVar(&c.backupEvery, "backup-interval", every, "定期バックアップの間隔。0 で無効 (LEAF_BACKUP_INTERVAL)")
	f.IntVar(&c.BackupKeep, "backup-keep", keep, "バックアップの保持世代数 (LEAF_BACKUP_KEEP)")
	f.StringVar(&c.BackupCopyTo, "backup-copy-to", env("LEAF_BACKUP_COPY_TO", ""), "バックアップの複製先ディレクトリ (LEAF_BACKUP_COPY_TO)")
	f.BoolVar(&c.interactive, "open", len(args) == 0 && doubleClicked(), "ブラウザで開く。Windowsでは、ダブルクリックしたときの動作")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if f.NArg() > 0 {
		return c, fmt.Errorf("不明な引数です: %s", f.Arg(0))
	}
	if (c.tlsCert == "") != (c.tlsKey == "") {
		return c, errors.New("-tls-cert と -tls-key は両方指定してください")
	}
	if c.BackupKeep < 1 {
		return c, errors.New("-backup-keep は1以上にしてください")
	}
	if c.backupEvery < 0 {
		return c, errors.New("-backup-interval は0以上にしてください")
	}
	if *authFile != "" {
		if err := c.loadAuth(*authFile); err != nil {
			return c, err
		}
	}
	if c.DataDir == "" {
		if c.DataDir, err = defaultData(c.interactive); err != nil {
			return c, err
		}
	}
	if c.DataDir, err = filepath.Abs(c.DataDir); err != nil {
		return c, err
	}
	if c.interactive {
		if err := checkPlace(c.DataDir); err != nil {
			return c, err
		}
		if c.logFile == "" { // 案内の画面をログで流さない
			c.logFile = filepath.Join(c.DataDir, "logs", "leaf-base.log")
		}
	}
	return c, nil
}

// defaultData は、ダブルクリックなら実行ファイルの隣、それ以外は作業フォルダーの data を返す。
func defaultData(interactive bool) (string, error) {
	const name = "data"
	if _, err := os.Stat(filepath.Join(name, "core.db")); err == nil || !interactive {
		return name, nil
	}
	exe, err := os.Executable()
	return filepath.Join(filepath.Dir(exe), name), err
}

func (c *config) loadAuth(path string) error {
	a, err := extauth.Load(path)
	if err != nil {
		return err
	}
	c.NewUserRoles = a.NewUserRoles
	if a.OIDC != nil {
		if c.auth.OIDC, err = extauth.NewOIDC(*a.OIDC, a.PublicURL); err != nil {
			return err
		}
		c.auth.OIDCLabel, c.auth.PublicURL = a.OIDC.Label, a.PublicURL
	}
	if a.AD != nil {
		if c.tlsCert == "" && !c.secureCookie { // 社内共通のパスワードを、平文でネットワークに流さない
			return errors.New("ad を使うには、HTTPSでの提供が必要です。-tls-cert と -tls-key か、リバースプロキシでHTTPSにする場合は -secure-cookie を指定してください")
		}
		ad, err := extauth.NewAD(*a.AD)
		if err != nil {
			return err
		}
		c.Directory = &service.DirectoryOptions{Directory: ad, MaxFailures: a.AD.MaxFailures,
			FailureWindow: time.Duration(a.AD.FailureWindowMinutes) * time.Minute}
		c.auth.ADLabel = a.AD.Label
	}
	return nil
}

func main() {
	c, err := parseConfig(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	logging := false
	if err == nil && c.logFile != "" {
		var lf io.WriteCloser
		if lf, err = openLog(c.logFile); err == nil {
			defer lf.Close()
			logging = true
			slog.SetDefault(slog.New(slog.NewTextHandler(lf, nil)))
		}
	}
	if err == nil {
		err = runPlatform(func(ctx context.Context, ready func()) error { return run(ctx, c, ready) })
	}
	if err != nil {
		if logging { // コンソールに同じことを2回出さない
			slog.Error("終了します", "error", err)
		}
		fmt.Fprintln(os.Stderr, "leaf-base:", err)
		if doubleClicked() { // そのまま終わるとウィンドウが閉じ、理由を読めない
			fmt.Fprint(os.Stderr, "\nEnterキーを押すと閉じます")
			bufio.NewReader(os.Stdin).ReadString('\n')
		}
		os.Exit(1)
	}
}

// runConsole は Ctrl+C または SIGTERM まで実行する。
func runConsole(serve func(context.Context, func()) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, func() {})
}

func run(ctx context.Context, c config, ready func()) error {
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return err
	}
	lock, err := store.LockDir(c.DataDir)
	if c.interactive && errors.Is(err, store.ErrInUse) && openRunning(c.DataDir) == nil {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Release()
	svc, err := service.Open(ctx, c.Options)
	if err != nil {
		return err
	}
	defer svc.Close()

	ep, err := openEndpoint(ctx, &c, svc)
	if err != nil {
		return err
	}
	useTLS := c.tlsCert != ""
	handler := httpapi.New(svc, web.Dist(), useTLS || c.secureCookie, c.auth, ep)
	ep.newServer = func() *http.Server {
		return &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       60 * time.Second,
			IdleTimeout:       120 * time.Second,
			ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
		}
	}
	slog.Info("起動しました", "addr", ep.ln.Addr().String(), "https", useTLS, "data", c.DataDir)
	if t := svc.SetupToken(); t != "" {
		slog.Info("初期管理者が未作成です。ブラウザで開き、次のセットアップトークンを入力してください", "token", t)
	}

	bg, stop := context.WithCancel(ctx)
	defer stop()
	var wg sync.WaitGroup
	wg.Go(func() { svc.RunOutbox(bg) })
	if c.backupEvery > 0 {
		wg.Go(func() { svc.RunBackups(bg, c.backupEvery) })
	}
	announce := func(token string) {
		u := ep.localURL(token)
		if err := os.WriteFile(addressFile(c.DataDir), []byte(u), 0o600); err != nil {
			slog.Warn("アドレスを記録できません", "error", err)
		}
		if c.interactive {
			fmt.Printf("\n  このパソコンから    %s\n", u)
			for _, u := range ep.lanURLs() {
				fmt.Printf("  ほかのパソコンから  %s\n", u)
			}
		}
	}
	if c.interactive {
		fmt.Println("leaf-base を起動しました。ブラウザが開かないときは、次のアドレスを開いてください。")
		if ep.movedFrom != 0 {
			fmt.Printf("\n  ポート%dはほかのソフトが使っているため、今回は%dで起動しました。\n", ep.movedFrom, ep.Port)
		}
	}
	first := ep.localURL(svc.SetupToken())
	announce(svc.SetupToken())
	defer os.Remove(addressFile(c.DataDir))
	ep.moved = func() { announce("") }
	ep.serve()
	ready()
	if c.interactive {
		fmt.Printf("\n  データの保存先      %s\n\nこのウィンドウを閉じると leaf-base が止まります。使っている間は開いたままにしてください。\n", c.DataDir)
		if err := openBrowser(first); err != nil {
			slog.Warn("ブラウザを開けません", "error", err)
		}
	}

	select {
	case err = <-ep.failed:
	case <-ctx.Done():
		slog.Info("停止します")
		// 処理中のリクエストを終えてから閉じる
		sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err = ep.shutdown(sctx)
		cancel()
	}
	stop()
	wg.Wait()
	return err
}
