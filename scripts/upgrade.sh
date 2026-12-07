#!/bin/sh
# 上游升级：把 dev 分支 rebase 到新的上游版本，跑测试，推分支，打标签并等 CI 出镜像。
#
# 用法：
#   sh scripts/upgrade.sh              # 列出可用的上游版本
#   sh scripts/upgrade.sh v2.2.0       # 升级到 v2.2.0
#   DRY_RUN=1 sh scripts/upgrade.sh v2.2.0   # 只演练到编译测试为止，不推送不打标签
#
# 冲突时会停下来并给出处理提示；取消用 git rebase --abort。
set -eu

REMOTE="${REMOTE:-upstream}"
BRANCH="${BRANCH:-dev}"
TARGET="${1:-}"

say() { printf '\n== %s ==\n' "$*"; }
die() { printf '\n错误：%s\n' "$*" >&2; exit 1; }

[ -d .git ] || die "请在仓库根目录运行"
[ -z "$(git status --porcelain)" ] || die "工作区有未提交改动，请先 commit 或 stash"
git rev-parse --verify "$REMOTE" >/dev/null 2>&1 || die "缺少远端 $REMOTE（应指向上游仓库）"
CURRENT=$(git branch --show-current || true)

say "1. 拉取上游标签"
git fetch "$REMOTE" --tags --prune

if [ -z "$TARGET" ]; then
  say "可用的上游版本（新→旧）"
  git tag -l 'v*' --sort=-v:refname | grep -Ev 'emailimport' | head -10 | sed 's/^/  /'
  printf '\n用法：sh scripts/upgrade.sh <版本>\n'
  exit 0
fi

git rev-parse --verify "refs/tags/$TARGET" >/dev/null 2>&1 || die "上游没有这个版本：$TARGET"
[ "$CURRENT" = "$BRANCH" ] || die "当前在 $CURRENT 分支，请先 git checkout $BRANCH"

STAMP=$(date +%Y%m%d-%H%M%S)
BACKUP="backup/pre-upgrade-$STAMP"
say "2. 备份当前分支到 $BACKUP"
git branch -f "$BACKUP" "$BRANCH"
echo "   （回退：git reset --hard $BACKUP）"

say "3. 把 $BRANCH rebase 到 $TARGET"
if ! git rebase "$TARGET"; then
  cat <<TIP

--------------------------------------------
出现冲突。处理方式：
  1) 编辑冲突文件（搜索 <<<<<<< 标记）
  2) git add <文件>
  3) git rebase --continue

放弃并回到升级前：
  git rebase --abort
  git reset --hard $BACKUP

冲突高发文件：
  web/index.js  web/index.html  web/index.css
  internal/service/account.go  internal/service/proxy.go  main.go
  internal/config/config.go  internal/repository/account.go
  internal/upstream/openai_backend_api.go
  internal/service/ai.go  internal/service/audio.go  internal/service/catalog.go
  go.mod
--------------------------------------------
TIP
  exit 1
fi

say "4. 编译与测试"
GOFLAGS=-mod=mod go build ./... || die "编译失败。回退：git reset --hard $BACKUP"
GOFLAGS=-mod=mod go test ./internal/... -count=1 || die "测试失败。回退：git reset --hard $BACKUP"

if [ "${DRY_RUN:-0}" = "1" ]; then
  say "DRY_RUN=1：跳过推送与打标签（当前状态已可用 git reset --hard $BACKUP 回退）"
  exit 0
fi

say "5. 推送分支（rebase 改写历史，需强推）"
git push -f origin "$BRANCH"

BASE=$(printf '%s' "$TARGET" | sed 's/^v//')
N=1
while git rev-parse --verify "refs/tags/v${BASE}-emailimport.$N" >/dev/null 2>&1; do
  N=$((N+1))
done
TAG="v${BASE}-emailimport.$N"
say "6. 打标签 $TAG 并推送（触发 CI）"
git tag -a "$TAG" -m "rebase onto $TARGET

邮箱批量导入（OAuth+TOTP）等定制功能基于上游 $TARGET 重新构建。"
git push origin "$TAG"

SLUG=$(git remote get-url origin | sed -E 's#.*[:/]([^/]+)/([^/.]+)(\.git)?$#\1/\2#')
if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
  say "7. 等待 CI 构建镜像（约 5 分钟）"
  sleep 10
  RID=$(gh api "repos/$SLUG/actions/runs?per_page=1" --jq '.workflow_runs[0].id' 2>/dev/null || true)
  if [ -n "${RID:-}" ]; then
    i=0
    while [ $i -lt 45 ]; do
      STATE=$(gh api "repos/$SLUG/actions/runs/$RID" --jq '.status + "/" + (.conclusion // "-")')
      printf '   %s\n' "$STATE"
      case "$STATE" in completed/*) break;; esac
      sleep 20
      i=$((i+1))
    done
  fi
fi

say "完成"
cat <<DONE
下一步：把现网切到新镜像
  cd $(cd .. && pwd)
  IMG="ghcr.io/$SLUG:$TAG" sh scripts/run.sh

（也可以先改 scripts/run.sh 里的默认 IMG，再执行 sh scripts/run.sh）
DONE
