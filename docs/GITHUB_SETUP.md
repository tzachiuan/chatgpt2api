# 新手向：把自定义分支发布到 GitHub（形态 B）

> 适用：fork + 长期自定义分支 + 标签触发自动构建镜像（GHCR）。
> 命令都在 `/data/home/<服务目录>/src` 里执行。

## 0. 先认识 6 个词

| 词 | 一句话解释 | 在本项目里对应 |
|---|---|---|
| Fork | 把别人的仓库复制一份到你账号下，可以随便改 | `basketikun/<项目>` → `<你>/<项目>` |
| remote | 本地仓库记住的「远端地址」 | 上游叫 `upstream`，你的 fork 叫 `origin` |
| branch | 一条独立的修改线 | `dev` |
| tag | 给某个提交起个版本名，**打 tag 会触发 CI** | `v2.1.0-emailimport.1` |
| Actions | GitHub 的自动构建机器人 | push tag 后自动编译并推镜像 |
| GHCR | GitHub 的镜像仓库 | `ghcr.io/<你>/<项目>:<tag>` |

## 1. 登录 GitHub（只需一次）

```bash
gh auth login
```

按提示选择：

1. `GitHub.com`
2. `HTTPS`
3. `Login with a web browser`
4. 终端会显示一个 **8 位一次性代码**，复制它
5. 浏览器打开 https://github.com/login/device ，粘贴代码 → Authorize

验证：

```bash
gh auth status     # 应显示 ✓ Logged in to github.com as <你的账号>
```

> 没有浏览器时：先在 GitHub 网页 **Settings → Developer settings → Personal access tokens → Tokens (classic)** 生成 token（勾 `repo`、`read:packages`），然后
> `gh auth login --with-token < token.txt`

## 2. 修正提交作者（推荐）

当前提交作者是 `dev <dev@local>`，改成你自己：

```bash
git config user.name  "<你的名字>"
git config user.email "<你的GitHub邮箱>"

# 把这 5 个提交的作者都重设为你
git rebase v2.1.0 --exec 'git commit --amend --no-edit --reset-author'

# 作者变了，提交哈希也变了 → 重建 tag
git tag -d v2.1.0-emailimport.1
git tag -a v2.1.0-emailimport.1 -m "v2.1.0 + 邮箱批量导入（OAuth+TOTP）"
```

## 3. 创建 Fork

```bash
gh repo fork basketikun/<项目> --clone=false
```

或网页：打开上游仓库 → 右上角 **Fork** → **Create fork**。

完成后你的仓库地址是 `https://github.com/<你>/<项目>`。

## 4. 设置 remote

当前 `origin` 指向上游，要改成你的 fork：

```bash
git remote rename origin upstream
git remote add origin git@github.com:<你>/<项目>.git   # 或 https://github.com/<你>/<项目>.git
git remote -v
```

预期看到两行 `origin`（你的 fork）和两行 `upstream`（上游）。

## 5. 推送分支

```bash
git push -u origin dev
```

成功后网页上能看到该分支。

## 6. 打开 Actions 写权限（新手最容易漏的一步）

GitHub 仓库 → **Settings → Actions → General**：

- 顶部 **Actions permissions**：允许（默认允许）
- 下方 **Workflow permissions**：选 **Read and write permissions** → **Save**

不设置的话，CI 构建完推镜像会报 `403 permission_denied`。

**另一个 fork 特有的坑**：刚 fork 完时，`Actions` 页面里可能一个工作流都没有（API `actions/workflows` 返回 `total_count: 0`），此时推 tag 不会触发构建。处理方式二选一：

- 网页：进入 fork 的 **Actions** 标签页，点 “I understand my workflows, go ahead and enable them”；
- 命令行：

```bash
gh api -X PUT repos/<你>/<项目>/actions/permissions -F enabled=false
gh api -X PUT repos/<你>/<项目>/actions/permissions -F enabled=true -f allowed_actions=all
# 然后重新触发：删掉远端 tag 再推一次
git push origin :refs/tags/<tag>
git push origin <tag>
```

## 7. 打标签并推送（触发构建）

```bash
git push origin v2.1.0-emailimport.1
```

**只推这一个 tag，不要用 `--tags`**（会把上游 20 多个 tag 一起推上去）。

查看构建进度：

