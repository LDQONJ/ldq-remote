<#
.SYNOPSIS
    LDQ Remote 统一构建脚本：从根目录 VERSION 读取版本号，所有最终发行产物统一输出至仓库根目录 dist/，中间构建与暂存文件落盘至 build/。
.EXAMPLE
    .\tools\build.ps1
    .\tools\build.ps1 -Target windows-amd64
    .\tools\build.ps1 -Target windows-arm64
    .\tools\build.ps1 -Target linux-amd64
    .\tools\build.ps1 -Target linux-arm64
    .\tools\build.ps1 -Target linux-desktop-amd64
    .\tools\build.ps1 -Target android-arm64 -AndroidVariant release
    .\tools\build.ps1 -Target p2p-probe
#>
param(
    [ValidateSet("all", "windows-amd64", "windows-arm64", "linux-amd64", "linux-arm64", "linux-desktop-amd64", "android-arm64", "p2p-probe")]
    [string]$Target = "all",
    [ValidateSet("debug", "release")]
    [string]$AndroidVariant = "debug",
    [string]$VersionOverride = "",
    [string]$VddDir = "",
    [switch]$SkipCpp,
    [switch]$SkipWinRes,
    [switch]$SkipInstaller,
    [switch]$SkipPortable,
    [switch]$SkipAndroidNdk,
    [switch]$RequireAndroidNdk
)

$ErrorActionPreference = "Stop"
$OnWindows = ($PSVersionTable.PSVersion.Major -lt 6) -or $IsWindows
$RepoRoot = Split-Path -Parent $PSScriptRoot
Push-Location $RepoRoot

$VersionFile = Join-Path $RepoRoot "VERSION"
$VersionsJsonFile = Join-Path $RepoRoot "versions.json"
$VersionsMap = $null
if (Test-Path $VersionsJsonFile) {
    try {
        $VersionsMap = Get-Content $VersionsJsonFile -Raw | ConvertFrom-Json
    } catch {
        $VersionsMap = $null
    }
}

function Resolve-ComponentVersionMeta {
    param([string]$Component = "windows")
    $raw = if ($VersionOverride -and $VersionOverride.Trim()) {
        $VersionOverride.Trim()
    } elseif ($env:LDQ_BUILD_VERSION -and $env:LDQ_BUILD_VERSION.Trim()) {
        $env:LDQ_BUILD_VERSION.Trim()
    } elseif ($VersionsMap -and $VersionsMap.PSObject.Properties[$Component] -and $VersionsMap.$Component) {
        [string]$VersionsMap.$Component
    } else {
        if (-not (Test-Path $VersionFile)) {
            throw "Missing versions.json and root VERSION file: $VersionFile"
        }
        (Get-Content $VersionFile -Raw).Trim()
    }

    $sem = $raw.Trim().TrimStart("v")
    $core = ($sem.Split("+")[0]).Split("-", 2)[0]
    $parts = $core.Split(".")
    if ($parts.Count -lt 3) {
        throw "Invalid semantic version for ${Component}: '$raw' (expected MAJOR.MINOR.PATCH)"
    }
    $maj = [int]$parts[0]
    $min = [int]$parts[1]
    $pat = [int]$parts[2]
    $bld = if ($parts.Count -ge 4) { [int]$parts[3] } else { 0 }
    return @{
        AppSemVer    = $sem
        NumericCore  = $core
        VerMajor     = $maj
        VerMinor     = $min
        VerPatch     = $pat
        VerBuild     = $bld
        VersionTag   = "v$sem"
        WinVer       = "$maj.$min.$pat.$bld"
    }
}

$DefaultComponent = switch ($Target) {
    "android-arm64" { "android" }
    "linux-amd64" { "relay" }
    "linux-arm64" { "relay" }
    "linux-desktop-amd64" { "linux" }
    default { "windows" }
}
$DefaultMeta = Resolve-ComponentVersionMeta $DefaultComponent
$AppSemVer = $DefaultMeta.AppSemVer
$NumericCore = $DefaultMeta.NumericCore
$VerMajor = $DefaultMeta.VerMajor
$VerMinor = $DefaultMeta.VerMinor
$VerPatch = $DefaultMeta.VerPatch
$VerBuild = $DefaultMeta.VerBuild
$VersionTag = $DefaultMeta.VersionTag
$WinVer = $DefaultMeta.WinVer

Write-Host "==> Target '$Target' primary version: $VersionTag (Windows PE $WinVer)"

