// leaf-base はノーコードデータ管理ツールのサーバー。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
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
	f.StringVar(&c.DataDir, "data", env("LEAF_DATA", "data"), "データディレクトリ (LEAF_DATA)")
	f.StringVar(&c.addr, "addr", env("LEAF_ADDR", ":8080"), "待受アドレス (LEAF_ADDR)")
	f.StringVar(&c.tlsCert, "tls-cert", env("LEAF_TLS_CERT", ""), "サーバー証明書のPEMファイル (LEAF_TLS_CERT)")
	f.StringVar(&c.tlsKey, "tls-key", env("LEAF_TLS_KEY", ""), "秘密鍵のPEMファイル (LEAF_TLS_KEY)")
	f.BoolVar(&c.secureCookie, "secure-cookie", secure, "リバースプロキシでHTTPSを終端する場合に指定 (LEAF_SECURE_COOKIE)")
	authFile := f.String("auth-config", env("LEAF_AUTH_CONFIG", ""), "社内の認証基盤(OIDC・Active Directory)でログインするための設定ファイル (LEAF_AUTH_CONFIG)")
	f.StringVar(&c.logFile, "log-file", env("LEAF_LOG_FILE", ""), "ログファイル。省略時は標準エラー出力 (LEAF_LOG_FILE)")
	f.DurationVar(&c.backupEvery, "backup-interval", every, "定期バックアップの間隔。0 で無効 (LEAF_BACKUP_INTERVAL)")
	f.IntVar(&c.BackupKeep, "backup-keep", keep, "バックアップの保持世代数 (LEAF_BACKUP_KEEP)")
	f.StringVar(&c.BackupCopyTo, "backup-copy-to", env("LEAF_BACKUP_COPY_TO", ""), "バックアップの複製先ディレクトリ (LEAF_BACKUP_COPY_TO)")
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
	c.DataDir, err = filepath.Abs(c.DataDir)
	return c, err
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
	if err == nil && c.logFile != "" {
		var lf io.WriteCloser
		if lf, err = openLog(c.logFile); err == nil {
			defer lf.Close()
			slog.SetDefault(slog.New(slog.NewTextHandler(lf, nil)))
		}
	}
	if err == nil {
		err = runPlatform(func(ctx context.Context, ready func()) error { return run(ctx, c, ready) })
	}
	if err != nil {
		slog.Error("終了します", "error", err)
		fmt.Fprintln(os.Stderr, "leaf-base:", err)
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
	if err != nil {
		return err
	}
	defer lock.Release()
	svc, err := service.Open(ctx, c.Options)
	if err != nil {
		return err
	}
	defer svc.Close()

	useTLS := c.tlsCert != ""
	srv := &http.Server{
		Handler:           httpapi.New(svc, web.Dist(), useTLS || c.secureCookie, c.auth),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
	}
	ln, err := net.Listen("tcp", c.addr)
	if err != nil {
		return err
	}
	slog.Info("起動しました", "addr", ln.Addr().String(), "https", useTLS, "data", c.DataDir)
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
	served := make(chan error, 1)
	go func() {
		if useTLS {
			served <- srv.ServeTLS(ln, c.tlsCert, c.tlsKey)
		} else {
			served <- srv.Serve(ln)
		}
	}()
	ready()

	select {
	case err = <-served:
	case <-ctx.Done():
		slog.Info("停止します")
		// 処理中のリクエストを終えてから閉じる
		sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err = srv.Shutdown(sctx)
		cancel()
	}
	stop()
	wg.Wait()
	return err
}
