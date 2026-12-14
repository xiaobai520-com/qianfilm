@echo off
REM 前后端本地启动（Windows）。双击或 cmd 运行均可。
REM 后端 :8080  前端 :5199
setlocal
cd /d "%~dp0.."

if "%APP_ENV%"=="" set APP_ENV=local
if "%PORT%"=="" set PORT=8080
if "%MYSQL_DSN%"=="" set MYSQL_DSN=root:123456@tcp(127.0.0.1:3306)/qianfilm
if "%JWT_SECRET%"=="" set JWT_SECRET=local-dev-secret
if "%GIN_MODE%"=="" set GIN_MODE=release

echo [1/3] 编译后端...
go build -o qianfilm-api.exe ./cmd/api || goto :fail

echo [2/3] 启动后端 http://127.0.0.1:%PORT%
start "qianfilm-api" cmd /c "qianfilm-api.exe"

echo [3/3] 启动前端 http://127.0.0.1:5199
start "qianfilm-web" cmd /c "cd /d ..\web && npm run dev -- --port 5199 --strictPort"

echo.
echo 已启动。浏览器打开 http://127.0.0.1:5199
echo 关闭两个新开窗口即可停止服务。
goto :eof

:fail
echo 编译失败，请检查 Go 环境。
exit /b 1
