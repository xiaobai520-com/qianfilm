#!/bin/bash
# 属主隔离专项自检：验证 A 用户无法读写 B 用户的项目。
# 与 smoke_local.sh 分开，避免单测逻辑被 set -u 影响。
set -u
cd "$(dirname "$0")/.." || exit 1

PORT=${PORT:-8080}
export APP_ENV=local PORT
export MYSQL_DSN=${MYSQL_DSN:-"root:123456@tcp(127.0.0.1:3306)/qianfilm"}
export REDIS_ADDR=${REDIS_ADDR:-""}
export JWT_SECRET=${JWT_SECRET:-"local-dev-secret"}
export GIN_MODE=release

BASE="http://127.0.0.1:${PORT}"
CURL="curl -s --noproxy localhost,127.0.0.1,::1"
PASS=0
FAIL=0
ok()  { echo "  [PASS] $1"; PASS=$((PASS+1)); }
bad() { echo "  [FAIL] $1"; echo "         实际: $2"; FAIL=$((FAIL+1)); }
check() { case "$2" in *"$3"*) ok "$1" ;; *) bad "$1" "$2" ;; esac; }

echo "编译服务..."
# 必须每次重新编译，否则测试跑的是上一版二进制，改动根本不会生效
go build -o qianfilm-api.exe ./cmd/api || { echo "编译失败"; exit 1; }
echo

echo "启动服务 (端口 $PORT)..."
./qianfilm-api.exe > /tmp/owner_server.log 2>&1 &
SERVER_PID=$!
trap 'kill $SERVER_PID 2>/dev/null' EXIT

READY=0
for i in $(seq 1 40); do
  if $CURL --connect-timeout 2 "$BASE/health" | grep -q '"ok":true'; then READY=1; break; fi
  sleep 0.5
done
if [ "$READY" != "1" ]; then
  echo "服务启动失败："; cat /tmp/owner_server.log; exit 1
fi
echo "服务已就绪"
echo

SUFFIX=$RANDOM$RANDOM
A_JAR=/tmp/owner_a.jar
B_JAR=/tmp/owner_b.jar
rm -f "$A_JAR" "$B_JAR"

echo "1) 建立两个独立会话"
A_REG=$($CURL -c "$A_JAR" -X POST "$BASE/api/auth/register" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"alice$SUFFIX\",\"password\":\"alice-pass-1234\"}")
A_CSRF=$(printf '%s' "$A_REG" | sed -n 's/.*"csrf":"\([^"]*\)".*/\1/p')
check "用户 A 注册成功并拿到 csrf" "$A_CSRF" ""

B_REG=$($CURL -c "$B_JAR" -X POST "$BASE/api/auth/register" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"bob$SUFFIX\",\"password\":\"bob-pass-123456\"}")
B_CSRF=$(printf '%s' "$B_REG" | sed -n 's/.*"csrf":"\([^"]*\)".*/\1/p')
check "用户 B 注册成功并拿到 csrf" "$B_CSRF" ""

A_ME=$($CURL -b "$A_JAR" "$BASE/api/auth/session")
B_ME=$($CURL -b "$B_JAR" "$BASE/api/auth/session")
check "A 的会话是 alice" "$A_ME" "alice$SUFFIX"
check "B 的会话是 bob" "$B_ME" "bob$SUFFIX"
echo

echo "2) A 创建项目"
CREATED=$($CURL -b "$A_JAR" -X POST "$BASE/api/projects" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $A_CSRF" \
  -d '{"title":"A 的私有项目","prompt":"测试隔离","ratio":"16:9"}')
PID=$(printf '%s' "$CREATED" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
check "创建成功并返回 id" "$PID" ""
echo

echo "3) B 尝试访问 A 的项目"
check "B 读取 A 项目 → 404" "$($CURL -b "$B_JAR" -w '|%{http_code}' "$BASE/api/projects/$PID")" "|404"
check "B 修改 A 项目 → 404" "$($CURL -b "$B_JAR" -w '|%{http_code}' -X PATCH "$BASE/api/projects/$PID" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $B_CSRF" \
  -d '{"revision":1,"patch":{"title":"被越权改了"}}')" "|404"
check "B 归档 A 项目 → 404" "$($CURL -b "$B_JAR" -w '|%{http_code}' -X POST "$BASE/api/projects/$PID/archive" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $B_CSRF" \
  -d '{"archived":true,"revision":1}')" "|404"
check "B 查看 A 项目历史 → 404" "$($CURL -b "$B_JAR" -w '|%{http_code}' "$BASE/api/projects/$PID/history")" "|404"
echo

echo "4) B 的项目列表不含 A 的项目"
B_LIST=$($CURL -b "$B_JAR" "$BASE/api/projects?view=summary")
case "$B_LIST" in
  *"$PID"*) bad "B 列表中出现了 A 的项目" "$B_LIST" ;;
  *) ok "B 列表已隔离" ;;
esac
echo

echo "5) 确认 A 的项目未被篡改"
A_PROJ=$($CURL -b "$A_JAR" "$BASE/api/projects/$PID")
check "标题仍是原值" "$A_PROJ" '"title":"A 的私有项目"'
check "revision 仍为 1" "$A_PROJ" '"revision":1'
echo

echo "=============================="
printf "  通过 %d 项，失败 %d 项\n" "$PASS" "$FAIL"
echo "=============================="
[ "$FAIL" -eq 0 ]
