@echo off
chcp 65001 >nul
rem NanJ-Sync ワンコマンドセットアップ (Windows)
rem
rem やること:
rem   1. Docker が入っとるか・動いとるか確認する（無かったらダウンロードページを開く）
rem   2. .env が無ければ .env.example から作って、ID/パスワードを聞く
rem   3. docker compose up -d --build で起動する
rem   4. 起きるまで待って、ChMate の接続先と WebUI の URL を表示して、ブラウザで WebUI を開く
rem
rem 使い方: production フォルダで setup.bat をダブルクリックする
rem .env が既にある場合は、ID/パスワードは上書きせえへん。
rem 空か .env.example と同じ値のままのときだけ聞き直す。
rem このファイルは UTF-8 (BOM 無し) で保存し、先頭で chcp 65001 を実行する。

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

rem --- 2. .env の準備（入力・検証・書き込みは cmd.exe の %VAR% 展開を避けて PowerShell 内で完結） ---
if not exist ".env" (
  if not exist ".env.example" (
    echo .env.example が見つからへんかったわ。このスクリプトは production フォルダで走らせること（.env.example と同じフォルダや）。
    goto :fail
  )
  copy /y ".env.example" ".env" >nul
  echo .env を作ったで（.env.example からコピーした）。
)

powershell -NoProfile -Command ^
  "$ErrorActionPreference='Stop';" ^
  "$f=(Resolve-Path '.env').Path; $tf=(Resolve-Path '.env.example').Path;" ^
  "$e=[System.IO.File]::ReadAllLines($f); $t=[System.IO.File]::ReadAllLines($tf);" ^
  "$gv={ param($lines,$k) foreach($l in $lines){ if($l.StartsWith($k+'=')){ return $l.Substring($k.Length+1).Trim([char]13) } }; return '' };" ^
  "$sq=[char]39;" ^
  "$fmt={ param($v) if($v -match '[\s\x22#$\\]'){ $sq + $v + $sq } else { $v } };" ^
  "$curU=& $gv $e 'MONASYNC_USER'; $curP=& $gv $e 'MONASYNC_PASSWORD';" ^
  "$tplU=& $gv $t 'MONASYNC_USER'; $tplP=& $gv $t 'MONASYNC_PASSWORD';" ^
  "$needU=[string]::IsNullOrEmpty($curU) -or ($curU -eq $tplU);" ^
  "$needP=[string]::IsNullOrEmpty($curP) -or ($curP -eq $tplP);" ^
  "if(-not ($needU -or $needP)){ exit 0 };" ^
  "Write-Host ''; Write-Host 'サーバーと ChMate で使う ID とパスワードを決めるで。'; Write-Host '本家 Sync2ch のパスワードとは別の、新しいものにすること。';" ^
  "$newU=$null; $newP=$null;" ^
  "if($needU){ while($true){ $u=Read-Host 'ID (英数字と _ - のみ、32文字まで、先頭は英数字)'; if($u -match '^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$'){ $newU=$u; break }; Write-Host 'その ID は使えへんわ。英数字と _ - のみ、32文字まで、先頭は英数字で決め直してな。' } };" ^
  "if($needP){ while($true){ $sp=Read-Host -AsSecureString 'パスワード (入力しても画面には出えへん)'; $bstr=[System.Runtime.InteropServices.Marshal]::SecureStringToBSTR($sp); try{ $p=[System.Runtime.InteropServices.Marshal]::PtrToStringAuto($bstr) } finally { [System.Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }; if([string]::IsNullOrEmpty($p)){ Write-Host 'パスワードが空やとあかんわ。もう一回入れてな。'; continue }; if($p.Contains([string]$sq)){ Write-Host 'シングルクォートは .env 形式で安全に扱えへんため使えへんわ。別のパスワードを入れてな。'; continue }; $newP=$p; break } };" ^
  "$out=@(); $hasU=$false; $hasP=$false;" ^
  "foreach($l in $e){" ^
  "  if($l.StartsWith('MONASYNC_USER=')){ if(-not [string]::IsNullOrEmpty($newU)){ $out+='MONASYNC_USER=' + (& $fmt $newU) } else { $out+=$l }; $hasU=$true }" ^
  "  elseif($l.StartsWith('MONASYNC_PASSWORD=')){ if(-not [string]::IsNullOrEmpty($newP)){ $out+='MONASYNC_PASSWORD=' + (& $fmt $newP) } else { $out+=$l }; $hasP=$true }" ^
  "  else { $out+=$l }" ^
  "};" ^
  "if((-not [string]::IsNullOrEmpty($newU)) -and (-not $hasU)){ $out+='MONASYNC_USER=' + (& $fmt $newU) };" ^
  "if((-not [string]::IsNullOrEmpty($newP)) -and (-not $hasP)){ $out+='MONASYNC_PASSWORD=' + (& $fmt $newP) };" ^
  "$nl=[char]10; [System.IO.File]::WriteAllText($f, (($out -join $nl) + $nl), (New-Object System.Text.UTF8Encoding($false)));" ^
  "Write-Host 'ID とパスワードを .env に書いたで。'"
