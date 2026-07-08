package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func roundtrip(t *testing.T, s Store) {
	t.Helper()
	if err := s.Set("profile/legal/refresh_token", "rt-abcdef"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("profile/legal/refresh_token")
	if err != nil || got != "rt-abcdef" {
		t.Fatalf("got %q err %v", got, err)
	}
	if err := s.Delete("profile/legal/refresh_token"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("profile/legal/refresh_token"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestPlainStoreRoundtripAndPerm(t *testing.T) {
	dir := t.TempDir()
	s, err := Open("plain", Options{Dir: dir, AllowPlain: true})
	if err != nil {
		t.Fatal(err)
	}
	roundtrip(t, s)
	s.Set("k", "v-123456")
	fi, err := os.Stat(filepath.Join(dir, "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("perm %v", fi.Mode().Perm())
	}
}

func TestPlainRequiresOptIn(t *testing.T) {
	_, err := Open("plain", Options{Dir: t.TempDir(), AllowPlain: false})
	if err == nil || !strings.Contains(err.Error(), "--insecure-store") {
		t.Fatalf("want opt-in error, got %v", err)
	}
}

func TestEncFileRoundtripAndCiphertext(t *testing.T) {
	dir := t.TempDir()
	s, err := Open("encfile", Options{Dir: dir, Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}
	roundtrip(t, s)
	s.Set("k", "plaintext-marker-xyz")
	raw, _ := os.ReadFile(filepath.Join(dir, "secrets.enc"))
	if strings.Contains(string(raw), "plaintext-marker-xyz") {
		t.Fatal("secret stored unencrypted")
	}
	// 재오픈해도 읽혀야 함
	s2, err := Open("encfile", Options{Dir: dir, Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s2.Get("k"); got != "plaintext-marker-xyz" {
		t.Fatalf("reopen got %q", got)
	}
	// 틀린 패스프레이즈는 실패
	if _, err := Open("encfile", Options{Dir: dir, Passphrase: "wrong"}); err == nil {
		t.Fatal("wrong passphrase must fail")
	}
}

func TestEncFileRequiresPassphrase(t *testing.T) {
	if _, err := Open("encfile", Options{Dir: t.TempDir()}); err == nil {
		t.Fatal("missing passphrase must fail")
	}
}

func TestSaveLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	s, err := Open("plain", Options{Dir: dir, AllowPlain: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set("k", "v-123456"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "secrets.json.tmp")); !os.IsNotExist(err) {
		t.Fatal("temp file left behind")
	}
	fi, err := os.Stat(filepath.Join(dir, "secrets.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("perm %v err %v", fi.Mode(), err)
	}
}
