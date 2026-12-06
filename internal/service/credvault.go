package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/scrypt"
)

// CredentialVault 是本机的加密暂存库（待授权账号）。
// 明文密码/2FA/链接只存在于内存与本文件，绝不通过接口回显，绝不写日志。
//
// 加密方案与 DSH 插件 lib/credential-vault.js 对齐：
//
//	AES-256-GCM，密钥由 scrypt(secret, 每文件随机 salt, 32B, N=16384, r=8, p=1) 派生，
//	文件权限 0600，写临时文件后原子改名。
const (
	vaultFormatVersion = 1
	vaultMaxBytes      = 4 << 20
	vaultStatePending  = "pending_auth"
	vaultStateFailed   = "auth_failed"
)

// VaultRecord 是暂存库中的一条记录。
type VaultRecord struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	Password     string `json:"password"`
	TOTP         string `json:"totp,omitempty"`
	MailURL      string `json:"mail_url,omitempty"`
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
	CreatedAt    string `json:"created_at"`
	State        string `json:"state"`
	LastError    string `json:"last_error,omitempty"`
}

type vaultDocument struct {
	Version    int    `json:"version"`
	Salt       string `json:"salt"`
	IV         string `json:"iv"`
	Tag        string `json:"tag"`
	Ciphertext string `json:"ciphertext"`
}

// CredentialVault 提供线程安全的暂存读写。
type CredentialVault struct {
	path   string
	secret string
	mu     sync.Mutex
}

// NewCredentialVault 创建暂存库；secret 为空时返回错误（避免用空密钥加密）。
func NewCredentialVault(path, secret string) (*CredentialVault, error) {
	if path == "" {
		return nil, errors.New("暂存库路径为空")
	}
	if len(secret) < 8 {
		return nil, errors.New("暂存库密钥过短")
	}
	return &CredentialVault{path: path, secret: secret}, nil
}

func (v *CredentialVault) deriveKey(salt []byte) ([]byte, error) {
	return scrypt.Key([]byte(v.secret), salt, 1<<14, 8, 1, 32)
}

