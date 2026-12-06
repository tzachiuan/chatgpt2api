# 邮箱批量导入（OAuth + TOTP）

号池管理 → 导入 → **邮箱批量授权**。按行批量导入「邮箱 / 密码----2FA密钥」，服务端完成 OAuth + TOTP 登录并换取 Token 入池；无需逐个浏览器授权。

## 支持的三种行格式

```
# 格式 1：标准三字段
邮箱----密码----2FA密钥

# 格式 2：第四字段为网页邮箱/接码链接（只记录，不抓取验证码）
邮箱----密码----2FA密钥----https://mail.example.com/inbox/abc

# 格式 3：第四字段为已生成的 access_token（有效则直接复用，过期/无效自动改用密码登录）
邮箱----密码----2FA密钥----eyJhbGciOi...
```

- 分隔符：`----` 优先，兼容 `---` 与连续三个以上连字符；
- 兼容第五段：`refresh_token` 或第二个链接；
- 单次最多 1000 行 / 1MB；接口单请求默认最多 100 行。

![导入菜单](images/email-import/01-import-menu.png)

## 处理流程

1. 逐行解析并校验（邮箱格式、密码/2FA 长度、第四段类型）；
2. 批内按邮箱去重；
3. 第四段是 access_token：解析 JWT `exp`，未过期先直接入池，被上游拒绝则回退登录；
4. 否则走登录：PKCE → Sentinel PoW → `password/verify` →（需要时）`mfa/verify` → `oauth/token`；
5. 入池复用 `AccountService.Add()`，与其它导入方式同一套去重/合并/额度刷新逻辑；
6. 成功后删除暂存凭据；失败则写入加密暂存库，可在「待授权」中重试。

![批量授权面板](images/email-import/02-email-import.png)

## 接口

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/accounts/import-email` | 批量导入，body `{text, stop_after_failures}` |
| POST | `/api/accounts/import-email/stage` | 只写入暂存库，不登录 |
| GET | `/api/accounts/pending` | 待授权列表（只返回 id/脱敏邮箱/时间/状态/错误） |
| POST | `/api/accounts/pending/authorize` | `{id}` 或 `{all:true}` 触发登录 |
| DELETE | `/api/accounts/pending/:id` | 删除暂存记录 |

常见错误码：`line_invalid_separator`、`email_invalid`、`password_invalid`、`totp_invalid_base32`、`fourth_unknown`、`mfa_requires_totp`、`invalid_password`、`invalid_state`、`unsupported_country_region_territory`、`token_exchange_failed_*`、`duplicate_in_batch`。

![待授权](images/email-import/03-pending.png)

## 安全设计

- 暂存库 `data/pending-credentials.enc.json`：AES-256-GCM，密钥由 `scrypt(管理员密钥, 随机 salt, N=16384, r=8, p=1)` 派生；文件权限 `0600`、原子写入；解密失败不覆盖；
- 登录成功立即删除对应记录，密码与 2FA 不长期保存，续期走 refresh_token；
- 密码、2FA、链接 **不写入日志、不通过接口回显**（列表只给脱敏邮箱）；
- 批量节奏默认串行 + 每行间隔 1.2s + 连续 5 次失败熔断，降低风控风险。

## 浏览器指纹与设备身份

- 登录链路使用独立的 `ProxyService.LoginTLSClient()`：固定 Chrome profile、**不随机化 TLS 扩展顺序**（保持 JA4 稳定）、显式启用 cookie jar；
- 账号级 `device_id` / `session_id` 持久化到 `accounts` 表并在上游请求中复用（`WithDevice`），使同一账号长期保持同一设备身份；
- 可选 `email_import.per_account_profile`：按邮箱哈希把账号固定映射到不同 Chrome 版本；默认关闭。

## 配置（`config.yaml`，均可省略）

```yaml
email_import:
  batch_max: 100
  stop_after_failures: 5
  interval_ms: 1200
  vault_max: 2000
  per_account_profile: false
  vault_file: data/pending-credentials.enc.json
```

环境变量：`EMAIL_IMPORT_PER_ACCOUNT_PROFILE=true` 可覆盖 P2 开关。

## 测试

```bash
go test ./internal/service/ -run 'TestParse|TestTOTP|TestSentinel|TestVault|TestMask' -count=1
go test ./internal/... -count=1
```

覆盖：行解析（四种分隔符/五段/上限/去重）、TOTP RFC 向量、Sentinel FNV 与 token 形状、暂存库加解密与篡改检测、`WithDevice` 覆盖语义。

## 构建与部署

见 [`deploy/README.md`](../deploy/README.md)。
