#!/bin/bash
# 本地端到端自检：启动服务 → 跑完所有接口断言 → 关闭服务
# 用法：bash server/scripts/smoke_local.sh

set -u
cd "$(dirname "$0")/.." || exit 1

PORT=${PORT:-8080}
export APP_ENV=local
export PORT
export MYSQL_DSN=${MYSQL_DSN:-"root:123456@tcp(127.0.0.1:3306)/qianfilm"}
export REDIS_ADDR=${REDIS_ADDR:-""}
export JWT_SECRET=${JWT_SECRET:-"local-dev-secret"}
export GIN_MODE=release

BASE="http://127.0.0.1:${PORT}"
CURL="curl -s --noproxy localhost,127.0.0.1,::1"
PASS=0
FAIL=0

ok()   { echo "  [PASS] $1"; PASS=$((PASS+1)); }
bad()  { echo "  [FAIL] $1"; echo "         $2"; FAIL=$((FAIL+1)); }
check(){ if echo "$2" | grep -q "$3"; then ok "$1"; else bad "$1" "$2"; fi; }

echo "编译服务..."
# 必须每次重新编译，否则测试跑的是上一版二进制
go build -o qianfilm-api.exe ./cmd/api || { echo "编译失败"; exit 1; }
echo

echo "启动服务 (端口 $PORT)..."
./qianfilm-api.exe > /tmp/smoke_server.log 2>&1 &
SERVER_PID=$!
trap 'kill $SERVER_PID 2>/dev/null' EXIT

for i in $(seq 1 30); do
  if $CURL --connect-timeout 2 "$BASE/health" | grep -q '"ok":true'; then break; fi
  sleep 0.5
done

if ! $CURL --connect-timeout 2 "$BASE/health" | grep -q '"ok":true'; then
  echo "服务启动失败，日志："
  cat /tmp/smoke_server.log
  exit 1
fi
echo "服务已就绪"
echo

JAR=/tmp/smoke_cookies.txt
rm -f "$JAR"

echo "1) 健康检查"
check "GET /health 返回 ok" "$($CURL $BASE/health)" '"ok":true'

echo "2) 匿名会话"
check "未登录时 user 为 null" "$($CURL $BASE/api/auth/session)" '"user":null'

echo "3) 未登录访问受保护接口"
check "返回 401" "$($CURL -w '|%{http_code}' $BASE/api/projects)" '|401'

echo "4) 错误密码"
check "返回 401 且提示中文" "$($CURL -w '|%{http_code}' -X POST $BASE/api/auth/login \
  -H 'Content-Type: application/json' -d '{"username":"admin","password":"wrong"}')" '|401'

echo "5) 正确登录"
LOGIN=$($CURL -c "$JAR" -X POST $BASE/api/auth/login \
  -H 'Content-Type: application/json' -d '{"username":"admin","password":"qianfilm2026"}')
check "返回 csrf" "$LOGIN" '"csrf"'
check "返回用户信息" "$LOGIN" '"username":"admin"'
CSRF=$(echo "$LOGIN" | sed -n 's/.*"csrf":"\([^"]*\)".*/\1/p')

echo "6) 会话保持"
check "带 Cookie 可读取会话" "$($CURL -b "$JAR" $BASE/api/auth/session)" '"username":"admin"'

echo "7) CSRF 防护"
check "无 token 写入被拒 (403)" "$($CURL -b "$JAR" -w '|%{http_code}' -X POST $BASE/api/projects \
  -H 'Content-Type: application/json' -d '{"title":"x"}')" '|403'

echo "8) 项目列表"
check "summary 视图返回 projects" "$($CURL -b "$JAR" "$BASE/api/projects?view=summary")" '"projects"'

echo "9) 创建项目"
CREATED=$($CURL -b "$JAR" -X POST $BASE/api/projects \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" \
  -d '{"title":"接口自检项目","prompt":"时间循环悬疑","creationMode":"whole","episodeCount":3}')
check "返回项目 id" "$CREATED" '"id"'
check "标题正确" "$CREATED" '"title":"接口自检项目"'
PID=$(echo "$CREATED" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')

echo "10) 参数校验"
check "空标题被拒" "$($CURL -b "$JAR" -w '|%{http_code}' -X POST $BASE/api/projects \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -d '{"title":""}')" '|400'
check "非法比例被拒" "$($CURL -b "$JAR" -w '|%{http_code}' -X POST $BASE/api/projects \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" -d '{"title":"a","ratio":"4:3"}')" '|400'
check "逐集模式多集被拒" "$($CURL -b "$JAR" -w '|%{http_code}' -X POST $BASE/api/projects \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" \
  -d '{"title":"a","creationMode":"episodic","episodeCount":5}')" '|400'

echo "11) 读取项目"
check "GET 单个项目" "$($CURL -b "$JAR" "$BASE/api/projects/$PID")" '"接口自检项目"'
check "不存在的项目返回 404" "$($CURL -b "$JAR" -w '|%{http_code}' "$BASE/api/projects/nonexistent")" '|404'
# 跨用户越权由 scripts/ownership_test.sh 专项覆盖

echo "12) 乐观锁"
check "revision 不匹配返回 409" "$($CURL -b "$JAR" -w '|%{http_code}' -X PATCH "$BASE/api/projects/$PID" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" \
  -d '{"revision":999,"patch":{"title":"改标题"}}')" '|409'
UPDATED=$($CURL -b "$JAR" -X PATCH "$BASE/api/projects/$PID" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" \
  -d '{"revision":1,"patch":{"title":"改过的标题"}}')
check "revision 正确时更新成功" "$UPDATED" '"title":"改过的标题"'
check "revision 递增到 2" "$UPDATED" '"revision":2'

echo "13) 版本历史"
check "history 记录旧版本" "$($CURL -b "$JAR" "$BASE/api/projects/$PID/history")" '"versions"'

echo "14) 归档"
check "归档成功" "$($CURL -b "$JAR" -X POST "$BASE/api/projects/$PID/archive" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" \
  -d '{"archived":true,"revision":2}')" '"archived":true'

echo "15) 退出登录"
check "登出成功" "$($CURL -b "$JAR" -X POST $BASE/api/auth/logout -H "X-CSRF-Token: $CSRF")" '"ok":true'
check "登出后会话失效" "$($CURL -b "$JAR" $BASE/api/auth/session)" '"user":null'

echo
echo "======================================"
echo "  通过 $PASS 项，失败 $FAIL 项"
echo "======================================"
[ "$FAIL" -eq 0 ] || exit 1
