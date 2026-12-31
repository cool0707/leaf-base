package service

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func jpegOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAvatar(t *testing.T) {
	e := setupApp(t)
	self := func(s *Service) UserRef {
		users, err := s.ListUserRefs(e.ctx)
		e.ok(err)
		for _, u := range users {
			if u.ID == e.admin.ID {
				return u
			}
		}
		t.Fatal("本人がいない")
		return UserRef{}
	}
	files := func() int {
		entries, _ := os.ReadDir(filepath.Join(e.opts.DataDir, uploadsDir, "avatars", e.admin.ID))
		return len(entries)
	}

	e.ok(e.SetAvatarColor(e.ctx, e.admin, "#1D63B8"))
	e.code(e.SetAvatarColor(e.ctx, e.admin, "red"), CodeInvalid)
	if got := self(e.Service).AvatarColor; got != "#1d63b8" {
		t.Fatalf("色 = %q", got)
	}

	e.code(e.SetAvatar(e.ctx, e.admin, []byte("<svg/>")), CodeInvalid)
	e.code(e.SetAvatar(e.ctx, e.admin, jpegOf(t, maxAvatarSide+1, 1)), CodeInvalid)
	full := jpegOf(t, 64, 64)
	e.code(e.SetAvatar(e.ctx, e.admin, full[:len(full)/2]), CodeInvalid)
	if files() != 0 {
		t.Fatal("拒否した画像が残っている")
	}

	e.ok(e.SetAvatar(e.ctx, e.admin, append(full, "<script>"...)))
	first := self(e.Service).AvatarFile
	data, err := e.Avatar(e.ctx, e.admin.ID, first)
	e.ok(err)
	if bytes.Contains(data, []byte("<script>")) {
		t.Fatal("画像以外のデータが残っている")
	}
	e.ok(e.SetAvatar(e.ctx, e.admin, full))
	second := self(e.Service).AvatarFile
	if first == second || files() != 1 {
		t.Fatalf("前の画像が残っている: %q %q %d", first, second, files())
	}
	for _, bad := range []string{first, "", "../../../core.db"} {
		_, err := e.Avatar(e.ctx, e.admin.ID, bad)
		e.code(err, CodeNotFound)
	}

	name, err := e.CreateBackup(e.ctx, e.admin)
	e.ok(err)
	e.ok(e.DeleteAvatar(e.ctx, e.admin))
	if self(e.Service).AvatarFile != "" || files() != 0 {
		t.Fatal("画像が消えていない")
	}
	restored, err := Open(e.ctx, Options{DataDir: filepath.Join(e.backupDir(), name)})
	e.ok(err)
	defer restored.Close()
	_, err = restored.Avatar(e.ctx, e.admin.ID, self(restored).AvatarFile)
	e.ok(err)
}