function Invoke-NativeChecked {
    param([string]$Label, [scriptblock]$Action)
    Write-Host "==> $Label"
    & $Action
    if ($LASTEXITCODE -ne 0) {
        throw "$Label failed with exit code $LASTEXITCODE"
    }
}

$script:WinResExe = $null
function Ensure-WinResTool {
    if ($SkipWinRes) { return $null }
    if ($script:WinResExe -and (Test-Path $script:WinResExe)) { return $script:WinResExe }

    $globalCmd = Get-Command go-winres -ErrorAction SilentlyContinue
    if ($globalCmd) {
        $script:WinResExe = $globalCmd.Source
        return $script:WinResExe
    }

    $objDir = Join-Path $RepoRoot "build\obj"
    New-Item -ItemType Directory -Force $objDir | Out-Null
    $localExe = Join-Path $objDir "go-winres.exe"
    if (Test-Path $localExe) {
        $script:WinResExe = $localExe
        return $script:WinResExe
    }

    $cachedToolDir = Join-Path (& go env GOMODCACHE) "github.com\tc-hib\go-winres@v0.3.3"
    if (Test-Path $cachedToolDir) {
        Push-Location $cachedToolDir
        try {
            Invoke-NativeChecked "build cached go-winres helper -> build\obj\go-winres.exe" {
                & go build -o $localExe .
            }
        } finally {
            Pop-Location
        }
        $script:WinResExe = $localExe
        return $script:WinResExe
    }

    $prevGoBin = $env:GOBIN
    try {
        $env:GOBIN = $objDir
        & go install github.com/tc-hib/go-winres@v0.3.3
        if ($LASTEXITCODE -eq 0 -and (Test-Path $localExe)) {
            $script:WinResExe = $localExe
            return $script:WinResExe
        }
    } catch {
    } finally {
        $env:GOBIN = $prevGoBin
    }

    Write-Warning "go-winres not found in PATH or GOMODCACHE; skipping resource generation"
    return $null
}

function Sync-WinRes {
    param(
        [string]$PkgDir,
        [string]$JsonRelPath = "winres\winres.json",
        [string]$TargetWinVer = $WinVer
    )
    $exe = Ensure-WinResTool
    if (-not $exe) { return }
    $absPkg = Join-Path $RepoRoot $PkgDir
    if (-not (Test-Path (Join-Path $absPkg $JsonRelPath))) { return }

    Push-Location $absPkg
    try {
        Invoke-NativeChecked "go-winres ($PkgDir -> $TargetWinVer)" {
            & $exe make --in $JsonRelPath --arch amd64,arm64 --out rsrc --product-version $TargetWinVer --file-version $TargetWinVer
        }
    } finally {
        Pop-Location
    }
}

function Resolve-OsPath {
    param([string]$PathStr)
    return ($PathStr -replace '[\\/]', [System.IO.Path]::DirectorySeparatorChar)
}

function Build-GoApp {
    param(
        [string]$ModuleDir,
        [string]$Pkg,
        [string]$GoOS,
        [string]$GoArch,
        [string]$OutFile,
        [string]$Tags = "",
        [string]$LdFlags = "-w -s",
        [string]$TargetVersionTag = $VersionTag
    )
    $absOut = Join-Path $RepoRoot (Resolve-OsPath $OutFile)
    $outParent = Split-Path -Parent $absOut
    New-Item -ItemType Directory -Force $outParent | Out-Null

    Push-Location (Join-Path $RepoRoot (Resolve-OsPath $ModuleDir))
    $prevCgo = $env:CGO_ENABLED
    $prevOS = $env:GOOS
    $prevArch = $env:GOARCH
    try {
        $env:CGO_ENABLED = "0"
        $env:GOOS = $GoOS
        $env:GOARCH = $GoArch
        $fullLdFlags = "$LdFlags -X com.ldq/ldq-tunnel.AppVersion=$TargetVersionTag -X main.appVersion=$TargetVersionTag"
        $argsList = @("build", "-ldflags=$fullLdFlags")
        if ($Tags -ne "") {
            $argsList += @("-tags", $Tags)
        }
        $pkgPath = $Pkg -replace '\\', '/'
        $argsList += @("-o", $absOut, $pkgPath)
        Invoke-NativeChecked "go build ($GoOS/$GoArch) -> $OutFile" { & go @argsList }
    } finally {
        $env:CGO_ENABLED = $prevCgo
        $env:GOOS = $prevOS
        $env:GOARCH = $prevArch
        Pop-Location
    }
}

