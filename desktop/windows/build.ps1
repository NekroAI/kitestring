param([string]$Cache = "$PSScriptRoot\..\.local\windows")
$ErrorActionPreference = "Stop"
$Cache = [IO.Path]::GetFullPath($Cache)
New-Item -ItemType Directory -Path $Cache, "$PSScriptRoot\..\dist" -Force | Out-Null
$electron = Join-Path $Cache "electron.zip"
$nsis = Join-Path $Cache "nsis.7z"
if (!(Test-Path $electron)) {
  curl.exe --retry 3 -fsSL https://github.com/electron/electron/releases/download/v44.7.0/electron-v44.7.0-win32-x64.zip -o $electron
}
if (!(Test-Path $nsis)) {
  curl.exe --retry 3 -fsSL https://github.com/electron-userland/electron-builder-binaries/releases/download/nsis-3.0.4.1/nsis-3.0.4.1.7z -o $nsis
}
if ((Get-FileHash $nsis).Hash -ne '9877DF902530F96357D13A7A31AE2B9DF67F48B11FFC9A1700A7C961574EC5FA') { throw 'NSIS digest mismatch' }
$compiler = Join-Path $Cache 'nsis'
New-Item -ItemType Directory -Path $compiler -Force | Out-Null
tar.exe -xf $nsis -C $compiler
if ($LASTEXITCODE) { throw 'NSIS extraction failed' }
node "$PSScriptRoot\package.mjs" $electron
if ($LASTEXITCODE) { throw 'Windows packaging failed' }
$version = Get-Content "$PSScriptRoot\..\.local\windows\version.txt"
& "$compiler\Bin\makensis.exe" /V2 /INPUTCHARSET UTF8 "/DVERSION=$version" "$PSScriptRoot\installer.nsi"
if ($LASTEXITCODE) { throw 'Installer build failed' }
