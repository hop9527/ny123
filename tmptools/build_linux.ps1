$ErrorActionPreference = 'Stop'
$repo = 'D:\wwwroot\www.xiao.com\shabi'
$out  = 'D:\wwwroot\ny\tmptools\shabi-linux-amd64'
$log  = 'D:\wwwroot\ny\tmptools\build.log'
"start $(Get-Date -Format o)" | Set-Content $log
Push-Location $repo
try {
  $env:GOOS = 'windows'
  $env:GOARCH = 'amd64'
  $V = (& go run ./cmd/internal/update_version 2>&1 | Select-Object -Last 1)
  "version=$V" | Add-Content $log
  $E = (& go run ./cmd/internal/read_expired -config ./config.yaml 2>&1 | Select-Object -Last 1)
  "expired=$E" | Add-Content $log
  $env:GOOS = 'linux'
  $env:GOARCH = 'amd64'
  $env:CGO_ENABLED = '0'
  $ld = "-X github.com/sagernet/sing-box/constant.Version=$V -X github.com/sagernet/sing-box/cmd/internal/expirycheck.ExpirationUnix=$E -s -w -buildid="
  & go build -trimpath -tags 'with_quic,with_ssobfs,with_acme' -ldflags $ld -o $out ./cmd/sing-box 2>&1 | Add-Content $log
  "exit=$LASTEXITCODE" | Add-Content $log
} catch {
  "ERROR: $_" | Add-Content $log
} finally {
  Pop-Location
  if (Test-Path $out) { "size=$((Get-Item $out).Length)" | Add-Content $log }
  "done $(Get-Date -Format o)" | Add-Content $log
}