if errorlevel 1 (
  echo .env への書き込みに失敗したわ。手で .env を確認してな。
  goto :fail
)

rem --- 3. 起動 ---
echo.
echo サーバーを起動するで（初回は Go のビルドが走るから数分かかる）。
docker compose up -d --build
if errorlevel 1 (
  echo 起動に失敗したわ。上のエラーを確認してな。
  goto :fail
)

rem --- 4. 起きるまで待つ（BIND_IP 設定時はそのアドレスへ問い合わせる） ---
echo 起動を待っとるで…
powershell -NoProfile -Command ^
  "$f=(Resolve-Path '.env').Path; $bind='';" ^
  "foreach($l in [System.IO.File]::ReadAllLines($f)){ if($l.StartsWith('BIND_IP=')){ $bind=$l.Substring(8).Trim([char]13,[char]32,[char]34,[char]39); break } };" ^
  "$hostIp=if(-not [string]::IsNullOrEmpty($bind) -and $bind -ne '0.0.0.0'){ $bind } else { '127.0.0.1' };" ^
  "$url='http://' + $hostIp + ':8081/healthz';" ^
  "$ok=$false; for($i=0;$i -lt 45;$i++){ try{ $r=Invoke-WebRequest -UseBasicParsing -Uri $url -TimeoutSec 2; if($r.StatusCode -eq 200){ $ok=$true; break } }catch{} Start-Sleep -Seconds 2 };" ^
  "if($ok){ exit 0 } else { exit 1 }"
if errorlevel 1 (
  echo サーバーが起きてこへんかったわ。ログを見てな: docker logs nanjsync
  for /f "delims=" %%V in ('docker inspect nanjsync --format "{{range .Mounts}}{{if eq .Destination `/work/data`}}{{.Name}}{{end}}{{end}}" 2^>nul') do (
    if not "%%V"=="" (
      echo （旧バージョンからの移行で permission denied 等が出とる場合は、以下で所有者を 10001:10001 に直してから再実行してな）
      echo   docker run --rm -v %%V:/work/data alpine:3.21 chown -R 10001:10001 /work/data
    )
  )
  goto :fail
)

rem --- 5. 接続先の表示 ---
set "LAN_IP="
for /f "delims=" %%I in ('powershell -NoProfile -Command "$f=(Resolve-Path '.env').Path; $bind=''; foreach($l in [System.IO.File]::ReadAllLines($f)){ if($l.StartsWith('BIND_IP=')){ $bind=$l.Substring(8).Trim([char]13,[char]32,[char]34,[char]39); break } }; if(-not [string]::IsNullOrEmpty($bind) -and $bind -ne '0.0.0.0'){ $bind } else { $idx=(Get-NetRoute -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue | Sort-Object RouteMetric | Select-Object -First 1).InterfaceIndex; if($idx){ (Get-NetIPAddress -InterfaceIndex $idx -AddressFamily IPv4 -ErrorAction SilentlyContinue | Select-Object -First 1 -ExpandProperty IPAddress) } }"') do set "LAN_IP=%%I"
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

:fail
echo.
pause
exit /b 1
