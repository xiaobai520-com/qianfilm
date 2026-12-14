#!/bin/bash
# 前后端联调自检：同时起 Go 后端 + Vite 开发服务器，
# 全程走 Vite 代理（模拟浏览器真实请求路径），验证 Cookie / CSRF 在代理下不丢。
set -u
cd "$(dirname "$0")/.." || exit 1
ROOT=$(pwd)
WEB="$ROOT/../web"

export APP_ENV=local
export PORT=${API_PORT:-8080}
export MYSQL_DSN=${MYSQL_DSN:-"root:123456@tcp(127.0.0.1:3306)/qianfilm"}
export REDIS_ADDR=${REDIS_ADDR:-""}
export JWT_SECRET=${JWT_SECRET:-"local-dev-secret"}
export GIN_MODE=release

WEB_PORT=${WEB_PORT:-5199}
BASE="http://127.0.0.1:${WEB_PORT}"
CURL="curl -s --noproxy localhost,127.0.0.1,::1"
PASS=0
FAIL=0
ok()  { echo "  [PASS] $1"; PASS=$((PASS+1)); }
bad() { echo "  [FAIL] $1"; echo "         实际: $2"; FAIL=$((FAIL+1)); }
check() { case "$2" in *"$3"*) ok "$1" ;; *) bad "$1" "$2" ;; esac; }

PID_API=""
PID_WEB=""
cleanup() {
  # Windows 下 Vite 会派生子进程，kill 父进程不一定带走子进程，用 taskkill 兜底
  [ -n "$PID_WEB" ] && { taskkill //PID "$PID_WEB" //T //F > /dev/null 2>&1 || kill "$PID_WEB" 2>/dev/null; }
  [ -n "$PID_API" ] && { taskkill //PID "$PID_API" //T //F > /dev/null 2>&1 || kill "$PID_API" 2>/dev/null; }
  return 0
}
trap cleanup EXIT
trap 'exit 0' INT TERM

echo "编译后端..."
go build -o qianfilm-api.exe ./cmd/api || { echo "编译失败"; exit 1; }

echo "启动后端 :$PORT ..."
./qianfilm-api.exe > /tmp/e2e_api.log 2>&1 &
PID_API=$!

echo "启动前端 :$WEB_PORT ..."
( cd "$WEB" && node node_modules/vite/bin/vite.js > /tmp/e2e_web.log 2>&1 ) &
PID_WEB=$!

wait_for() {
  for _ in $(seq 1 60); do
    if $CURL --connect-timeout 2 "$1" > /dev/null 2>&1; then return 0; fi
    sleep 0.5
  done
  return 1
}

wait_for "http://127.0.0.1:$PORT/health" || { echo "后端启动失败"; cat /tmp/e2e_api.log; exit 1; }
wait_for "$BASE/" || { echo "前端启动失败"; cat /tmp/e2e_web.log; exit 1; }
echo "两端就绪"
echo

mkdir -p .tmp
JAR=.tmp/e2e_cookies.txt
rm -f "$JAR"
SUFFIX=$RANDOM$RANDOM

echo "1) 前端页面可访问"
check "返回 index.html" "$($CURL "$BASE/")" '<div id="app">'
echo

echo "2) 通过 Vite 代理访问 API"
# Vite 只代理 /api/*，/health 不在代理范围，需直连后端校验
check "后端 /health 直连可达" "$($CURL "http://127.0.0.1:$PORT/health")" '"ok":true'
check "代理下匿名会话返回 200" "$($CURL -w '|%{http_code}' "$BASE/api/auth/session")" '|200'
echo

echo "3) 代理下登录，Cookie 与 CSRF 必须存活"
REG=$($CURL -c "$JAR" -X POST "$BASE/api/auth/register" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"e2e$SUFFIX\",\"password\":\"e2e-pass-123456\"}")
CSRF=$(printf '%s' "$REG" | sed -n 's/.*"csrf":"\([^"]*\)".*/\1/p')
check "注册返回 csrf" "$CSRF" ""
if grep -q qianfilm_session "$JAR" 2>/dev/null; then ok "Cookie 已写入 jar"; else bad "Cookie 已写入 jar" "jar 为空或未生成"; fi
ME=$($CURL -b "$JAR" "$BASE/api/auth/session")
check "会话在代理下保持登录" "$ME" "e2e$SUFFIX"
check "刷新页面能补回 csrf" "$ME" '"csrf":"'
echo

echo "4) 写请求带 CSRF 可成功，不带被拒"
check "无 token 写入被拒" "$($CURL -b "$JAR" -w '|%{http_code}' -X POST "$BASE/api/projects" \
  -H 'Content-Type: application/json' -d '{"title":"x"}')" '|403'

CREATED=$($CURL -b "$JAR" -X POST "$BASE/api/projects" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" \
  -d '{"title":"联调项目","prompt":"验证前后端联通","ratio":"9:16","creationMode":"episodic"}')
PID=$(printf '%s' "$CREATED" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
check "带 token 创建成功" "$PID" ""
echo

echo "5) 项目读写与乐观锁"
check "列表包含新项目" "$($CURL -b "$JAR" "$BASE/api/projects?view=summary")" "$PID"
check "单项目可读" "$($CURL -b "$JAR" "$BASE/api/projects/$PID")" '"title":"联调项目"'

UPD=$($CURL -b "$JAR" -X PATCH "$BASE/api/projects/$PID" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" \
  -d '{"revision":1,"patch":{"outline":"第一幕：雨夜"}}')
check "PATCH 成功并递增 revision" "$UPD" '"revision":2'
check "outline 已写入" "$UPD" '"outline":"第一幕：雨夜"'

check "旧 revision 重放被拒" "$($CURL -b "$JAR" -w '|%{http_code}' -X PATCH "$BASE/api/projects/$PID" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" \
  -d '{"revision":1,"patch":{"outline":"覆盖"}}')" '|409'
echo

echo "6) 前端构建产物存在"
check "dist/index.html" "$(test -f "$WEB/dist/index.html" && echo yes || echo no)" "yes"
echo

echo "=============================="
printf "  通过 %d 项，失败 %d 项\n" "$PASS" "$FAIL"
echo "=============================="
[ "$FAIL" -eq 0 ]
