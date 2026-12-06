# 部署说明（自定义分支）

本分支（`custom/email-import`）在上游 `v2.1.0` 基础上增加了邮箱批量导入等定制功能。部署有两种方式：

## 方式一：直接使用 CI 构建的镜像（推荐）

打标签即触发仓库自带的 `.github/workflows/docker-publish.yml`：

```bash
git tag -a v2.1.0-emailimport.1 -m "email/password + TOTP batch import"
git push origin v2.1.0-emailimport.1

# 产物：
# ghcr.io/<your-account>/<repo>:v2.1.0-emailimport.1
# ghcr.io/<your-account>/<repo>:latest
```

运行：

```bash
export CHATGPT2API_AUTH_KEY='<管理员密钥>'
docker run -d --name app --restart unless-stopped \
  -p 127.0.0.1:5000:80 \
  -e CHATGPT2API_AUTH_KEY="$CHATGPT2API_AUTH_KEY" -e PORT=80 \
  -v "$PWD/data:/app/data" \
  -v "$PWD/config.yaml:/app/config.yaml" \
  ghcr.io/<your-account>/<repo>:v2.1.0-emailimport.1
```

私有镜像需先 `echo $GITHUB_TOKEN | docker login ghcr.io -u <账号> --password-stdin`。

也可以直接用 `deploy/docker-compose.yml.example`：

```bash
cp deploy/docker-compose.yml.example docker-compose.yml
# 修改 image 与 CHATGPT2API_AUTH_KEY 后：
docker compose up -d
```

## 方式二：本机构建（无 CI / 离线）

```bash
sh deploy/build-local.sh          # 编译二进制并基于上游镜像做薄层
sh deploy/run.sh.example          # 按脚本内注释传参
```

`build-local.sh` 需要本机 Go 1.26+ 与 Docker，基础镜像取自上游 `v2.1.0`。

## 升级与回滚

```bash
# 升级到新 tag
docker rm -f app && docker run ... ghcr.io/<account>/<repo>:<new-tag>

# 回滚
docker rm -f app && docker run ... ghcr.io/<account>/<repo>:<previous-tag>
```

保留上一版镜像 tag 即可秒级回滚；数据目录 `data/` 与新列的 `AutoMigrate` 向下兼容。

## 必须挂载/必须配置

| 项 | 说明 |
|---|---|
| `CHATGPT2API_AUTH_KEY` | 管理员密钥，必填；不要写进镜像或仓库 |
| `config.yaml` | 端口、代理、模型等配置；不要提交到仓库 |
| `data/` | SQLite 与图片；包含 `pending-credentials.enc.json` 加密暂存，注意备份与权限 |

## 反向代理

若使用 Nginx，别忘了 `underscores_in_headers on;`（保留 `session_id` 等头），否则可能影响多账号粘性路由。
