#!/usr/bin/env bash
# 本地构建，上传 Linux amd64 二进制，再通过 systemd 部署。
# 用法：SERVER_HOST=example.com bash bin/deploy-native.sh；默认 HTTP 3000。
set -Eeuo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT"
SERVER_HOST=${SERVER_HOST:?请设置 SERVER_HOST 为部署目标主机。}
SSH_PORT=${SSH_PORT:-22}
HTTP_PORT=${HTTP_PORT:-3000}
[[ $SERVER_HOST =~ ^[a-zA-Z0-9][a-zA-Z0-9.-]*$ ]] || exit 1
for port in "$SSH_PORT" "$HTTP_PORT"; do
  [[ $port =~ ^[0-9]{1,5}$ ]] && ((10#$port >= 1 && 10#$port <= 65535)) || {
    echo '端口必须为 1–65535。' >&2; exit 1;
  }
done
SSH_PORT=$((10#$SSH_PORT))
HTTP_PORT=$((10#$HTTP_PORT))
TASK_TEMP=$(mktemp -d)
trap 'rm -rf "$TASK_TEMP"' EXIT
RELEASE_ID=$(date -u +%Y%m%dT%H%M%SZ)-$$
EXPECT_BIN=${EXPECT_BIN:-$(command -v expect || true)}
[[ -n $EXPECT_BIN ]] || { echo '密码登录需要安装 expect。' >&2; exit 1; }
SSH_CONTROL_PATH=${SSH_CONTROL_PATH:-$TASK_TEMP/ssh}
mkdir -p "$TASK_TEMP/payload/licenses"
if [[ -n ${DEPLOY_ARTIFACT_DIR:-} ]]; then
  # 仅用于上传已经构建好的当前版本；通常不需要设置。
  cp "$DEPLOY_ARTIFACT_DIR/new-api" "$DEPLOY_ARTIFACT_DIR/mock-upstream" "$TASK_TEMP/payload/"
else
  BUN_BIN=${BUN_BIN:-$(command -v bun || true)}
  BUN_BIN=${BUN_BIN:-$HOME/.bun/bin/bun}
  GO_BIN=${GO_BIN:-go}
  # 与本地开发脚本共用缓存，并避免外部遗留 GOROOT 指向旧工具链。
  unset GOROOT
  GO_VERSION=$($GO_BIN version 2>/dev/null || true)
  GO_MAJOR=$(sed -nE 's/.*go1\.([0-9]+).*/\1/p' <<<"$GO_VERSION")
  if [[ -z $GO_MAJOR || $((10#$GO_MAJOR)) < 21 ]]; then
    echo "需要 Go 1.21 或更高版本（当前：${GO_VERSION:-无法读取}）。请安装新版 Go，或设置 GO_BIN 指向新版 go。" >&2
    exit 1
  fi
  # Pin the module-required compiler instead of allowing a stale local Go SDK
  # (for example GOROOT=/usr/local/go1.18) to compile the project.
  export GOTOOLCHAIN=go1.26.10
  export GOSUMDB=${GOSUMDB:-sum.golang.org}
  export GOPATH=${GOPATH:-$ROOT/.cache/go}
  export GOCACHE=${GOCACHE:-$ROOT/.cache/go-build}
  (cd web && "$BUN_BIN" install --frozen-lockfile && "$BUN_BIN" run build)
  export GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64
  "$GO_BIN" build -trimpath -ldflags="-s -w -X github.com/QuantumNous/new-api/common.Version=$(cat VERSION)" -o "$TASK_TEMP/payload/new-api" .
  "$GO_BIN" build -trimpath -ldflags='-s -w' -o "$TASK_TEMP/payload/mock-upstream" ./cmd/mock-upstream
fi
cp LICENSE NOTICE THIRD-PARTY-LICENSES.md "$TASK_TEMP/payload/licenses/"
cp deploy/install-systemd.sh "$TASK_TEMP/payload/"
COPYFILE_DISABLE=1 tar -czf "$TASK_TEMP/artifacts.tar.gz" -C "$TASK_TEMP/payload" .
echo "上传构建产物到 ${SERVER_HOST}…"
cat > "$TASK_TEMP/deploy.exp" <<'EXPECT_SCRIPT'
#!/usr/bin/expect -f
set timeout -1
lassign $argv host port archive release http_port control_path known_hosts
send_user "root@$host SSH 密码: "
stty -echo
expect_user -re {(.*)\r?\n}
set password $expect_out(1,string)
stty echo
send_user "\n"

proc run_remote {command} {
  global host port control_path known_hosts password
  set options [list -p $port -o ControlMaster=auto -o ControlPersist=300 -o ControlPath=$control_path \
    -o PubkeyAuthentication=no -o PreferredAuthentications=password,keyboard-interactive -o NumberOfPasswordPrompts=1]
  if {$known_hosts ne ""} {
    lappend options -o UserKnownHostsFile=$known_hosts
  }
  spawn ssh {*}$options root@$host $command
  expect {
    -re {(?i)are you sure you want to continue connecting.*} { send -- "yes\r"; exp_continue }
    -re {(?i)password:} { send -- "$password\r"; exp_continue }
    eof {}
    timeout { error "SSH command timed out" }
  }
  set result [wait]
  if {[lindex $result 3] != 0} {
    error "SSH command failed with exit code [lindex $result 3]"
  }
}

proc run_scp {archive host port release control_path known_hosts} {
  global password
  set options [list -P $port -o ControlMaster=auto -o ControlPersist=300 -o ControlPath=$control_path \
    -o PubkeyAuthentication=no -o PreferredAuthentications=password,keyboard-interactive -o NumberOfPasswordPrompts=1]
  if {$known_hosts ne ""} {
    lappend options -o UserKnownHostsFile=$known_hosts
  }
  spawn scp {*}$options $archive root@$host:/opt/new-api/incoming/$release/artifacts.tar.gz
  expect {
    -re {(?i)are you sure you want to continue connecting.*} { send -- "yes\r"; exp_continue }
    -re {(?i)password:} { send -- "$password\r"; exp_continue }
    eof {}
    timeout { error "SCP command timed out" }
  }
  set result [wait]
  if {[lindex $result 3] != 0} {
    error "SCP command failed with exit code [lindex $result 3]"
  }
}

if {[catch {
  run_remote "umask 077; mkdir -p /opt/new-api/incoming/$release"
  run_scp $archive $host $port $release $control_path $known_hosts
  run_remote "tar -xzf /opt/new-api/incoming/$release/artifacts.tar.gz -C /opt/new-api/incoming/$release && bash /opt/new-api/incoming/$release/install-systemd.sh '$release' '$http_port'"
} error]} {
  send_error "$error\n"
  exit 1
}
EXPECT_SCRIPT
chmod 700 "$TASK_TEMP/deploy.exp"
"$EXPECT_BIN" "$TASK_TEMP/deploy.exp" "$SERVER_HOST" "$SSH_PORT" "$TASK_TEMP/artifacts.tar.gz" \
  "$RELEASE_ID" "$HTTP_PORT" "$SSH_CONTROL_PATH" "${SSH_KNOWN_HOSTS_FILE:-}"
echo "部署完成：http://$SERVER_HOST:$HTTP_PORT"
echo 'mock 渠道 Base URL：http://127.0.0.1:3200；密钥 mock-key；模型 gpt-4o-mini。'
