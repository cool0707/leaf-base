# 配布する実行ファイルを、空のフォルダーに置いてダブルクリックしたときと同じ形で起動し、初期設定まで進める。
param([Parameter(Mandatory)][string]$Exe)
$ErrorActionPreference = 'Stop'

$dir = Join-Path $env:SystemDrive "leaf-smoke-$PID"
New-Item -ItemType Directory $dir | Out-Null
Copy-Item $Exe "$dir\leaf-base.exe"
$started = @()

function Check($ok, $what) {
  if (-not $ok) {
    Get-Content "$dir\data\logs\*.log" -ErrorAction SilentlyContinue | Where-Object { $_ -notmatch 'token=' } | Write-Host
    throw "NG $what"
  }
  Write-Host "OK $what"
}
function Launch {
  # 新しいコンソールで、引数なしで起動する。作業フォルダーはわざと別の場所にする
  $p = Start-Process "$dir\leaf-base.exe" -WorkingDirectory $env:SystemRoot -PassThru
  $script:started += $p
  $p
}
function Address {
  foreach ($i in 1..100) {
    $a = Get-Content "$dir\data\address" -Raw -ErrorAction SilentlyContinue
    if ($a) { return [uri]$a.Trim() }
    Start-Sleep -Milliseconds 200
  }
  Check $false '起動してアドレスを記録する'
}
function Reach($hostname, $port) {
  try { (Invoke-WebRequest "http://${hostname}:$port/healthz" -TimeoutSec 5 -DisableKeepAlive).StatusCode -eq 200 } catch { $false }
}
function Stop-Leaf($p) {
  Stop-Process -Id $p.Id -Force
  $p.WaitForExit()
  Remove-Item "$dir\data\address" -ErrorAction SilentlyContinue # 強制終了では残る
}
function Occupy($address, $port) {
  $l = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Parse($address), $port)
  $l.Start()
  $l
}

try {
  # 仮想アダプター(DockerやWSL)ではなく、外への経路があるもの
  $route = Get-NetRoute -DestinationPrefix '0.0.0.0/0' | Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1
  $lan = (Get-NetIPAddress -AddressFamily IPv4 -InterfaceIndex $route.InterfaceIndex | Select-Object -First 1).IPAddress
  Write-Host "このパソコンのアドレス: $lan (全体: $((Get-NetIPAddress -AddressFamily IPv4).IPAddress -join ', '))"

  $busy = Occupy '0.0.0.0' 8080
  $p = Launch
  $url = Address
  Check ($url.Port -ne 8080) "8080が使われていれば別の番号にする ($($url.Port))"
  Check (Test-Path "$dir\data\core.db") '実行ファイルの隣に data を作る'
  Check ($url.Fragment -match '^#/setup/\w+$') 'トークン付きのアドレスを開く'
  Stop-Leaf $p
  $busy.Stop()

  $p = Launch
  $url = Address
  $port = $url.Port
  Check ($port -eq 8080) '空いていれば8080を使う'
  Check (Reach 'localhost' $port) 'このパソコンから開ける'
  Check (-not (Reach $lan $port)) '初期設定が終わるまで、ほかのパソコンからは開けない'

  $base = "http://localhost:$port"
  $token = $url.Fragment -replace '^#/setup/', ''
  $user = @{ token = $token; email = 'admin@example.com'; displayName = 'admin'; password = 'correct horse battery' } | ConvertTo-Json
  Invoke-RestMethod "$base/api/setup" -Method Post -Body $user -ContentType 'application/json' | Out-Null
  Invoke-RestMethod "$base/api/login" -Method Post -Body $user -ContentType 'application/json' -SessionVariable session | Out-Null
  $info = Invoke-RestMethod "$base/api/admin/server" -Method Put -Body "{`"port`":$port,`"lan`":true}" -ContentType 'application/json' -WebSession $session
  Check ($info.lan -and $info.urls -contains "http://${lan}:$port") "同じ番号のまま公開し、伝えるアドレスを出す ($($info.urls -join ', '))"
  Check (Reach $lan $port) '再起動なしで、ほかのパソコンから開ける'

  $second = Launch
  Check ($second.WaitForExit(15000) -and $second.ExitCode -eq 0) '2回目の起動は、動いている方を開いて終わる'
  Check (Reach 'localhost' $port) '動いている方はそのまま'
  Stop-Leaf $p

  $busy = Occupy '127.0.0.1' $port
  $p = Launch
  Check ((Address).Port -ne $port) '設定後に塞がった場合も、別の番号にする'
  Stop-Leaf $p
  $busy.Stop()
  $p = Launch
  Check ((Address).Port -eq $port) '空けば元の番号に戻る'

  # ZIPの中から直接開くと、エクスプローラーは一時フォルダーに展開して起動する
  $zip = Join-Path ([IO.Path]::GetTempPath()) "Temp1_leaf-$PID.zip"
  New-Item -ItemType Directory $zip | Out-Null
  Copy-Item $Exe "$zip\leaf-base.exe"
  $z = Start-Process "$zip\leaf-base.exe" -PassThru
  $started += $z
  Check (-not $z.WaitForExit(4000)) 'ZIPの中からは、理由を表示したまま待つ'
  Check (-not (Test-Path "$zip\data")) 'ZIPの中にはデータを作らない'
} finally {
  $started | Where-Object { -not $_.HasExited } | Stop-Process -Force
}
