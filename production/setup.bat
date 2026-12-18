@echo off
rem NanJ-Sync ワンコマンドセットアップ (Windows)
rem
rem やること:
rem   1. Docker が入っとるか・動いとるか確認する（無かったらダウンロードページを開く）
rem   2. .env が無ければ .env.example から作って、ID/パスワードを聞く
rem   3. docker compose up -d --build で起動する
rem   4. 起きるまで待って、ChMate の接続先と WebUI の URL を表示して、ブラウザで WebUI を開く
rem
rem Docker Desktop 自体のインストールはこのスクリプトではやらへん。
rem 入ってへんかったら公式ページから入れてから、もう一回このスクリプトを走らせること。
rem （ダウンロードページはブラウザで開く）
rem   https://www.docker.com/products/docker-desktop/
rem
rem 使い方: production フォルダで setup.bat をダブルクリックする
rem .env が既にある場合は、ID/パスワードは上書きせえへん。
rem 空か .env.example と同じ値のままのときだけ聞き直す。
rem パスワードの入力は画面に表示される (set /p の仕様や)。見られたくなければ
rem .env をテキストエディタで直接書き換えること。
rem このファイルは UTF-8 (BOM 付き) で保存すること。BOM 無しの UTF-8 やと
rem 日本語の表示が文字化けする。

setlocal DisableDelayedExpansion
cd /d "%~dp0"
set "DOCKER_URL=https://www.docker.com/products/docker-desktop/"

rem --- 1. Docker の確認 ---
docker --version >nul 2>&1
if errorlevel 1 goto :no_docker
docker info >nul 2>&1
if errorlevel 1 goto :docker_not_running
docker compose version >nul 2>&1
if errorlevel 1 goto :no_compose
goto :docker_ok

:no_docker
echo Docker が見つからへんかったわ。
echo Docker Desktop を公式ページからインストールしてから、もう一回 setup.bat を走らせてな。
echo   %DOCKER_URL%
echo ダウンロードページをブラウザで開くで。
start "" "%DOCKER_URL%"
goto :fail

:docker_not_running
echo Docker は入っとるけど、デーモンが動いてへんみたいや。Docker Desktop を起動してから、もう一回 setup.bat を走らせてな。
goto :fail

:no_compose
echo docker compose が使えへんかったわ。Docker Desktop を新しいものに更新してから、もう一回 setup.bat を走らせてな。
goto :fail

:docker_ok

rem --- 2. .env の準備 ---
rem .env と .env.example を読んで、聞き直す必要がある項目を PowerShell で調べる。
rem (値に記号が入っとっても壊れへんよう、比較は PowerShell 側でやる)
if not exist ".env" (
  if not exist ".env.example" (
    echo .env.example が見つからへんかったわ。このスクリプトは production フォルダで走らせること（.env.example と同じフォルダや）。
    goto :fail
  )
  copy /y ".env.example" ".env" >nul
  echo .env を作ったで（.env.example からコピーした）。
)
set "NEED_USER="
set "NEED_PASS="
for /f "delims=" %%L in ('powershell -NoProfile -Command "$e=[System.IO.File]::ReadAllLines((Resolve-Path '.env')); $t=[System.IO.File]::ReadAllLines((Resolve-Path '.env.example')); $gv={ param($lines,$k) foreach($l in $lines){ if($l.StartsWith($k+'=')){ return $l.Substring($k.Length+1) } }; return '' }; $u=& $gv $e 'MONASYNC_USER'; $p=& $gv $e 'MONASYNC_PASSWORD'; $tp=& $gv $t 'MONASYNC_PASSWORD'; if([string]::IsNullOrEmpty($u)){ 'NEED_USER' }; if([string]::IsNullOrEmpty($p) -or $p -eq $tp){ 'NEED_PASS' }"') do (
  if "%%L"=="NEED_USER" set "NEED_USER=1"
  if "%%L"=="NEED_PASS" set "NEED_PASS=1"
)

if defined NEED_USER if defined NEED_PASS goto :prompt_intro
if defined NEED_USER goto :prompt_intro
if defined NEED_PASS goto :prompt_intro
goto :env_done

:prompt_intro
echo.
echo サーバーと ChMate で使う ID とパスワードを決めるで。
echo 本家 Sync2ch のパスワードとは別の、新しいものにすること。

if defined NEED_USER call :prompt_user
if defined NEED_PASS call :prompt_pass

