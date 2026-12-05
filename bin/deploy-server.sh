#!/usr/bin/env bash
# 在本地执行：SERVER_HOST=example.com bash bin/deploy-server.sh
# 部署 Git 跟踪的工作区源码（含未提交修改）。
# 可选：SSH_PORT=22 HTTP_PORT=8080
# 远端要求 root + Linux；首次缺少 Docker 时通过官方安装脚本安装。
set -Eeuo pipefail

if [[ ${1:-} == --help || ${1:-} == -h ]]; then
  cat <<'HELP'
用法：SERVER_HOST=example.com bash bin/deploy-server.sh
请在本地运行；SSH 提示时输入服务器密码，也支持 SSH 密钥。
环境变量：SERVER_HOST（必填）、SSH_PORT（22）、HTTP_PORT（3000）。
目标机器使用 systemd 部署时，请运行 bin/deploy-native.sh。
部署目录：/opt/new-api；持久数据和密钥：/opt/new-api/shared。
重复执行会更新当前代码，保留服务器数据；不会迁移本地数据库。
mock 渠道 Base URL：http://mock-upstream:3200（不要加 /v1）。
HTTP 用于此次 IP 测试部署；公网正式使用需配置 HTTPS。
HELP
  exit 0
fi
[[ $# == 0 ]] || { echo '不支持的参数；使用 --help 查看用法。' >&2; exit 1; }

SERVER_HOST=${SERVER_HOST:?请设置 SERVER_HOST 为部署目标主机。}
SSH_PORT=${SSH_PORT:-22}
HTTP_PORT=${HTTP_PORT:-3000}
[[ $SERVER_HOST =~ ^[a-zA-Z0-9][a-zA-Z0-9.-]*$ ]] || { echo 'SERVER_HOST 格式错误。' >&2; exit 1; }
for port in "$SSH_PORT" "$HTTP_PORT"; do
  [[ $port =~ ^[0-9]{1,5}$ ]] && (( 10#$port >= 1 && 10#$port <= 65535 )) || {
    echo '端口必须为 1–65535。' >&2; exit 1;
  }
done
SSH_PORT=$((10#$SSH_PORT))
HTTP_PORT=$((10#$HTTP_PORT))
for command in ssh scp tar mktemp git; do
  command -v "$command" >/dev/null || { echo "缺少本地命令：$command" >&2; exit 1; }
done
PROJECT_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
for source in Dockerfile deploy/compose.yml deploy/Dockerfile.mock cmd/mock-upstream/main.go; do
  [[ -f $PROJECT_ROOT/$source ]] || { echo "缺少源码文件：$source" >&2; exit 1; }
done
TASK_TEMP=$(mktemp -d)
trap 'rm -rf "$TASK_TEMP"' EXIT
RELEASE_ID=$(date -u +%Y%m%dT%H%M%SZ)-${TASK_TEMP##*.}
REMOTE_ARCHIVE=/tmp/new-api-${RELEASE_ID}.tar.gz
SSH_OPTIONS=(-p "$SSH_PORT" -o ControlMaster=auto -o ControlPersist=300 -o "ControlPath=$TASK_TEMP/ssh-control")

echo '打包当前前端、后端和 mock 源码（排除非 Git 跟踪文件）…'
(
  cd "$PROJECT_ROOT"
  git ls-files -z --cached -- ':!**/.env' ':!**/.env.*' ':!*.pem' ':!*.key' |
    COPYFILE_DISABLE=1 tar -czf "$TASK_TEMP/source.tar.gz" --null -T -
)

echo "上传到 root@$SERVER_HOST（首次连接请核对 SSH 主机指纹）…"
# 复用 SSH 连接，密码由 SSH 交互读取，不存储在脚本或环境变量中。
ssh "${SSH_OPTIONS[@]}" "root@$SERVER_HOST" 'true'
scp -P "$SSH_PORT" -o "ControlPath=$TASK_TEMP/ssh-control" \
  "$TASK_TEMP/source.tar.gz" "root@$SERVER_HOST:$REMOTE_ARCHIVE"

ssh "${SSH_OPTIONS[@]}" "root@$SERVER_HOST" \
  "bash -s -- '$RELEASE_ID' '$HTTP_PORT'" <<'REMOTE'
set -Eeuo pipefail
umask 077
RELEASE_ID=$1
HTTP_PORT=$2
BASE=/opt/new-api
RELEASE=$BASE/releases/$RELEASE_ID
ARCHIVE=/tmp/new-api-$RELEASE_ID.tar.gz
trap 'rm -f "$ARCHIVE"' EXIT
[[ $(id -u) == 0 && $(uname -s) == Linux ]] || { echo '远端需要 root Linux 环境。' >&2; exit 1; }
command -v flock >/dev/null || { echo '请先安装 util-linux（需要 flock 防止并发部署）。' >&2; exit 1; }
mkdir -p "$BASE"
exec 9>"$BASE/deploy.lock"
flock -n 9 || { echo '已有部署任务运行，请稍后重试。' >&2; exit 1; }

if ! command -v docker >/dev/null; then
  echo '安装 Docker Engine 和 Compose…'
  command -v curl >/dev/null || { echo '请先安装 curl，然后重新执行。' >&2; exit 1; }
  curl -fsSL --retry 3 https://get.docker.com -o "$BASE/install-docker.sh"
  sh "$BASE/install-docker.sh"
fi
if command -v systemctl >/dev/null; then
  systemctl enable --now docker
fi
docker info >/dev/null
docker compose version >/dev/null || { echo '请安装 Docker Compose v2 插件后重试。' >&2; exit 1; }
mkdir -p "$RELEASE" "$BASE/shared/data"
tar -xzf "$ARCHIVE" -C "$RELEASE"

if [[ ! -f $BASE/shared/.env ]]; then
  # 仅首次生成；更新代码时保留密钥，避免既有加密数据失效。
  SESSION_VALUE=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
  CRYPTO_VALUE=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
  cat > "$BASE/shared/.env" <<ENV
DEPLOY_DATA_DIR=$BASE/shared
SESSION_SECRET=$SESSION_VALUE
CRYPTO_SECRET=$CRYPTO_VALUE
# 设置 true 后记录请求/响应正文，mock 追踪验收需要时再开启。
REQUEST_TRACE_BODY_ENABLED=false
REQUEST_TRACE_QUEUE_SIZE=500
REQUEST_TRACE_WORKERS=1
ENV
fi
chmod 600 "$BASE/shared/.env"
# 保存端口，保证后续直接执行日志/重启命令时仍使用本次端口。
sed '/^HTTP_PORT=/d' "$BASE/shared/.env" > "$BASE/shared/.env.next"
printf 'HTTP_PORT=%s\n' "$HTTP_PORT" >> "$BASE/shared/.env.next"
mv "$BASE/shared/.env.next" "$BASE/shared/.env"
export HTTP_PORT
compose() {
  docker compose -p new-api-server --env-file "$BASE/shared/.env" -f "$RELEASE/deploy/compose.yml" "$@"
}
compose config --quiet
echo '构建前端、后端和 mock 镜像；此步骤需要服务器访问镜像仓库及包源…'
compose build

# 备份一致的 SQLite 文件：停网关后复制整个数据目录，首次部署跳过。
# 构建成功后才停服务；不删除旧数据、旧镜像或旧 release。
if [[ -f $BASE/shared/data/new-api.db ]]; then
  mkdir -p "$BASE/backups"
  compose stop gateway
  if ! tar -czf "$BASE/backups/data-$RELEASE_ID.tar.gz" -C "$BASE/shared" data; then
    compose start gateway || true
    echo '数据备份失败，已尝试恢复旧服务，终止更新。' >&2
    exit 1
  fi
fi
if ! compose up -d; then
  compose ps
  compose logs --tail=80
  echo '启动失败；数据和旧 release 已保留。' >&2
  exit 1
fi

echo '等待前后端和 mock 健康检查…'
for ((attempt=0; attempt<90; attempt++)); do
  ready=true
  for service in gateway mock-upstream; do
    container=$(compose ps -q "$service")
    if [[ -z $container ]] || [[ $(docker inspect --format '{{.State.Health.Status}}' "$container") != healthy ]]; then
      ready=false
    fi
  done
  if [[ $ready == true ]]; then
    # 额外确认生产前端已嵌入并可访问。
    compose exec -T gateway wget -qO /dev/null http://127.0.0.1:3000/
    ln -sfn "$RELEASE" "$BASE/current"
    compose ps
    echo '服务器内部检查通过。'
    echo "查看日志：docker compose -p new-api-server --env-file $BASE/shared/.env -f $BASE/current/deploy/compose.yml logs -f --tail=100"
    exit 0
  fi
  sleep 2
done
compose ps
compose logs --tail=80
echo '健康检查超时；检查上述日志。数据和旧 release 已保留，未自动回滚数据库。' >&2
exit 1
REMOTE

echo
echo "部署完成。前端和后端：http://$SERVER_HOST:$HTTP_PORT"
echo '请在云服务器安全组放行该 TCP 端口；首次访问按页面提示初始化管理员。'
echo '在控制台添加 OpenAI 兼容渠道：Base URL=http://mock-upstream:3200，密钥=mock-key，模型=gpt-4o-mini。'
echo 'mock 仅监听服务器本机 3200；远程调试可运行：'
echo "ssh -p $SSH_PORT -L 3200:127.0.0.1:3200 root@$SERVER_HOST"