```bash
gh run list --limit 3
gh run watch          # 实时看
```

耗时通常 5–10 分钟（要构 amd64 + arm64 两种架构）。

## 8. 拿到镜像

构建成功后：

```text
ghcr.io/<你>/<项目>:v2.1.0-emailimport.1
ghcr.io/<你>/<项目>:latest
ghcr.io/<你>/<项目>:sha-<提交前 7 位>
```

查看包：网页 **仓库右侧 Packages**，或 `gh api /user/packages/container/<项目>/versions`。

**拉取**：

- 公开包：`docker pull ghcr.io/<你>/<项目>:v2.1.0-emailimport.1`
- 私有包（默认可能是私有）：
  ```bash
  echo "<有 read:packages 权限的 PAT>" | docker login ghcr.io -u <你> --password-stdin
  ```
  也可在包页面 **Package settings → Change visibility** 改成 Public。

## 9. 把现网切到 GHCR 镜像

```bash
export CHATGPT2API_AUTH_KEY='<现网管理员密钥>'
docker rm -f <容器名>
docker run -d --name <容器名> --restart unless-stopped \
  -p 127.0.0.1:5000:80 -e PORT=80 \
  -e CHATGPT2API_AUTH_KEY="$CHATGPT2API_AUTH_KEY" \
  -v /data/home/<服务目录>/data:/app/data \
  -v /data/home/<服务目录>/config.yaml:/app/config.yaml \
  ghcr.io/<你>/<项目>:v2.1.0-emailimport.1
```

验证：`curl -s http://127.0.0.1:5000/api/version`、页面能打开、号池账号数不变。

**回滚**（随时可用）：

```bash
docker rm -f <容器名>
docker run ... ghcr.io/basketikun/<项目>:2.1.0     # 或本地旧镜像 tag
```

## 10. 建一个 Release（可选，但方便日后回看）

网页：仓库 → **Releases → Draft a new release** → 选择 tag `v2.1.0-emailimport.1` → 填标题与说明 → **Publish release**。

或命令行：

```bash
gh release create v2.1.0-emailimport.1 \
  --title "v2.1.0-emailimport.1" \
  --notes "基于上游 v2.1.0：新增邮箱批量导入（OAuth+TOTP）、加密暂存、账号级设备身份。"
```

## 11. 以后跟进上游新版

最快的方式是仓库自带的脚本（会自动备份、编译、测试、推分支、打标签并等 CI）：

```bash
git checkout dev
sh scripts/upgrade.sh v2.2.0
```

手动步骤（等价）：

```bash
git fetch upstream --tags
git checkout dev
git rebase v2.2.0                 # 有冲突会停下来，解决后 git rebase --continue
git push -f origin dev
git tag -a v2.2.0-emailimport.1 -m "rebase onto v2.2.0"
git push origin v2.2.0-emailimport.1
```

## 12. 常见报错对照表

| 报错 | 原因 | 处理 |
|---|---|---|
| `Permission denied (publickey)` | 用 SSH 地址但没配密钥 | 改用 HTTPS 地址，或按 §1 登录 |
| `remote: Permission to ... denied` | 登录的账号不是仓库主人 / token 无 repo 权限 | `gh auth status` 检查账号；重新登录 |
| `! [rejected] (non-fast-forward)` | 之前推过，rebase 后历史变了 | `git push -f origin dev` |
| `tag already exists` | 本地/远端已有同名 tag | `git tag -d <tag>`；远端 `git push origin :refs/tags/<tag>` |
| Actions 不运行 | fork 的 Actions 未启用 | Settings → Actions 启用 |
| CI 报 `403 permission_denied` | Workflow permissions 为只读 | 见 §6 |
| `docker pull` 报 `401 Unauthorized` | 私有包未登录 | 见 §8 |
| `gh auth login` 卡住 | 没有浏览器/网络 | 用 §1 的 token 方式 |

## 13. 不要提交的东西

- `config.yaml`、`data/`、`*.db`、`pending-credentials.enc.json`
- 含管理员密钥的部署脚本（仓库里只放 `deploy/*.example`）
- 真实账号邮箱、Token、2FA 密钥、未脱敏截图

自查：

```bash
git log -p --all | grep -inE "api-key|refresh_token|eyJ[A-Za-z0-9_-]{10,}" | head
```