func (v *CredentialVault) load() ([]VaultRecord, error) {
	data, err := os.ReadFile(v.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []VaultRecord{}, nil
		}
		return nil, err
	}
	if len(data) > vaultMaxBytes {
		return nil, errors.New("暂存文件体积异常")
	}
	var doc vaultDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("暂存文件无法解析: %w", err)
	}
	if doc.Version != vaultFormatVersion || doc.Salt == "" || doc.IV == "" || doc.Tag == "" || doc.Ciphertext == "" {
		return nil, errors.New("暂存文件结构无效")
	}
	salt, err := base64.StdEncoding.DecodeString(doc.Salt)
	if err != nil {
		return nil, errors.New("暂存文件 salt 无效")
	}
	iv, err := base64.StdEncoding.DecodeString(doc.IV)
	if err != nil {
		return nil, errors.New("暂存文件 iv 无效")
	}
	tag, err := base64.StdEncoding.DecodeString(doc.Tag)
	if err != nil {
		return nil, errors.New("暂存文件 tag 无效")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(doc.Ciphertext)
	if err != nil {
		return nil, errors.New("暂存文件密文无效")
	}
	key, err := v.deriveKey(salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plaintext, err := gcm.Open(nil, iv, append(ciphertext, tag...), nil)
	if err != nil {
		return nil, errors.New("暂存文件校验失败（可能已损坏或管理员密钥已变更）")
	}
	var records []VaultRecord
	if err := json.Unmarshal(plaintext, &records); err != nil {
		return nil, errors.New("暂存内容无法解析")
	}
	return records, nil
}

func (v *CredentialVault) save(records []VaultRecord) error {
	plaintext, err := json.Marshal(records)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return err
	}
	key, err := v.deriveKey(salt)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	sealed := gcm.Seal(nil, iv, plaintext, nil)
	tag := sealed[len(sealed)-gcm.Overhead():]
	ciphertext := sealed[:len(sealed)-gcm.Overhead()]
	doc := vaultDocument{
		Version:    vaultFormatVersion,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		IV:         base64.StdEncoding.EncodeToString(iv),
		Tag:        base64.StdEncoding.EncodeToString(tag),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}
	payload, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(v.path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", v.path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, v.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// All 返回全部记录（含明文，仅供内部登录流程使用）。
func (v *CredentialVault) All() ([]VaultRecord, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.load()
}

// Count 返回暂存条数。
func (v *CredentialVault) Count() (int, error) {
	records, err := v.All()
	if err != nil {
		return 0, err
	}
	return len(records), nil
}

// Get 按 ID 取一条记录。
func (v *CredentialVault) Get(id string) (VaultRecord, bool, error) {
	records, err := v.All()
	if err != nil {
		return VaultRecord{}, false, err
	}
	for _, record := range records {
		if record.ID == id {
			return record, true, nil
		}
	}
	return VaultRecord{}, false, nil
}

// Stage 批量暂存；按邮箱去重，超过上限返回错误。
func (v *CredentialVault) Stage(items []Credential, max int) (added int, skipped int, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.load()
	if err != nil {
		return 0, 0, err
	}
	existing := make(map[string]struct{}, len(records))
	for _, record := range records {
		existing[record.Email] = struct{}{}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for _, item := range items {
		if item.Duplicate {
			skipped++
			continue
		}
		if _, ok := existing[item.Email]; ok {
			skipped++
			continue
		}
		if max > 0 && len(records) >= max {
			return added, skipped, fmt.Errorf("暂存账号已达上限 %d", max)
		}
		records = append(records, VaultRecord{
			ID:           uuid.NewString(),
			Email:        item.Email,
			Password:     item.Password,
			TOTP:         item.TOTP,
			MailURL:      item.MailURL,
			AccessToken:  item.AccessToken,
			RefreshToken: item.RefreshToken,
			CreatedAt:    now,
			State:        vaultStatePending,
		})
		existing[item.Email] = struct{}{}
		added++
	}
	if added > 0 {
		if err := v.save(records); err != nil {
			return 0, 0, err
		}
	}
	return added, skipped, nil
}

// Upsert 在登录失败时把凭据写回暂存库（已存在则只更新状态）。
func (v *CredentialVault) Upsert(item Credential, state string, lastError string, max int) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.load()
	if err != nil {
		return "", err
	}
	for index := range records {
		if records[index].Email == item.Email {
			records[index].State = state
			records[index].LastError = truncateError(lastError)
			if item.AccessToken != "" {
				records[index].AccessToken = item.AccessToken
			}
			if item.RefreshToken != "" {
				records[index].RefreshToken = item.RefreshToken
			}
			if err := v.save(records); err != nil {
				return "", err
			}
			return records[index].ID, nil
		}
	}
	if max > 0 && len(records) >= max {
		return "", fmt.Errorf("暂存账号已达上限 %d", max)
	}
	record := VaultRecord{
		ID:           uuid.NewString(),
		Email:        item.Email,
		Password:     item.Password,
		TOTP:         item.TOTP,
		MailURL:      item.MailURL,
		AccessToken:  item.AccessToken,
		RefreshToken: item.RefreshToken,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		State:        state,
		LastError:    truncateError(lastError),
	}
	records = append(records, record)
	if err := v.save(records); err != nil {
		return "", err
	}
	return record.ID, nil
}

// SetState 更新某条记录的状态与错误信息。
func (v *CredentialVault) SetState(id, state, lastError string) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.load()
	if err != nil {
		return false, err
	}
	for index := range records {
		if records[index].ID == id {
			records[index].State = state
			records[index].LastError = truncateError(lastError)
			return true, v.save(records)
		}
	}
	return false, nil
}

// Delete 删除一条记录。
func (v *CredentialVault) Delete(id string) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.load()
	if err != nil {
		return false, err
	}
	kept := make([]VaultRecord, 0, len(records))
	removed := false
	for _, record := range records {
		if record.ID == id {
			removed = true
			continue
		}
		kept = append(kept, record)
	}
	if !removed {
		return false, nil
	}
	return true, v.save(kept)
}

// DeleteByEmail 按邮箱删除（登录成功后清理）。
func (v *CredentialVault) DeleteByEmail(email string) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.load()
	if err != nil {
		return false, err
	}
	kept := make([]VaultRecord, 0, len(records))
	removed := false
	for _, record := range records {
		if record.Email == email {
			removed = true
			continue
		}
		kept = append(kept, record)
	}
	if !removed {
		return false, nil
	}
	return true, v.save(kept)
}

func truncateError(message string) string {
	if len(message) > 200 {
		return message[:200]
	}
	return message
}
