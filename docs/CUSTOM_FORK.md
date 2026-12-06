# 自定义分支维护手册

> 第一次操作请先看 [`GITHUB_SETUP.md`](GITHUB_SETUP.md)（新手逐步版）。

本仓库是上游的定制分支，采用 **fork + 长期分支 + 标签发布** 的方式维护。

## 分支与标签

| 名称 | 用途 |
|---|---|
| `custom/email-import` | 长期维护分支，承载定制功能 |
| `v2.1.0-emailimport.N` | 发布标签，触发 CI 构建 GHCR 镜像 |

## 首次推送

```bash
git remote rename origin upstream
git remote add origin git@github.com:<your-account>/<repo>.git
git fetch upstream --tags
git push -u origin custom/email-import
git tag -a v2.1.0-emailimport.1 -m "email/password + TOTP batch import"
git push origin v2.1.0-emailimport.1
```

## 跟进上游新版

```bash
git fetch upstream --tags
git checkout custom/email-import
git rebase v2.2.0            # 解决冲突
git push -f origin custom/email-import
git tag -a v2.2.0-emailimport.1 -m "rebase onto v2.2.0"
git push origin v2.2.0-emailimport.1
```

## 不要提交的东西

- `config.yaml`、`data/`、`*.db`、`pending-credentials.enc.json`
- 任何包含管理员密钥的部署脚本（仓库里只放 `deploy/*.example`）
- 真实账号邮箱、Token、2FA 密钥、截图中的未脱敏数据

自查：

```bash
git log -p --all | grep -inE "api-key|refresh_token|eyJ[A-Za-z0-9_-]{10,}" | head
git log --all --name-only --format= | grep -E "^(data/|config\.yaml$|.*\.db$)"
```
