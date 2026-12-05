#!/usr/bin/env bash
# 由 bin/deploy-native.sh 上传后在目标服务器执行。
set -Eeuo pipefail
umask 077
RELEASE_ID=${1:?release ID required}
HTTP_PORT=${2:-3000}
[[ $RELEASE_ID =~ ^[a-zA-Z0-9-]+$ && $HTTP_PORT =~ ^[0-9]{1,5}$ ]] || exit 1
((10#$HTTP_PORT >= 1 && 10#$HTTP_PORT <= 65535 && 10#$HTTP_PORT != 3200)) || exit 1
HTTP_PORT=$((10#$HTTP_PORT))
BASE=/opt/new-api
RELEASE=$BASE/releases/$RELEASE_ID
[[ $(id -u) == 0 && $(uname -m) == x86_64 ]] || { echo '需要 root Linux x86_64 服务器。' >&2; exit 1; }
exec 9>"$BASE/deploy.lock"
flock -n 9 || { echo '已有部署任务运行。' >&2; exit 1; }
for setting in "$HTTP_PORT:new-api.service" '3200:new-api-mock.service'; do
  port=${setting%%:*}
  service=${setting#*:}
  listener=$(ss -H -lntp "sport = :$port")
  pid=$(systemctl show -p MainPID --value "$service" 2>/dev/null || true)
  if [[ -n $listener && ( -z $pid || $pid == 0 || $listener != *"pid=$pid,"* ) ]]; then
    echo "端口 $port 被其他服务占用，终止部署。" >&2
    exit 1
  fi
done
mkdir -p "$RELEASE" "$BASE/shared/data" "$BASE/backups"
install -m 755 "$BASE/incoming/$RELEASE_ID/new-api" "$BASE/incoming/$RELEASE_ID/mock-upstream" "$RELEASE/"
cp -a "$BASE/incoming/$RELEASE_ID/licenses" "$RELEASE/"
chmod 755 "$BASE" "$BASE/releases" "$RELEASE"
if ! id new-api >/dev/null 2>&1; then
  useradd --system --home-dir "$BASE/shared" --shell /sbin/nologin new-api
fi
if [[ ! -f $BASE/shared/.env ]]; then
  cat > "$BASE/shared/.env" <<ENV
HOST=0.0.0.0
PORT=$HTTP_PORT
SQLITE_PATH=$BASE/shared/data/new-api.db
SESSION_SECRET=$(openssl rand -hex 32)
CRYPTO_SECRET=$(openssl rand -hex 32)
DEFAULT_LANGUAGE=zh-CN
TZ=Asia/Shanghai
REQUEST_TRACE_ENABLED=true
REQUEST_TRACE_BODY_ENABLED=false
REQUEST_TRACE_QUEUE_SIZE=500
REQUEST_TRACE_WORKERS=1
ENV
fi
sed '/^PORT=/d' "$BASE/shared/.env" > "$BASE/shared/.env.next"
printf 'PORT=%s\n' "$HTTP_PORT" >> "$BASE/shared/.env.next"
mv "$BASE/shared/.env.next" "$BASE/shared/.env"
chmod 600 "$BASE/shared/.env"
chown -R new-api:new-api "$BASE/shared"
if [[ -f $BASE/shared/data/new-api.db ]]; then
  systemctl stop new-api.service
  if ! tar -czf "$BASE/backups/data-$RELEASE_ID.tar.gz" -C "$BASE/shared" data; then
    systemctl start new-api.service || true
    exit 1
  fi
fi
cat > /etc/systemd/system/new-api.service <<UNIT
[Unit]
Description=new-api gateway with embedded frontend
After=network.target new-api-mock.service
Wants=new-api-mock.service

[Service]
Type=simple
User=new-api
Group=new-api
WorkingDirectory=$BASE/shared/data
EnvironmentFile=$BASE/shared/.env
ExecStart=$RELEASE/new-api --log-dir $BASE/shared/data/logs
Restart=on-failure
RestartSec=5
TimeoutStopSec=45
LimitNOFILE=65536
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectSystem=strict
ReadWritePaths=$BASE/shared

[Install]
WantedBy=multi-user.target
UNIT
cat > /etc/systemd/system/new-api-mock.service <<UNIT
[Unit]
Description=new-api mock upstream
After=network.target

[Service]
Type=simple
User=new-api
Group=new-api
WorkingDirectory=$BASE/shared
ExecStart=$RELEASE/mock-upstream -listen 127.0.0.1:3200
Restart=on-failure
RestartSec=5
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectSystem=strict

[Install]
WantedBy=multi-user.target
UNIT
chmod 644 /etc/systemd/system/new-api.service /etc/systemd/system/new-api-mock.service
systemctl daemon-reload
systemctl enable new-api.service new-api-mock.service
systemctl restart new-api-mock.service new-api.service
for ((attempt=0; attempt<60; attempt++)); do
  if curl -fsS --max-time 3 "http://127.0.0.1:$HTTP_PORT/api/status" | grep -Eq '"success"[[:space:]]*:[[:space:]]*true' \
    && curl -fsS --max-time 3 -H 'Content-Type: application/json' -d '{}' http://127.0.0.1:3200/v1/chat/completions >/dev/null \
    && curl -fsS --max-time 3 "http://127.0.0.1:$HTTP_PORT/" >/dev/null; then
    ln -sfn "$RELEASE" "$BASE/current"
    systemctl --no-pager --full status new-api.service new-api-mock.service
    echo '网关、生产前端和 mock 健康检查通过。'
    exit 0
  fi
  sleep 2
done
journalctl -u new-api.service -u new-api-mock.service -n 80 --no-pager
echo '启动检查失败，数据和旧版本已保留。' >&2
exit 1