$ParsecVddVersion = "0.45.0.0"
$ParsecVddInstallerUrl = "https://builds.parsec.app/vdd/parsec-vdd-$ParsecVddVersion.exe"
$ParsecVddInstallerSha256 = "E23332448FDAF5AA017CB308DB5EF6855FAC526A7DED05D80C039404126D5362"
$ParsecVddRequiredFiles = [ordered]@{
    "nefconw.exe"   = "CF746D1B0BBB713993D4A90DCCD774C78D9FFF8C2BA5A054B6C8F56C77E1EEE1"
    "driver\mm.cat" = "136E64AC07DCE5A3B4935D5A9C5CFE03983C0B3065F46A30A45536D5B1681D5C"
    "driver\mm.dll" = "96DB6AE2F950B56E52BE3E68F92893AFA94645EAE09FEA2ABD5DD1985758150A"
    "driver\mm.inf" = "34DA9FF45C13577631F67E33D11B8A26E3D22CA685D00C388B6122A795800588"
}

function Get-FileSha256Upper {
    param([string]$FilePath)
    return (Get-FileHash -Path $FilePath -Algorithm SHA256).Hash.ToUpperInvariant()
}

function Test-ParsecVddDir {
    param([string]$Dir, [switch]$WarnMismatch)
    if (-not $Dir -or -not (Test-Path $Dir -PathType Container)) { return $false }
    foreach ($entry in $ParsecVddRequiredFiles.GetEnumerator()) {
        $filePath = Join-Path $Dir $entry.Key
        if (-not (Test-Path $filePath -PathType Leaf)) {
            if ($WarnMismatch) { Write-Warning "Missing Parsec VDD file: $filePath" }
            return $false
        }
        $actual = Get-FileSha256Upper $filePath
        if ($actual -ne $entry.Value) {
            if ($WarnMismatch) {
                Write-Warning "Parsec VDD SHA-256 mismatch for $($entry.Key): expected $($entry.Value), got $actual"
            }
            return $false
        }
    }
    return $true
}

function Find-7ZipExe {
    $cmd = Get-Command 7z, 7za -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($cmd) { return $cmd.Source }

    $candPaths = @()
    foreach ($regKey in @("HKLM:\SOFTWARE\7-Zip", "HKLM:\SOFTWARE\WOW6432Node\7-Zip")) {
        $props = Get-ItemProperty $regKey -ErrorAction SilentlyContinue
        if ($props) {
            foreach ($propName in @("Path64", "Path")) {
                $val = $props.$propName
                if ($val) { $candPaths += (Join-Path $val "7z.exe") }
            }
        }
    }
    if ($env:ProgramFiles) { $candPaths += (Join-Path $env:ProgramFiles "7-Zip\7z.exe") }
    if (${env:ProgramFiles(x86)}) { $candPaths += (Join-Path ${env:ProgramFiles(x86)} "7-Zip\7z.exe") }

    foreach ($p in ($candPaths | Select-Object -Unique)) {
        if ($p -and (Test-Path $p -PathType Leaf)) { return $p }
    }
    return $null
}

