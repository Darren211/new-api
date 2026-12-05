#!/usr/bin/env python3
"""Run the local-source API and React dev server; rebuild Go on source changes."""

import errno
import os
from pathlib import Path
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import time


ROOT = Path(__file__).resolve().parent.parent
STATE = ROOT / '.cache' / 'local-dev'
SKIP = {'.git', '.cache', '.agents', '.codex', 'node_modules', 'web', 'electron', 'docs', 'logs', 'data'}


def source_version():
    files = {}
    for directory, dirs, names in os.walk(ROOT):
        dirs[:] = [name for name in dirs if name not in SKIP]
        for name in names:
            path = Path(directory) / name
            relative = path.relative_to(ROOT)
            if path.suffix == '.go' or name in {'go.mod', 'go.sum', 'VERSION'} or relative.parts[0] in {'plugins', 'pluginkit', 'i18n'} or relative.as_posix() == 'common/log_text.zh-CN.json':
                info = path.stat()
                files[str(relative)] = (info.st_mtime_ns, info.st_size)
    return files


def stop(process):
    if process is None:
        return
    try:
        os.killpg(process.pid, signal.SIGTERM)
    except ProcessLookupError:
        return
    try:
        process.wait(timeout=10)
    except subprocess.TimeoutExpired:
        os.killpg(process.pid, signal.SIGKILL)
        process.wait()


def main():
    os.chdir(ROOT)
    STATE.mkdir(parents=True, exist_ok=True)
    bun = shutil.which('bun')
    local_bun = ROOT / '.cache/tools/bun-darwin-aarch64/bun'
    if not bun and local_bun.is_file():
        bun = str(local_bun)
    if not shutil.which('go') or not bun:
        sys.exit('需要 Go 和 Bun；请参阅 LOCAL_DEVELOPMENT.zh-CN.md。')
    tools_path = ROOT / '.cache/tools'
    if not shutil.which('node') and not (tools_path / 'node').exists():
        sys.exit('需要 Node.js；请参阅 LOCAL_DEVELOPMENT.zh-CN.md。')
    if not (ROOT / 'web/node_modules/@rsbuild/core/package.json').exists():
        sys.exit('请先在 web/ 执行 bun install --frozen-lockfile。')

    api_port = int(os.getenv('DEV_API_PORT', '3100'))
    web_port = int(os.getenv('DEV_WEB_PORT', '5173'))
    for port in (api_port, web_port):
        with socket.socket() as probe:
            try:
                probe.bind(('127.0.0.1', port))
            except OSError as error:
                if error.errno == errno.EADDRINUSE:
                    sys.exit(f'端口 {port} 已被占用；请修改 DEV_API_PORT / DEV_WEB_PORT。')
                raise

    # This directory, not the repository root, is the API's working directory.
    # Its .env and database are isolated from existing deployments.
    config = STATE / '.env'
    if not config.exists():
        with open(config, 'x', opener=lambda path, flags: os.open(path, flags, 0o600)) as output:
            output.write('SESSION_SECRET=' + secrets.token_hex(32) + '\n')
            output.write('CRYPTO_SECRET=' + secrets.token_hex(32) + '\n')
    api_env = os.environ.copy()
    api_env.update({
        'HOST': '127.0.0.1', 'PORT': str(api_port),
        'SQL_DSN': '', 'LOG_SQL_DSN': '', 'REDIS_CONN_STRING': '',
        'SQLITE_PATH': str(STATE / 'new-api.db'),
        'NODE_TYPE': 'master', 'MEMORY_CACHE_ENABLED': 'true',
        'SESSION_COOKIE_SECURE': 'false', 'SESSION_COOKIE_TRUSTED_URL': '',
        'FRONTEND_BASE_URL': '', 'SHUTDOWN_TIMEOUT_SECONDS': '5',
    })
    build_env = os.environ.copy()
    # An inherited GOROOT can point at an older SDK than the go command's
    # selected toolchain, making newer standard-library packages unavailable.
    build_env.pop('GOROOT', None)
    build_env.setdefault('GOTOOLCHAIN', 'auto')
    build_env.setdefault('GOSUMDB', 'sum.golang.org')
    build_env.setdefault('GOPATH', str(ROOT / '.cache/go'))
    build_env.setdefault('GOCACHE', str(ROOT / '.cache/go-build'))
    build_env['GOWORK'] = 'off'
    web_env = os.environ.copy()
    web_env['PATH'] = os.pathsep.join([str(Path(bun).parent), str(tools_path), web_env['PATH']])
    web_env['VITE_REACT_APP_SERVER_URL'] = f'http://127.0.0.1:{api_port}'

    # Go embeds dist even when the browser uses Rsbuild. Never replace a build.
    index = ROOT / 'web/dist/index.html'
    if not index.exists():
        index.parent.mkdir(parents=True, exist_ok=True)
        index.write_text('<!doctype html><title>new-api development</title>'
                         '<p>Use the React dev server on port ' + str(web_port) + '</p>\n')

    frontend = backend = building = None
    last = None
    binary = STATE / 'new-api'
    pid_file = STATE / 'launcher.pid'
    pid_file.write_text(str(os.getpid()))
    try:
        frontend = subprocess.Popen(
            [bun, 'run', 'dev', '--host', '127.0.0.1', '--port', str(web_port), '--strict-port'],
            cwd=ROOT / 'web', env=web_env, start_new_session=True,
        )
        print(f'控制台：http://127.0.0.1:{web_port}；后端：http://127.0.0.1:{api_port}', flush=True)
        print('前端保存后热更新；Go/内置插件保存后自动编译重启；Ctrl+C 停止。', flush=True)
        while True:
            if frontend.poll() is not None:
                sys.exit(f'前端进程已退出：{frontend.returncode}')
            current = source_version()
            if building is None and current != last:
                # Snapshot before building so edits made during compilation get rebuilt.
                last = current
                print('[dev] compiling Go backend...', flush=True)
                building = subprocess.Popen(
                    ['go', 'build', '-o', str(binary) + '.next', '.'],
                    cwd=ROOT, env=build_env, start_new_session=True,
                )
            if building is not None and building.poll() is not None:
                success = building.returncode == 0
                building = None
                if success:
                    stop(backend)
                    Path(str(binary) + '.next').replace(binary)
                    backend = subprocess.Popen(
                        [str(binary)], cwd=STATE, env=api_env, start_new_session=True,
                    )
                    print('[dev] API process started; waiting for startup logs.', flush=True)
                else:
                    print('[dev] 编译失败，保留已有服务；修正并保存后会重新编译。', flush=True)
            if backend is not None and backend.poll() is not None:
                print(f'[dev] API exited ({backend.returncode}); 保存 Go 文件后重试，或修正配置后重新运行脚本。', flush=True)
                backend = None
            time.sleep(1)
    except KeyboardInterrupt:
        print('\n[dev] stopping...', flush=True)
    finally:
        stop(building)
        stop(frontend)
        stop(backend)
        pid_file.unlink(missing_ok=True)


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, lambda _signum, _frame: sys.exit(0))
    main()