rem 聞いた値だけ .env に書き込む (それ以外は PowerShell 側でそのまま残す)。
rem 値は環境変数で渡す (コマンド文字列に直書きすると記号で壊れるため)。
if defined NEED_USER set "SETUP_USER=%NEW_USER%"
if defined NEED_PASS set "SETUP_PASS=%NEW_PASS%"
powershell -NoProfile -Command "$u=$env:SETUP_USER; $p=$env:SETUP_PASS; $f=(Resolve-Path '.env').Path; $lines=[System.IO.File]::ReadAllLines($f); $out=@(); $hasU=$false; $hasP=$false; foreach($l in $lines){ if($l.StartsWith('MONASYNC_USER=')){ if($u -ne ''){ $out+='MONASYNC_USER='+$u } else { $out+=$l }; $hasU=$true } elseif($l.StartsWith('MONASYNC_PASSWORD=')){ if($p -ne ''){ $out+='MONASYNC_PASSWORD='+$p } else { $out+=$l }; $hasP=$true } else { $out+=$l } }; if($u -ne '' -and -not $hasU){ $out+='MONASYNC_USER='+$u }; if($p -ne '' -and -not $hasP){ $out+='MONASYNC_PASSWORD='+$p }; $nl=[char]10; [System.IO.File]::WriteAllText($f, (($out -join $nl) + $nl), (New-Object System.Text.UTF8Encoding($false)))"
if errorlevel 1 (
  echo .env への書き込みに失敗したわ。手で .env を確認してな。
  goto :fail
)
set "SETUP_USER="
set "SETUP_PASS="
echo ID とパスワードを .env に書いたで。

:env_done

rem --- 3. 起動 ---
echo.
echo サーバーを起動するで（初回は Go のビルドが走るから数分かかる）。
docker compose up -d --build
if errorlevel 1 (
  echo 起動に失敗したわ。上のエラーを確認してな。
  goto :fail
)

rem --- 4. 起きるまで待つ ---
echo 起動を待っとるで…
powershell -NoProfile -Command "$ok=$false; for($i=0;$i -lt 45;$i++){ try{ $r=Invoke-WebRequest -UseBasicParsing -Uri 'http://127.0.0.1:8081/healthz' -TimeoutSec 2; if($r.StatusCode -eq 200){ $ok=$true; break } }catch{} Start-Sleep -Seconds 2 }; if($ok){ exit 0 } else { exit 1 }"
if errorlevel 1 (
  echo サーバーが起きてこへんかったわ。ログを見てな: docker logs nanjsync
  goto :fail
)

rem --- 5. 接続先の表示 ---
rem 既定ルートのインターフェースの IPv4 を取る (Docker の仮想アダプターを避けるため)。
rem 取れへんかったら localhost にする。
set "LAN_IP="
for /f "delims=" %%I in ('powershell -NoProfile -Command "$idx=(Get-NetRoute -DestinationPrefix '0.0.0.0/0' ^| Sort-Object RouteMetric ^| Select-Object -First 1).InterfaceIndex; (Get-NetIPAddress -InterfaceIndex $idx -AddressFamily IPv4 -ErrorAction SilentlyContinue ^| Select-Object -First 1 -ExpandProperty IPAddress)"') do set "LAN_IP=%%I"
if not defined LAN_IP set "LAN_IP=localhost"

echo.
echo 起動したで。ここから使えるわ。
echo.
echo   WebUI（管理画面）: http://%LAN_IP%:8081/
echo   ChMate の Sync2ch 設定:
echo     サーバー URL: http://%LAN_IP%:8081/api/sync
echo     ID / パスワード: .env に書いたもの
if "%LAN_IP%"=="localhost" echo   （LAN の IP が取れへんかったから localhost で表示しとる。スマホの ChMate から繋ぐときは、このマシンの LAN の IP アドレスに置き換えてな）
echo   注意: 接続先は必ず /api/sync を使うこと。/api/sync3 は ChMate が
echo   取り込めへん（お気に入りが全消えする）。
echo.
echo 次にやること:
echo   1. 接続先を変える前に、使う全端末で ChMate のバックアップを取ること。
echo      （この手順は省略禁止や）
echo   2. まず1台の ChMate だけ接続先を変えて、同期を2回する。
echo      お気に入りが消えてへんことを確認してから、他の端末を繋ぐこと。
echo   3. 止めるときは docker compose stop、もう一回起動するときは
echo      docker compose up -d（この setup.bat をもう一回走らせてもええ）。
echo.
echo ブラウザで WebUI を開くで。
start "" "http://%LAN_IP%:8081/"
pause
exit /b 0

rem --- 入力のサブルーチン ---
:prompt_user
set "NEW_USER="
set /p "NEW_USER=ID (英数字と _ - のみ、32文字まで、先頭は英数字): "
if not defined NEW_USER goto :prompt_user_retry
set "CHECK_USER=%NEW_USER%"
powershell -NoProfile -Command "if($env:CHECK_USER -match '^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$'){ exit 0 } else { exit 1 }"
if errorlevel 1 goto :prompt_user_retry
set "CHECK_USER="
exit /b 0
:prompt_user_retry
echo その ID は使えへんわ。英数字と _ - のみ、32文字まで、先頭は英数字で決め直してな。
goto :prompt_user

:prompt_pass
set "NEW_PASS="
set /p "NEW_PASS=パスワード (入力した文字は画面に出るで): "
if not defined NEW_PASS (
  echo パスワードが空やとあかんわ。もう一回入れてな。
  goto :prompt_pass
)
exit /b 0

:fail
echo.
pause
exit /b 1