function Get-WindowsDriverPackage {
    param([string]$Url, [string]$OutFile, [string]$ExpectedSha256)
    $parent = Split-Path -Parent $OutFile
    New-Item -ItemType Directory -Force $parent | Out-Null

    if ((Test-Path $OutFile -PathType Leaf) -and ((Get-FileSha256Upper $OutFile) -eq $ExpectedSha256)) {
        Write-Host "==> Using cached driver package: $OutFile"
        return $OutFile
    }

    $tmpFile = "$OutFile.tmp"
    if (Test-Path $tmpFile) { Remove-Item -Force $tmpFile }

    Write-Host "==> Downloading driver package from $Url"
    $curl = Get-Command curl.exe -ErrorAction SilentlyContinue
    if ($curl) {
        Invoke-NativeChecked "download $(Split-Path -Leaf $OutFile)" {
            & $curl.Source -fSL --retry 3 --connect-timeout 15 -o $tmpFile $Url
        }
    } else {
        $prevProgress = $ProgressPreference
        $ProgressPreference = "SilentlyContinue"
        try {
            [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
            Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $tmpFile
        } finally {
            $ProgressPreference = $prevProgress
        }
    }

    $actual = Get-FileSha256Upper $tmpFile
    if ($actual -ne $ExpectedSha256) {
        Remove-Item -Force $tmpFile -ErrorAction SilentlyContinue
        throw "Downloaded driver package SHA-256 mismatch for $Url expected $ExpectedSha256, got $actual"
    }
    Move-Item -Force $tmpFile $OutFile
    return $OutFile
}

function Ensure-ParsecVddAssets {
    $override = if ($VddDir) { $VddDir } elseif ($env:LDQ_VDD_DIR) { $env:LDQ_VDD_DIR } else { $null }
    if ($override) {
        $resolvedOverride = if ([System.IO.Path]::IsPathRooted($override)) { $override } else { Join-Path $RepoRoot $override }
        if (-not (Test-ParsecVddDir $resolvedOverride -WarnMismatch)) {
            throw "Invalid custom Parsec VDD directory (-VddDir / LDQ_VDD_DIR): $resolvedOverride (missing files or SHA-256 mismatch)"
        }
        Write-Host "==> Using custom Parsec VDD directory: $resolvedOverride"
        return $resolvedOverride
    }

    $localAssetsDir = Join-Path $RepoRoot "tools\ldq-remote-service\assets\vdd"
    if (Test-ParsecVddDir $localAssetsDir) {
        Write-Host "==> Using verified local Parsec VDD assets: $localAssetsDir"
        return $localAssetsDir
    }

    $cacheBaseDir = Join-Path $RepoRoot "build\cache\vdd\parsec-vdd-$ParsecVddVersion"
    $extractedDir = Join-Path $cacheBaseDir "extracted"
    if (Test-ParsecVddDir $extractedDir) {
        Write-Host "==> Using cached Parsec VDD assets: $extractedDir"
        return $extractedDir
    }

    $sevenZip = Find-7ZipExe
    if (-not $sevenZip) {
        throw "7-Zip (7z.exe) not found to extract Parsec VDD installer. Install via: winget install --id 7zip.7zip (or pass -VddDir / set LDQ_VDD_DIR)"
    }

    $installerPath = Join-Path $cacheBaseDir "parsec-vdd-$ParsecVddVersion.exe"
    Get-WindowsDriverPackage -Url $ParsecVddInstallerUrl -OutFile $installerPath -ExpectedSha256 $ParsecVddInstallerSha256 | Out-Null

    $tmpExtract = Join-Path $cacheBaseDir "extracted.tmp"
    if (Test-Path $tmpExtract) { Remove-Item -Recurse -Force $tmpExtract }
    New-Item -ItemType Directory -Force $tmpExtract | Out-Null

    try {
        $fileArgs = @($ParsecVddRequiredFiles.Keys)
        Invoke-NativeChecked "extract Parsec VDD driver assets" {
            & $sevenZip x -y "-o$tmpExtract" $installerPath @fileArgs | Out-Null
        }
        if (-not (Test-ParsecVddDir $tmpExtract -WarnMismatch)) {
            throw "Extracted Parsec VDD driver files failed SHA-256 verification"
        }
        if (Test-Path $extractedDir) { Remove-Item -Recurse -Force $extractedDir }
        Move-Item -Force $tmpExtract $extractedDir
    } catch {
        Remove-Item -Recurse -Force $tmpExtract -ErrorAction SilentlyContinue
        throw
    }

    return $extractedDir
}

function Sync-VddAssets {
    param([string]$SrcDir, [string]$DstDir)
    $absSrc = if ([System.IO.Path]::IsPathRooted($SrcDir)) { $SrcDir } else { Join-Path $RepoRoot $SrcDir }
    $absDst = if ([System.IO.Path]::IsPathRooted($DstDir)) { $DstDir } else { Join-Path $RepoRoot $DstDir }
    if (Test-Path $absDst) {
        Remove-Item -Recurse -Force $absDst
    }
    foreach ($relPath in $ParsecVddRequiredFiles.Keys) {
        $srcFile = Join-Path $absSrc $relPath
        $dstFile = Join-Path $absDst $relPath
        if (-not (Test-Path $srcFile -PathType Leaf)) {
            throw "Missing required Parsec VDD file in source directory: $srcFile"
        }
        New-Item -ItemType Directory -Force (Split-Path -Parent $dstFile) | Out-Null
        Copy-Item -Force $srcFile $dstFile
    }
}

function Package-WindowsInstaller {
    param(
        [string]$Arch,
        [string]$TargetNumericCore = $NumericCore,
        [string]$TargetVersionTag = $VersionTag,
        [string]$TargetWinVer = $WinVer
    )
    $installerDir = Join-Path $RepoRoot "tools\ldq-remote-installer"
    if (-not (Test-Path $installerDir -PathType Container)) {
        throw "Missing native installer module: $installerDir"
    }
    $stageDir = Join-Path $RepoRoot "build\stage\windows-$Arch"
    $distDir = Join-Path $RepoRoot "dist"
    $objDir = Join-Path $RepoRoot "build\obj\installer"
    New-Item -ItemType Directory -Force $distDir | Out-Null
    New-Item -ItemType Directory -Force $objDir | Out-Null

    $stubExe = Join-Path $objDir "ldq-setup-$Arch.exe"
    $packExe = Join-Path $objDir "ldq-pack.exe"
    $outExe = Join-Path $distDir "ldq-remote-$TargetVersionTag-windows-$Arch-setup.exe"

    Build-GoApp "tools\ldq-remote-installer" ".\cmd\ldq-setup" "windows" $Arch "build\obj\installer\ldq-setup-$Arch.exe" "" "-w -s -H windowsgui" $TargetVersionTag

    Push-Location $installerDir
    $prevCgo = $env:CGO_ENABLED
    try {
        $env:CGO_ENABLED = "0"
        Invoke-NativeChecked "go build host packager -> build\obj\installer\ldq-pack.exe" {
            & go build -ldflags="-w -s" -o $packExe ./cmd/ldq-pack
        }
    } finally {
        $env:CGO_ENABLED = $prevCgo
        Pop-Location
    }

    # The setup package carries the original VB-Audio ZIP. Keep the portable ZIP unchanged.
    $cableName = "VBCABLE_Driver_Pack46.zip"
    $cablePath = Join-Path $RepoRoot "build\cache\vbcable\$cableName"
    Get-WindowsDriverPackage -Url "https://download.vb-audio.com/Download_CABLE/$cableName" `
        -OutFile $cablePath -ExpectedSha256 "BC44E8974191A5A2427D6C979E2DAB08DBB09925F3F435DFA2F0BA3E45B6EB90" | Out-Null

    $packArgs = @(
        "-vbcable", $cablePath,
        "-stub", $stubExe,
        "-stage", $stageDir,
        "-repo-root", $RepoRoot,
        "-version", $TargetNumericCore,
        "-tag", $TargetVersionTag,
        "-winver", $TargetWinVer,
        "-arch", $Arch,
        "-out", $outExe
    )
    Invoke-NativeChecked "package Windows setup -> dist\ldq-remote-$TargetVersionTag-windows-$Arch-setup.exe" {
        & $packExe @packArgs
    }
}

function Package-WindowsPortable {
    param(
        [string]$Arch,
        [string]$TargetVersionTag = $VersionTag
    )
    $stageDir = Join-Path $RepoRoot "build\stage\windows-$Arch"
    $distDir = Join-Path $RepoRoot "dist"
    New-Item -ItemType Directory -Force $distDir | Out-Null

    $bundleName = "ldq-remote-$TargetVersionTag-windows-$Arch"
    $zipPath = Join-Path $distDir "$bundleName-portable.zip"
    if (Test-Path $zipPath) {
        Remove-Item -Force $zipPath
    }

    $portableRoot = Join-Path $RepoRoot "build\obj\portable"
    $bundleDir = Join-Path $portableRoot $bundleName
    if (Test-Path $bundleDir) {
        Remove-Item -Recurse -Force $bundleDir
    }
    New-Item -ItemType Directory -Force $bundleDir | Out-Null

    try {
        foreach ($binName in @("ldq-remote.exe", "ldq-remote-service.exe", "ldq-term-host.exe", "ldq-term-viewer.exe", "ldq-remote-streamer.exe", "ldq-vdd-keeper.exe", "ldq-remote-viewer.exe")) {
            $src = Join-Path $stageDir $binName
            if (-not (Test-Path $src -PathType Leaf)) {
                throw "Missing required portable binary: $src"
            }
            Copy-Item -Force $src (Join-Path $bundleDir $binName)
        }
        $cliShim = Join-Path $stageDir "ldq.cmd"
        if (Test-Path $cliShim -PathType Leaf) {
            Copy-Item -Force $cliShim (Join-Path $bundleDir "ldq.cmd")
        }
        foreach ($docName in @("LICENSE", "THIRD_PARTY_NOTICES.md")) {
            $docSrc = Join-Path $RepoRoot $docName
            if (-not (Test-Path $docSrc -PathType Leaf)) {
                throw "Missing required license file: $docSrc"
            }
            Copy-Item -Force $docSrc (Join-Path $bundleDir $docName)
        }
        $vddStageDir = Join-Path $stageDir "vdd"
        if (Test-Path $vddStageDir -PathType Container) {
            Copy-Item -Recurse -Force $vddStageDir (Join-Path $bundleDir "vdd")
        }

        $sevenZip = Find-7ZipExe
        if ($sevenZip) {
            Invoke-NativeChecked "package Windows portable -> dist\$bundleName-portable.zip" {
                & $sevenZip a -tzip -mx=9 $zipPath $bundleDir | Out-Null
            }
        } else {
            Write-Host "==> package Windows portable -> dist\$bundleName-portable.zip"
            Compress-Archive -Path $bundleDir -DestinationPath $zipPath -CompressionLevel Optimal -Force
        }
    } finally {
        Remove-Item -Recurse -Force $bundleDir -ErrorAction SilentlyContinue
    }
}

function Find-AndroidNdkClang {
    $prebuilt = if ($OnWindows) { "windows-x86_64" } else { "linux-x86_64" }
    $clangName = if ($OnWindows) { "aarch64-linux-android26-clang.cmd" } else { "aarch64-linux-android26-clang" }

    $roots = @()
    foreach ($envVar in @($env:ANDROID_NDK_HOME, $env:ANDROID_NDK_ROOT, $env:ANDROID_NDK_LATEST_HOME)) {
        if ($envVar -and (Test-Path $envVar -PathType Container)) {
            $roots += $envVar
        }
    }
    $sdkNdkParents = @()
    foreach ($sdkVar in @($env:ANDROID_HOME, $env:ANDROID_SDK_ROOT)) {
        if ($sdkVar) { $sdkNdkParents += (Join-Path $sdkVar "ndk") }
    }
    if ($OnWindows) {
        $sdkNdkParents += "D:\Android\Sdk\ndk"
    } else {
        $sdkNdkParents += "/usr/local/lib/android/sdk/ndk"
    }
    foreach ($parent in ($sdkNdkParents | Select-Object -Unique)) {
        if (Test-Path $parent -PathType Container) {
            $dirs = Get-ChildItem $parent -Directory -ErrorAction SilentlyContinue | Sort-Object Name -Descending
            foreach ($d in $dirs) { $roots += $d.FullName }
        }
    }

    foreach ($r in ($roots | Select-Object -Unique)) {
        $cand = Join-Path $r (Resolve-OsPath "toolchains/llvm/prebuilt/$prebuilt/bin/$clangName")
        if (Test-Path $cand -PathType Leaf) { return $cand }
    }
    return $null
}

$env:LDQ_VER_MAJOR = "$VerMajor"
$env:LDQ_VER_MINOR = "$VerMinor"
$env:LDQ_VER_PATCH = "$VerPatch"
$env:LDQ_VER_BUILD = "$VerBuild"

try {
    if ($Target -in @("all", "windows-amd64", "windows-arm64")) {
        Sync-WinRes "tools\ldq-remote-service\cmd\ldq-remote-service"
        Sync-WinRes "tools\ldq-remote"
        Sync-WinRes "tools\ldq-remote-installer\cmd\ldq-setup"
    }
    if ($Target -eq "p2p-probe") {
        Sync-WinRes "tools\p2p-probe"
    }

    if ($Target -in @("all", "windows-amd64")) {
        if (-not $SkipCpp) {
            Invoke-NativeChecked "build ldq-remote-streamer (windows/amd64)" { cmd /c "tools\ldq-remote-streamer\build.bat" }
            Invoke-NativeChecked "build ldq-vdd-keeper (windows/amd64)" { cmd /c "tools\ldq-vdd-keeper\build.bat" }
            Invoke-NativeChecked "build ldq-remote-viewer (windows/amd64)" { cmd /c "tools\ldq-remote-viewer\build.bat" }
            Invoke-NativeChecked "build ldq-term-viewer (windows/amd64)" { cmd /c "tools\ldq-term-viewer\build.bat" }
        }
        Build-GoApp "tools\ldq-remote-service" ".\cmd\ldq-remote-service" "windows" "amd64" "build\stage\windows-amd64\ldq-remote-service.exe"
        Build-GoApp "tools\ldq-remote-service" ".\cmd\ldq-term-host" "windows" "amd64" "build\stage\windows-amd64\ldq-term-host.exe"
        Set-Content -Path (Join-Path $RepoRoot "build\stage\windows-amd64\ldq.cmd") -Value "@echo off`r`n`"%~dp0ldq-remote-service.exe`" %*`r`n" -Encoding Ascii -NoNewline
        Build-GoApp "tools\ldq-remote" "." "windows" "amd64" "build\stage\windows-amd64\ldq-remote.exe" "desktop,production" "-w -s -H windowsgui"
        $vddSrcDir = Ensure-ParsecVddAssets
        Sync-VddAssets $vddSrcDir "build\stage\windows-amd64\vdd"
        if (-not $SkipInstaller) {
            Package-WindowsInstaller "amd64"
        }
        if (-not $SkipPortable) {
            Package-WindowsPortable "amd64"
        }
    }

    if ($Target -in @("all", "windows-arm64")) {
        if (-not $SkipCpp) {
            Invoke-NativeChecked "build ldq-remote-streamer (windows/arm64)" { cmd /c "tools\ldq-remote-streamer\build_arm64.bat" }
            Invoke-NativeChecked "build ldq-vdd-keeper (windows/arm64)" { cmd /c "tools\ldq-vdd-keeper\build_arm64.bat" }
            Invoke-NativeChecked "build ldq-remote-viewer (windows/arm64)" { cmd /c "tools\ldq-remote-viewer\build_arm64.bat" }
            Invoke-NativeChecked "build ldq-term-viewer (windows/arm64)" { cmd /c "tools\ldq-term-viewer\build_arm64.bat" }
        }
        Build-GoApp "tools\ldq-remote-service" ".\cmd\ldq-remote-service" "windows" "arm64" "build\stage\windows-arm64\ldq-remote-service.exe"
        Build-GoApp "tools\ldq-remote-service" ".\cmd\ldq-term-host" "windows" "arm64" "build\stage\windows-arm64\ldq-term-host.exe"
        Set-Content -Path (Join-Path $RepoRoot "build\stage\windows-arm64\ldq.cmd") -Value "@echo off`r`n`"%~dp0ldq-remote-service.exe`" %*`r`n" -Encoding Ascii -NoNewline
        Build-GoApp "tools\ldq-remote" "." "windows" "arm64" "build\stage\windows-arm64\ldq-remote.exe" "desktop,production" "-w -s -H windowsgui"
        if (-not $SkipInstaller) {
            Package-WindowsInstaller "arm64"
        }
        if (-not $SkipPortable) {
            Package-WindowsPortable "arm64"
        }
    }

    if ($Target -in @("all", "linux-amd64")) {
        $relayMeta = Resolve-ComponentVersionMeta "relay"
        $relayTag = $relayMeta.VersionTag
        Build-GoApp "tools/ldq-remote-service" "./cmd/ldq-remote-service" "linux" "amd64" "dist/ldq-remote-relay-$relayTag-linux-amd64" "" "-w -s" $relayTag
    }

    if ($Target -in @("all", "linux-arm64")) {
        $relayMeta = Resolve-ComponentVersionMeta "relay"
        $relayTag = $relayMeta.VersionTag
        Build-GoApp "tools/ldq-remote-service" "./cmd/ldq-remote-service" "linux" "arm64" "dist/ldq-remote-relay-$relayTag-linux-arm64" "" "-w -s" $relayTag
    }

    if ($Target -eq "linux-desktop-amd64") {
        if ($OnWindows) {
            throw "Target 'linux-desktop-amd64' requires a Linux build host (CGO webkit2gtk-4.1 + X11/FFmpeg)."
        }
        $linuxMeta = Resolve-ComponentVersionMeta "linux"
        $linuxArgs = @("tools/ci/package-linux-release.sh", "--arch", "amd64", "--version", $linuxMeta.AppSemVer, "--tag", $linuxMeta.VersionTag, "--out-dir", "dist")
        if ($SkipCpp) {
            $linuxArgs += "--skip-cpp"
        }
        Invoke-NativeChecked "package linux desktop amd64 ($($linuxMeta.VersionTag))" {
            & bash @linuxArgs
        }
    }

    if ($Target -in @("all", "android-arm64")) {
        $androidMeta = Resolve-ComponentVersionMeta "android"
        $androidTag = $androidMeta.VersionTag
        $androidSemVer = $androidMeta.AppSemVer
        $clang = Find-AndroidNdkClang
        if (-not $SkipAndroidNdk) {
            if ($clang) {
                Push-Location (Join-Path $RepoRoot (Resolve-OsPath "tools/ldq-remote-service"))
                $prevCgo = $env:CGO_ENABLED
                $prevOS = $env:GOOS
                $prevArch = $env:GOARCH
                $prevCC = $env:CC
                try {
                    $env:CGO_ENABLED = "1"
                    $env:GOOS = "android"
                    $env:GOARCH = "arm64"
                    $env:CC = $clang
                    $jniOut = Join-Path $RepoRoot (Resolve-OsPath "app/src/main/jniLibs/arm64-v8a/libldqtunnel.so")
                    Invoke-NativeChecked "build libldqtunnel.so (android/arm64 -> $androidTag)" {
                        & go build -buildmode=c-shared "-ldflags=-s -w -X com.ldq/ldq-tunnel.AppVersion=$androidTag" -o $jniOut ./cmd/androidjni
                    }
                } finally {
                    $env:CGO_ENABLED = $prevCgo
                    $env:GOOS = $prevOS
                    $env:GOARCH = $prevArch
                    $env:CC = $prevCC
                    Pop-Location
                }
            } elseif ($RequireAndroidNdk) {
                throw "Android NDK clang (aarch64-linux-android26-clang) not found; configure ANDROID_NDK_HOME or install Android NDK"
            } else {
                Write-Warning "Android NDK not found; keeping existing libldqtunnel.so"
            }
        }
        $gradleTask = if ($AndroidVariant -eq "release") { ":app:assembleRelease" } else { ":app:assembleDebug" }
        $gradleWrapper = if ($OnWindows) { Join-Path $RepoRoot "gradlew.bat" } else { Join-Path $RepoRoot "gradlew" }
        if (-not $OnWindows) {
            & chmod +x $gradleWrapper
        }
        $prevGradleBuildVer = $env:LDQ_BUILD_VERSION
        $env:LDQ_BUILD_VERSION = $androidSemVer
        try {
            Invoke-NativeChecked "gradle $gradleTask (version=$androidSemVer)" { & $gradleWrapper $gradleTask --no-daemon --console=plain }
        } finally {
            $env:LDQ_BUILD_VERSION = $prevGradleBuildVer
        }
        $apkDir = Join-Path $RepoRoot (Resolve-OsPath "app/build/outputs/apk/$AndroidVariant")
        $apkCandidates = Get-ChildItem $apkDir -Filter "*.apk" -File -ErrorAction SilentlyContinue | Sort-Object LastWriteTime -Descending
        if (-not $apkCandidates) {
            throw "No APK generated under $apkDir"
        }
        $srcApk = $apkCandidates[0]
        $dstName = if ($srcApk.Name -like "*-unsigned.apk") {
            "ldq-remote-$androidTag-android-arm64-unsigned.apk"
        } elseif ($AndroidVariant -eq "debug") {
            "ldq-remote-$androidTag-android-arm64-debug.apk"
        } else {
            "ldq-remote-$androidTag-android-arm64.apk"
        }
        $distApk = Join-Path $RepoRoot (Resolve-OsPath "dist/$dstName")
        New-Item -ItemType Directory -Force (Split-Path -Parent $distApk) | Out-Null
        Copy-Item -Force $srcApk.FullName $distApk
        Write-Host "==> Copied APK -> dist/$dstName"
    }

    if ($Target -eq "p2p-probe") {
        Build-GoApp "tools\p2p-probe" "." "windows" "amd64" "dist\p2p-probe\ldq-remote-p2p-probe-$VersionTag-windows-amd64.exe"
        Build-GoApp "tools\p2p-probe" "." "linux" "amd64" "dist\p2p-probe\ldq-remote-p2p-probe-$VersionTag-linux-amd64"
        Build-GoApp "tools\p2p-probe" "." "linux" "arm64" "dist\p2p-probe\ldq-remote-p2p-probe-$VersionTag-android-arm64"
    }

    Write-Host "`n=== Build complete: dist/ ==="
    Get-ChildItem (Join-Path $RepoRoot "dist") -Recurse -File | Select-Object FullName, Length, LastWriteTime | Format-Table -AutoSize
} finally {
    Pop-Location
}
