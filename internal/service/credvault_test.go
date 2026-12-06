package service

import (
	"os"
	"path/filepath"
	"testing"
)

func newTestVault(t *testing.T) *CredentialVault {
	t.Helper()
	dir := t.TempDir()
	vault, err := NewCredentialVault(filepath.Join(dir, "pending-credentials.enc.json"), "test-admin-key-material")
	if err != nil {
		t.Fatalf("new vault: %v", err)
	}
	return vault
}

func TestVaultStageAndReload(t *testing.T) {
	vault := newTestVault(t)
	items := []Credential{
		{Email: "a@example.com", Password: "pw-a", TOTP: "GEZDGNBVGY3TQOJQ"},
		{Email: "b@example.com", Password: "pw-b", TOTP: "GEZDGNBVGY3TQOJQ", MailURL: "https://mail.example.com/b"},
	}
	added, skipped, err := vault.Stage(items, 10)
	if err != nil || added != 2 || skipped != 0 {
		t.Fatalf("stage: added=%d skipped=%d err=%v", added, skipped, err)
	}
	// 重复邮箱不应重复暂存
	added, skipped, err = vault.Stage(items, 10)
	if err != nil || added != 0 || skipped != 2 {
		t.Fatalf("restage: added=%d skipped=%d err=%v", added, skipped, err)
	}
	records, err := vault.All()
	if err != nil || len(records) != 2 {
		t.Fatalf("all: %d err=%v", len(records), err)
	}
	// 重新打开同一文件应能解密
	reopened, err := NewCredentialVault(vault.path, "test-admin-key-material")
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if count, err := reopened.Count(); err != nil || count != 2 {
		t.Fatalf("reopen count=%d err=%v", count, err)
	}
}

func TestVaultWrongSecretFails(t *testing.T) {
	vault := newTestVault(t)
	if _, _, err := vault.Stage([]Credential{{Email: "a@example.com", Password: "pw", TOTP: "GEZDGNBVGY3TQOJQ"}}, 10); err != nil {
		t.Fatalf("stage: %v", err)
	}
	other, err := NewCredentialVault(vault.path, "different-secret-material")
	if err != nil {
		t.Fatalf("new vault: %v", err)
	}
	if _, err := other.All(); err == nil {
		t.Fatalf("wrong secret should fail to decrypt")
	}
}

func TestVaultCiphertextIsNotPlaintext(t *testing.T) {
	vault := newTestVault(t)
	if _, _, err := vault.Stage([]Credential{{Email: "a@example.com", Password: "SUPER-SECRET-PASSWORD", TOTP: "GEZDGNBVGY3TQOJQ"}}, 10); err != nil {
		t.Fatalf("stage: %v", err)
	}
	raw, err := os.ReadFile(vault.path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if contains := os.ReadFile; contains == nil {
		t.Fatal("unreachable")
	}
	if len(raw) == 0 {
		t.Fatal("empty vault file")
	}
	for _, marker := range [][]byte{[]byte("SUPER-SECRET-PASSWORD"), []byte("a@example.com")} {
		if index := indexOf(raw, marker); index >= 0 {
			t.Fatalf("vault file leaks plaintext %q", string(marker))
		}
	}
	mode := fileMode(t, vault.path)
	if mode.Perm() != 0o600 {
		t.Fatalf("vault mode = %v, want 0600", mode.Perm())
	}
}

func TestVaultStateAndDelete(t *testing.T) {
	vault := newTestVault(t)
	if _, _, err := vault.Stage([]Credential{{Email: "a@example.com", Password: "pw", TOTP: "GEZDGNBVGY3TQOJQ"}}, 10); err != nil {
		t.Fatalf("stage: %v", err)
	}
	records, _ := vault.All()
	id := records[0].ID
	if ok, err := vault.SetState(id, vaultStateFailed, "invalid_password"); err != nil || !ok {
		t.Fatalf("set state: ok=%v err=%v", ok, err)
	}
	record, found, err := vault.Get(id)
	if err != nil || !found || record.State != vaultStateFailed || record.LastError != "invalid_password" {
		t.Fatalf("get after state: %+v found=%v err=%v", record, found, err)
	}
	if ok, err := vault.Delete(id); err != nil || !ok {
		t.Fatalf("delete: ok=%v err=%v", ok, err)
	}
	if count, _ := vault.Count(); count != 0 {
		t.Fatalf("count after delete = %d", count)
	}
}

func TestVaultMaxLimit(t *testing.T) {
	vault := newTestVault(t)
	items := []Credential{
		{Email: "a@example.com", Password: "pw", TOTP: "GEZDGNBVGY3TQOJQ"},
		{Email: "b@example.com", Password: "pw", TOTP: "GEZDGNBVGY3TQOJQ"},
	}
	if _, _, err := vault.Stage(items, 1); err == nil {
		t.Fatalf("stage beyond max should fail")
	}
}

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	return info.Mode()
}

func indexOf(haystack, needle []byte) int {
	if len(needle) == 0 {
		return 0
	}
	for index := 0; index+len(needle) <= len(haystack); index++ {
		match := true
		for offset := range needle {
			if haystack[index+offset] != needle[offset] {
				match = false
				break
			}
		}
		if match {
			return index
		}
	}
	return -1
}
